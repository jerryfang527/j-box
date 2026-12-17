// Package secretseal seals sensitive values (API keys, tokens, passwords)
// before they are persisted in the panel database, using a static 32-byte
// master key stored in a local file.
//
// It mirrors Open-Box panelserver/internal/secretseal:
//
//   - key file: 32 random bytes, mode 0600, created atomically (temp file in
//     the same directory -> write -> fsync -> close -> link/rename -> fsync dir)
//     the first time a value needs sealing;
//   - payload: "v1." + base64.RawURLEncoding(nonce || ciphertext+tag) using
//     AES-256-GCM with a random 12-byte nonce;
//   - values without the "v1." prefix are treated as legacy plaintext and
//     returned unchanged by Open so existing rows migrate smoothly.
package secretseal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// KeySize is the master key length in bytes (AES-256).
	KeySize = 32
	// NonceSize is the GCM nonce length in bytes.
	NonceSize = 12
	// Prefix marks a sealed (encrypted) value.
	Prefix = "v1."

	keyFileMode = 0o600
	keyDirMode  = 0o700
	tempPattern = ".seal-tmp-*"

	gcmTagSize = 16
)

// Sentinel errors. Messages match Open-Box so callers/logs stay comparable.
var (
	// ErrKeyFileMissing is returned when no key path is configured or the
	// key file does not exist and the caller is not allowed to create it.
	ErrKeyFileMissing = errors.New("seal key file missing")
	// ErrInvalidKeyLength is returned when the key file is not 32 bytes.
	ErrInvalidKeyLength = errors.New("invalid seal key length")
	// ErrInvalidPayload is returned for malformed "v1." payloads.
	ErrInvalidPayload = errors.New("invalid sealed payload format")
	// ErrKeyMismatch is returned when GCM authentication fails (wrong key or
	// tampered ciphertext).
	ErrKeyMismatch = errors.New("seal key mismatch or tampered ciphertext")
)

// b64 is the payload encoding: URL-safe alphabet, no padding (RawURLEncoding),
// matching the Open-Box binary.
var b64 = base64.RawURLEncoding

// Sealer seals and opens values with a lazily loaded master key. It is safe
// for concurrent use by multiple goroutines.
type Sealer struct {
	mu        sync.Mutex
	keyPath   string
	cachedKey []byte
}

// NewSealer returns a Sealer backed by the key file at keyPath. The key is
// loaded (or atomically created with mode 0600) on first use.
func NewSealer(keyPath string) *Sealer {
	return &Sealer{keyPath: keyPath}
}

// IsSealed reports whether value carries the "v1." sealed payload prefix.
func IsSealed(value string) bool {
	return strings.HasPrefix(value, Prefix)
}

// Seal encrypts plaintext into a "v1." payload.
//
// An empty string is returned unchanged. A value that already is a sealed
// payload is verified with the current key and returned unchanged, so Seal is
// idempotent and never double-encrypts.
func (s *Sealer) Seal(plaintext string) (string, error) {
	if s == nil {
		return "", ErrKeyFileMissing
	}
	if plaintext == "" {
		return "", nil
	}
	if IsSealed(plaintext) {
		if _, err := s.Open(plaintext); err != nil {
			return "", err
		}
		return plaintext, nil
	}
	key, err := s.key(true)
	if err != nil {
		return "", err
	}
	defer clear(key)
	return sealWithKey(key, plaintext)
}

// Open decrypts a "v1." payload back to plaintext.
//
// An empty string is returned unchanged. A value without the "v1." prefix is
// legacy plaintext and is returned as-is (no error) so existing rows keep
// working after enabling sealing.
func (s *Sealer) Open(value string) (string, error) {
	if s == nil {
		return "", ErrKeyFileMissing
	}
	if value == "" {
		return "", nil
	}
	if !IsSealed(value) {
		return value, nil
	}
	key, err := s.key(false)
	if err != nil {
		return "", err
	}
	defer clear(key)
	return openWithKey(key, value)
}

// RemoveKeyFile zeroes the in-memory key cache and deletes the key file.
// A missing key file is not an error. Subsequent Seal calls create a fresh
// key; values sealed with the removed key can no longer be opened.
func (s *Sealer) RemoveKeyFile() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cachedKey) > 0 {
		clear(s.cachedKey)
	}
	s.cachedKey = nil
	if s.keyPath == "" {
		return nil
	}
	if err := os.Remove(s.keyPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// key returns a private copy of the master key, loading it if needed.
// allowCreate permits creating the key file when it does not exist yet.
func (s *Sealer) key(allowCreate bool) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key, err := s.loadKeyLocked(allowCreate)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(key))
	copy(out, key)
	return out, nil
}

// loadKeyLocked loads the master key into s.cachedKey. Callers must hold s.mu.
func (s *Sealer) loadKeyLocked(allowCreate bool) ([]byte, error) {
	if len(s.cachedKey) == KeySize {
		if s.keyPath == "" {
			return s.cachedKey, nil
		}
		if _, err := os.Stat(s.keyPath); err == nil {
			return s.cachedKey, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		// The key file vanished underneath us: drop the cache and recreate.
		clear(s.cachedKey)
		s.cachedKey = nil
	}
	if s.keyPath == "" {
		return nil, ErrKeyFileMissing
	}
	data, err := os.ReadFile(s.keyPath)
	if err == nil {
		if len(data) != KeySize {
			return nil, ErrInvalidKeyLength
		}
		// Tighten permissions if the file was created by hand or copied in.
		_ = os.Chmod(s.keyPath, keyFileMode)
		s.cachedKey = data
		return s.cachedKey, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if !allowCreate {
		return nil, ErrKeyFileMissing
	}
	key, err := createKeyFileAtomic(s.keyPath)
	if err != nil {
		return nil, err
	}
	s.cachedKey = key
	return s.cachedKey, nil
}

// createKeyFileAtomic writes a fresh random key to keyPath without ever
// exposing a partially written or world-readable key file:
//
//	MkdirAll(dir, 0700) -> random 32 bytes -> CreateTemp in dir -> Chmod 0600
//	-> Write -> Sync -> Close -> link() (no clobber) / rename() -> syncDir
//
// If another process created the key file first (EEXIST), the existing key is
// read instead of overwriting it.
func createKeyFileAtomic(keyPath string) ([]byte, error) {
	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, keyDirMode); err != nil {
		return nil, err
	}
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(keyFileMode); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if _, err := tmp.Write(key); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	// Publish with link() first: it fails with EEXIST rather than clobbering
	// a key another process just created.
	linkErr := os.Link(tmpName, keyPath)
	if linkErr == nil {
		_ = os.Remove(tmpName)
		removeTmp = false
		_ = syncDir(dir)
		return key, nil
	}
	if errors.Is(linkErr, fs.ErrExist) {
		return readExistingKey(keyPath)
	}
	// Hard links unsupported on this filesystem: fall back to rename, which
	// is still atomic for readers.
	if err := os.Rename(tmpName, keyPath); err != nil {
		return nil, fmt.Errorf("create seal key %s: %w", keyPath, err)
	}
	removeTmp = false
	_ = syncDir(dir)
	return key, nil
}

// readExistingKey reads a key file created concurrently by someone else.
func readExistingKey(keyPath string) ([]byte, error) {
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	if len(data) != KeySize {
		return nil, ErrInvalidKeyLength
	}
	_ = os.Chmod(keyPath, keyFileMode)
	return data, nil
}

// syncDir fsyncs a directory so a rename/link/create is durable.
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// sealWithKey encrypts plaintext with AES-256-GCM and a random nonce.
func sealWithKey(key []byte, plaintext string) (string, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := make([]byte, 0, NonceSize+len(plaintext)+aead.Overhead())
	out = append(out, nonce...)
	out = aead.Seal(out, nonce, []byte(plaintext), nil)
	return Prefix + b64.EncodeToString(out), nil
}

// openWithKey decrypts a "v1." payload with AES-256-GCM.
func openWithKey(key []byte, value string) (string, error) {
	if !IsSealed(value) {
		return "", ErrInvalidPayload
	}
	raw, err := b64.DecodeString(value[len(Prefix):])
	if err != nil || len(raw) < NonceSize+gcmTagSize {
		return "", ErrInvalidPayload
	}
	aead, err := newAEAD(key)
	if err != nil {
		return "", err
	}
	nonce := raw[:NonceSize]
	ciphertext := raw[NonceSize:]
	plain, err := aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", ErrKeyMismatch
	}
	return string(plain), nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
