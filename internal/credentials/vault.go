package credentials

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

const (
	vaultMasterService = "openkara-vault"
	vaultMasterAccount = "master-key"
	vaultMagic         = "OKV1"
	vaultAAD           = "openkara-vault-v1"
	vaultKeyBytes      = 32
)

type vaultPayload struct {
	Entries       map[string]string `json:"entries"`
	LegacyChecked map[string]bool   `json:"legacy_checked,omitempty"`
}

// VaultStore stores all application credentials in one AES-256-GCM encrypted
// file sealed by a single master key held in the OS credential store. Existing
// per-service items in the backing store are migrated lazily on first read so
// upgrades preserve logins while reducing OS keychain access to one entry.
type VaultStore struct {
	path    string
	backing Store

	mu     sync.Mutex
	loaded bool
	aead   cipher.AEAD
	data   vaultPayload
}

func NewVaultStore(path string, backing Store) *VaultStore {
	return &VaultStore{
		path:    path,
		backing: backing,
		data: vaultPayload{
			Entries:       make(map[string]string),
			LegacyChecked: make(map[string]bool),
		},
	}
}

func (v *VaultStore) Get(service, account string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.ensureLoadedLocked(false); err != nil {
		return "", err
	}
	key := memoryKey(service, account)
	if secret, ok := v.data.Entries[key]; ok {
		return secret, nil
	}
	if v.data.LegacyChecked[key] || v.backing == nil {
		return "", Missing(service, account)
	}
	secret, err := v.backing.Get(service, account)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			v.data.LegacyChecked[key] = true
			_ = v.persistLocked()
			return "", Missing(service, account)
		}
		return "", err
	}
	v.data.Entries[key] = secret
	v.data.LegacyChecked[key] = true
	if persistErr := v.persistLocked(); persistErr != nil {
		// Still return the migrated secret so the caller works even if disk
		// persistence failed transiently.
		return secret, nil
	}
	return secret, nil
}

func (v *VaultStore) Set(service, account, secret string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.ensureLoadedLocked(true); err != nil {
		return err
	}
	key := memoryKey(service, account)
	v.data.Entries[key] = secret
	v.data.LegacyChecked[key] = true
	return v.persistLocked()
}

func (v *VaultStore) Delete(service, account string) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if err := v.ensureLoadedLocked(false); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	key := memoryKey(service, account)
	prevVal, existed := v.data.Entries[key]
	checked := v.data.LegacyChecked[key]
	delete(v.data.Entries, key)
	v.data.LegacyChecked[key] = true
	if v.backing != nil {
		_ = v.backing.Delete(service, account)
	}
	if existed || !checked {
		if err := v.persistLocked(); err != nil {
			if existed {
				v.data.Entries[key] = prevVal
			}
			v.data.LegacyChecked[key] = checked
			return err
		}
	}
	return nil
}

func (v *VaultStore) ensureLoadedLocked(createOnMissing bool) error {
	if v.loaded {
		return nil
	}
	if v.backing == nil {
		return ErrUnavailable
	}
	rawFile, readErr := os.ReadFile(v.path)
	fileExists := readErr == nil
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return errors.Join(ErrUnavailable, readErr)
	}

	keyBytes, err := v.loadOrCreateMasterKeyLocked(fileExists, createOnMissing)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(keyBytes)
	if err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	v.aead = aead
	v.data = vaultPayload{
		Entries:       make(map[string]string),
		LegacyChecked: make(map[string]bool),
	}

	if fileExists && len(rawFile) > 0 {
		decoded, decErr := decryptVault(aead, rawFile)
		if decErr != nil {
			if !createOnMissing {
				return errors.Join(ErrUnavailable, decErr)
			}
			// On an explicit Set after a lost/rotated master key, re-seed an
			// empty vault so the user can sign in again instead of wedging.
		} else {
			v.data = decoded
		}
	}
	v.loaded = true
	return nil
}

func (v *VaultStore) loadOrCreateMasterKeyLocked(fileExists, createOnMissing bool) ([]byte, error) {
	encoded, err := v.backing.Get(vaultMasterService, vaultMasterAccount)
	if err == nil {
		keyBytes, decErr := base64.StdEncoding.DecodeString(encoded)
		if decErr == nil && len(keyBytes) == vaultKeyBytes {
			return keyBytes, nil
		}
		if !createOnMissing {
			return nil, errors.Join(ErrUnavailable, errors.New("corrupted vault master key"))
		}
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	} else if fileExists && !createOnMissing {
		return nil, errors.Join(ErrUnavailable, errors.New("vault master key missing"))
	}

	keyBytes := make([]byte, vaultKeyBytes)
	if _, randErr := io.ReadFull(rand.Reader, keyBytes); randErr != nil {
		return nil, errors.Join(ErrUnavailable, randErr)
	}
	if setErr := v.backing.Set(vaultMasterService, vaultMasterAccount, base64.StdEncoding.EncodeToString(keyBytes)); setErr != nil {
		return nil, setErr
	}
	return keyBytes, nil
}

func (v *VaultStore) persistLocked() error {
	if v.aead == nil {
		return ErrUnavailable
	}
	if err := os.MkdirAll(filepath.Dir(v.path), 0o700); err != nil {
		return err
	}
	plaintext, err := json.Marshal(v.data)
	if err != nil {
		return err
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	ct := v.aead.Seal(nil, nonce, plaintext, []byte(vaultAAD))
	sealed := append([]byte(vaultMagic), nonce...)
	sealed = append(sealed, ct...)

	tmp, err := os.CreateTemp(filepath.Dir(v.path), ".credentials-vault-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(sealed); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, v.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func decryptVault(aead cipher.AEAD, raw []byte) (vaultPayload, error) {
	headerLen := len(vaultMagic) + aead.NonceSize()
	if len(raw) < headerLen+aead.Overhead() || string(raw[:len(vaultMagic)]) != vaultMagic {
		return vaultPayload{}, errors.New("invalid vault format")
	}
	nonce := raw[len(vaultMagic):headerLen]
	ciphertext := raw[headerLen:]
	plaintext, err := aead.Open(nil, nonce, ciphertext, []byte(vaultAAD))
	if err != nil {
		return vaultPayload{}, err
	}
	var payload vaultPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return vaultPayload{}, err
	}
	if payload.Entries == nil {
		payload.Entries = make(map[string]string)
	}
	if payload.LegacyChecked == nil {
		payload.LegacyChecked = make(map[string]bool)
	}
	return payload, nil
}
