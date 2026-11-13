package adminapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type rememberStore interface {
	Load() (string, error)
	Save(string) error
	Clear() error
}

type memoryRememberStore struct {
	mu    sync.Mutex
	token string
}

func (s *memoryRememberStore) Load() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token, nil
}

func (s *memoryRememberStore) Save(token string) error {
	s.mu.Lock()
	s.token = token
	s.mu.Unlock()
	return nil
}

func (s *memoryRememberStore) Clear() error {
	return s.Save("")
}

type fileRememberStore struct {
	path string
}

func newFileRememberStore(exeDir string, getenv func(string) string) *fileRememberStore {
	migrateLegacyRemember(exeDir)
	return fileRememberStoreAt(exeDir, strings.EqualFold(strings.TrimSpace(getenv("FENGSHEN_SLICER_RUNTIME")), "test"))
}

// migrateLegacyRemember moves pre-existing APPDATA remember records beside the
// engine exe (best-effort) and removes the legacy dir once empty.
func migrateLegacyRemember(exeDir string) {
	base, err := os.UserConfigDir()
	if err != nil {
		return
	}
	legacyDir := filepath.Join(base, "FengshenCardAdmin")
	for _, name := range []string{"remember.json", "remember-sandbox.json"} {
		src := filepath.Join(legacyDir, name)
		dst := filepath.Join(exeDir, name)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if _, err := os.Stat(dst); err == nil {
			_ = os.Remove(src)
			continue
		}
		if err := os.Rename(src, dst); err == nil {
			continue
		}
		raw, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			continue
		}
		_ = os.Remove(src)
	}
	_ = os.Remove(legacyDir)
}

func fileRememberStoreAt(dir string, testRuntime bool) *fileRememberStore {
	name := "remember.json"
	if testRuntime {
		name = "remember-sandbox.json"
	}
	return &fileRememberStore{path: filepath.Join(dir, name)}
}

func (s *fileRememberStore) Load() (string, error) {
	body, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var record struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(body, &record) != nil {
		return "", nil
	}
	return strings.TrimSpace(record.Token), nil
}

func (s *fileRememberStore) Save(token string) error {
	if token == "" {
		return s.Clear()
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Token string `json:"token"`
	}{Token: token})
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, body, 0o600)
}

func (s *fileRememberStore) Clear() error {
	err := os.Remove(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
