// Package secret provides immutable, revisioned local secret storage for
// highlight model credentials. Production storage is DPAPI ciphertext only.
package secret

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

var (
	ErrSecretUnavailable = errors.New("本机安全秘密存储不可用")
	ErrSecretNotFound    = errors.New("秘密修订不存在")
	ErrSecretExists      = errors.New("秘密修订已存在且不可覆盖")
)

// Store stores one immutable value per opaque revision.
type Store interface {
	Put(ctx context.Context, revision string, plaintext []byte) error
	Get(ctx context.Context, revision string) ([]byte, error)
	Status(ctx context.Context, revision string) (bool, error)
}

// SecretStore retains the original descriptive interface name for clients.
type SecretStore = Store

func NewSecretRevision() (string, error) {
	var value [24]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("生成秘密修订失败: %w", err)
	}
	return "sr_" + hex.EncodeToString(value[:]), nil
}

var revisionPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)

func validRevision(revision string) bool { return revisionPattern.MatchString(revision) }

// MemorySecretStore is an immutable in-memory fake for deterministic tests and
// local simulation. Production construction uses NewSecretStore instead.
type MemorySecretStore struct {
	mu     sync.RWMutex
	values map[string][]byte
}

func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{values: make(map[string][]byte)}
}

func (s *MemorySecretStore) Put(ctx context.Context, revision string, plaintext []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validRevision(revision) || len(plaintext) == 0 {
		return fmt.Errorf("秘密修订或内容无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.values[revision]; exists {
		return ErrSecretExists
	}
	s.values[revision] = append([]byte(nil), plaintext...)
	return nil
}

func (s *MemorySecretStore) Get(ctx context.Context, revision string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	value, exists := s.values[revision]
	if !exists {
		return nil, ErrSecretNotFound
	}
	return append([]byte(nil), value...), nil
}

func (s *MemorySecretStore) Status(ctx context.Context, revision string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, exists := s.values[revision]
	return exists, nil
}

// DPAPISecretStore persists DPAPI ciphertext only. The platform protect and
// unprotect functions fail explicitly on non-Windows; there is no plaintext
// fallback path.
type DPAPISecretStore struct {
	root string
	mu   sync.Mutex
}

func NewSecretStore(root string) SecretStore { return &DPAPISecretStore{root: root} }

var ciphertextHeader = []byte{'F', 'S', 'H', 'S', 1, 0}

func (s *DPAPISecretStore) path(revision string) (string, error) {
	if !validRevision(revision) {
		return "", fmt.Errorf("秘密修订格式无效")
	}
	return filepath.Join(s.root, revision+".bin"), nil
}

func (s *DPAPISecretStore) Put(ctx context.Context, revision string, plaintext []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := s.path(revision)
	if err != nil {
		return err
	}
	if len(plaintext) == 0 {
		return fmt.Errorf("秘密内容为空")
	}
	ciphertext, err := protectSecret(plaintext)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSecretUnavailable, err)
	}
	defer clear(ciphertext)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(path); err == nil {
		return ErrSecretExists
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(s.root, ".secret-*.tmp")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return err
	}
	payload := append(append([]byte(nil), ciphertextHeader...), ciphertext...)
	if _, err := file.Write(payload); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return atomicReplace(tmp, path)
}

func (s *DPAPISecretStore) Get(ctx context.Context, revision string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := s.path(revision)
	if err != nil {
		return nil, err
	}
	payload, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, ErrSecretNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(payload) <= len(ciphertextHeader) || string(payload[:len(ciphertextHeader)]) != string(ciphertextHeader) {
		return nil, fmt.Errorf("秘密密文格式无效")
	}
	plaintext, err := unprotectSecret(payload[len(ciphertextHeader):])
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSecretUnavailable, err)
	}
	return plaintext, nil
}

func (s *DPAPISecretStore) Status(ctx context.Context, revision string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := secretPlatformAvailable(); err != nil {
		return false, fmt.Errorf("%w: %v", ErrSecretUnavailable, err)
	}
	path, err := s.path(revision)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}
