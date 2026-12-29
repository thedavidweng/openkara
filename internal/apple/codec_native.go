//go:build !js

package apple

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"

	"github.com/thedavidweng/openkara/internal/credentials"
)

const (
	codecService = "openkara-apple"
	codecAccount = "storage-key"
	codecKeySize = 32
)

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
	out := aead.Seal(nonce, nonce, plaintext, []byte(purpose))
	return out, nil
}

func (c *keychainCodec) Open(purpose string, raw []byte) ([]byte, error) {
	aead, err := c.aead()
	if err != nil {
		return nil, err
	}
	if len(raw) < aead.NonceSize() {
		return nil, errors.New("apple: sealed session too short")
	}
	nonce, body := raw[:aead.NonceSize()], raw[aead.NonceSize():]
	return aead.Open(nil, nonce, body, []byte(purpose))
}
