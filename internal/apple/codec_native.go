//go:build !js

package apple

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/SyngUp/amcore-hiro-go/account"
	"github.com/thedavidweng/openkara/internal/credentials"
)

const (
	codecService = "openkara-apple"
	codecAccount = "storage-key"
	codecKeySize = 32
)

type sealedEnvelope struct {
	Enc   int    `json:"$amdl_enc"`
	Alg   string `json:"alg"`
	Nonce string `json:"nonce"`
	CT    string `json:"ct"`
}

// keychainCodec seals native Apple session state at rest with AES-GCM. The
// random key lives in the platform credential store, so the account directory
// is useless without it. The purpose string binds each ciphertext to its use
// as additional authenticated data.
type keychainCodec struct {
	store credentials.Store

	mu  sync.Mutex
	key []byte
	err error
}

func newKeychainCodec(store credentials.Store) *keychainCodec {
	return &keychainCodec{store: store}
}

func (c *keychainCodec) loadKey() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key != nil || c.err != nil {
		return c.key, c.err
	}
	if c.store == nil {
		c.err = errors.New("apple: no credential store for session encryption")
		return nil, c.err
	}
	stored, err := c.store.Get(codecService, codecAccount)
	if err == nil {
		raw, decErr := base64.StdEncoding.DecodeString(stored)
		if decErr == nil && len(raw) == codecKeySize {
			c.key = raw
			return c.key, nil
		}
	}
	if err != nil && !errors.Is(err, credentials.ErrNotFound) {
		c.err = fmt.Errorf("apple: read session encryption key: %w", err)
		return nil, c.err
	}
	key := make([]byte, codecKeySize)
	if _, err := rand.Read(key); err != nil {
		c.err = err
		return nil, c.err
	}
	if err := c.store.Set(codecService, codecAccount, base64.StdEncoding.EncodeToString(key)); err != nil {
		c.err = fmt.Errorf("apple: store session encryption key: %w", err)
		return nil, c.err
	}
	c.key = key
	return c.key, nil
}

func (c *keychainCodec) aead() (cipher.AEAD, error) {
	key, err := c.loadKey()
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (c *keychainCodec) Seal(purpose string, plaintext []byte) ([]byte, error) {
	aead, err := c.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := aead.Seal(nil, nonce, plaintext, []byte(purpose))
	return json.Marshal(sealedEnvelope{
		Enc:   1,
		Alg:   "aes-256-gcm",
		Nonce: base64.StdEncoding.EncodeToString(nonce),
		CT:    base64.StdEncoding.EncodeToString(ct),
	})
}

func (c *keychainCodec) Open(purpose string, raw []byte) ([]byte, error) {
	aead, err := c.aead()
	if err != nil {
		return nil, err
	}
	cur := raw
	trimmed := bytes.TrimSpace(cur)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var env sealedEnvelope
		if json.Unmarshal(trimmed, &env) == nil && env.Enc == 1 && env.Nonce != "" && env.CT != "" {
			nonce, nErr := base64.StdEncoding.DecodeString(env.Nonce)
			ct, cErr := base64.StdEncoding.DecodeString(env.CT)
			if nErr != nil || cErr != nil || len(nonce) != aead.NonceSize() {
				return nil, account.ErrCredentialCorrupt
			}
			plain, err := aead.Open(nil, nonce, ct, []byte(purpose))
			if err != nil {
				return nil, fmt.Errorf("%w: %v", account.ErrCredentialCorrupt, err)
			}
			if pt := bytes.TrimSpace(plain); len(pt) > 0 && pt[0] == '{' {
				return plain, nil
			}
			cur = plain
		} else {
			return raw, nil
		}
	}

	// Backward compatibility: unwrap legacy raw-binary AES-GCM payloads (up to
	// two layers in case an earlier build without the $amdl_enc envelope marker
	// re-sealed an already sealed binary file on restart).
	for range 2 {
		if len(cur) < aead.NonceSize()+aead.Overhead() {
			return nil, account.ErrCredentialCorrupt
		}
		nonce, body := cur[:aead.NonceSize()], cur[aead.NonceSize():]
		plain, err := aead.Open(nil, nonce, body, []byte(purpose))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", account.ErrCredentialCorrupt, err)
		}
		cur = plain
		if pt := bytes.TrimSpace(cur); len(pt) > 0 && pt[0] == '{' {
			return cur, nil
		}
	}
	return nil, account.ErrCredentialCorrupt
}
