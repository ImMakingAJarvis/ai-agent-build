// Package secrets stores loopd runtime secrets encrypted at rest: one
// file per secret holding a 12-byte nonce followed by AES-GCM ciphertext
// of the value, under a 0700 directory, keyed by a 0600 key file. The API
// and the UI expose add, remove and list-by-name only — nothing on that
// path ever carries the value; Get exists for the CLI and for tests.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// MaxValueLen bounds a single secret (1 MiB covers keys, tokens and pasted
// credentials; it keeps a bad paste from filling the disk).
const MaxValueLen = 1 << 20

// keyLen is the AES-256 key size in bytes.
const keyLen = 32

// nonceLen is the AES-GCM standard nonce size.
const nonceLen = 12

// nameRe keeps names file-safe: no separators (no path traversal), no
// leading dot (no hidden files, no "." / ".."), 1-128 chars. Same rules
// the dashboard store (internal/secrets) enforces.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidateName reports whether name is a legal secret name.
func ValidateName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("bad secret name %q (letters, digits, '.', '_' and '-', starting with a letter or digit)", name)
	}
	return nil
}

// Info describes one stored secret. It deliberately has no value field:
// nothing on the API or UI path may ever carry the value.
type Info struct {
	Name    string    `json:"name"`
	Bytes   int       `json:"bytes"`
	Updated time.Time `json:"updated"`
}

// Store is a directory of encrypted secret files keyed by one key file.
type Store struct {
	mu      sync.Mutex
	root    string
	keyFile string
	key     []byte
	aead    cipher.AEAD
}

// New opens the secrets store at root, creating it 0700 if missing, and
// loads the AES key from keyFile. If the key file does not exist it is
// created 0600 from crypto/rand; if it exists it must be exactly 32 bytes
// or New fails.
func New(root, keyFile string) (*Store, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("secrets: create root: %w", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, fmt.Errorf("secrets: root mode: %w", err)
	}
	key, err := loadOrCreateKey(keyFile)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secrets: aes: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secrets: gcm: %w", err)
	}
	return &Store{root: root, keyFile: keyFile, key: key, aead: aead}, nil
}

// loadOrCreateKey reads keyFile, or creates it 0600 with a fresh random
// key. An existing file that is not exactly 32 bytes is an error, not a
// silent re-key: that would orphan every stored secret.
func loadOrCreateKey(keyFile string) ([]byte, error) {
	key, err := os.ReadFile(keyFile)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, keyLen)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("secrets: generate key: %w", err)
		}
		if err := writeKeyAtomic(keyFile, key); err != nil {
			return nil, err
		}
		return key, nil
	}
	if err != nil {
		return nil, fmt.Errorf("secrets: read key: %w", err)
	}
	if len(key) != keyLen {
		return nil, fmt.Errorf("secrets: key file %s is %d bytes, want exactly %d", keyFile, len(key), keyLen)
	}
	return key, nil
}

// writeKeyAtomic writes the key file 0600 via temp file + rename.
func writeKeyAtomic(keyFile string, key []byte) error {
	tmp := keyFile + ".tmp"
	if err := os.WriteFile(tmp, key, 0o600); err != nil {
		return fmt.Errorf("secrets: write key: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("secrets: key mode: %w", err)
	}
	if err := os.Rename(tmp, keyFile); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("secrets: rename key: %w", err)
	}
	return nil
}

// path resolves a secret name to its file, refusing anything illegal.
func (s *Store) path(name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	return filepath.Join(s.root, name), nil
}

// Add encrypts value and stores it under name, atomically (temp file +
// rename) as a 0600 file holding nonce || AES-GCM ciphertext.
func (s *Store) Add(name, value string) error {
	if len(value) > MaxValueLen {
		return fmt.Errorf("secrets: value for %q is %d bytes, cap is %d", name, len(value), MaxValueLen)
	}
	path, err := s.path(name)
	if err != nil {
		return err
	}
	nonce := make([]byte, nonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("secrets: nonce: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	blob := s.aead.Seal(nonce, nonce, []byte(value), nil)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o600); err != nil {
		return fmt.Errorf("secrets: write %s: %w", name, err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("secrets: mode %s: %w", name, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("secrets: rename %s: %w", name, err)
	}
	return nil
}

// Get decrypts and returns the value stored under name. Only the CLI and
// tests call this; the API and the UI never do.
func (s *Store) Get(name string) (string, error) {
	path, err := s.path(name)
	if err != nil {
		return "", err
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("secrets: read %s: %w", name, err)
	}
	if len(blob) < nonceLen+s.aead.Overhead() {
		return "", fmt.Errorf("secrets: %s is corrupt (%d bytes)", name, len(blob))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	plain, err := s.aead.Open(nil, blob[:nonceLen], blob[nonceLen:], nil)
	if err != nil {
		return "", fmt.Errorf("secrets: %s does not decrypt (wrong key or corrupt file): %w", name, err)
	}
	return string(plain), nil
}

// Remove deletes the file stored under name.
func (s *Store) Remove(name string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("secrets: remove %s: %w", name, err)
	}
	return nil
}

// Names lists the stored secrets, sorted by name. Bytes is the plaintext
// length of the value (the ciphertext is 28 bytes longer: nonce + GCM
// tag); the value itself is never returned here.
func (s *Store) Names() ([]Info, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, fmt.Errorf("secrets: list root: %w", err)
	}
	out := make([]Info, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		// Skip anything we never wrote: hidden files, temp files, dirs.
		if e.IsDir() || name[0] == '.' {
			continue
		}
		if ValidateName(name) != nil {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Info{
			Name:    name,
			Bytes:   int(fi.Size()) - nonceLen - s.aead.Overhead(),
			Updated: fi.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

