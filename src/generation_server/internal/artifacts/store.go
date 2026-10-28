package artifacts

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ObjectMetadata struct {
	Size   int64
	SHA256 string
}

type UploadAuthorization struct {
	URL             string
	RequiredHeaders map[string]string
	ExpiresAt       time.Time
}

// Store privately persists normalized objects and issues short, key-scoped URLs.
type Store interface {
	Put(context.Context, string, io.Reader) (ObjectMetadata, error)
	Delete(context.Context, string) error
	PresignGet(context.Context, string, time.Duration) (string, error)
	PresignPut(context.Context, string, int64, string, time.Duration) (UploadAuthorization, error)
	ReadObject(context.Context, string, int64) ([]byte, ObjectMetadata, error)
	RetainImageForJob(context.Context, string) error
}

const (
	imageRetentionTag = "fengshen-retention"
	unusedImageTag    = imageRetentionTag + "=unused"
)

func validImageRetentionKey(key string) bool {
	return len(key) > len("images//source") && len(key) <= 512 &&
		strings.HasPrefix(key, "images/") && strings.HasSuffix(key, "/source")
}

type memoryObject struct {
	data      []byte
	retention string
}

// MemoryStore provides deterministic offline storage plus authenticated URLs that
// can be opened with OpenURL in tests/development. Raw objects are never public.
type MemoryStore struct {
	mu      sync.Mutex
	objects map[string]memoryObject
	key     [32]byte
	now     func() time.Time
}

func NewMemoryStore() *MemoryStore {
	store := &MemoryStore{objects: make(map[string]memoryObject), now: time.Now}
	if _, err := rand.Read(store.key[:]); err != nil {
		panic(err)
	}
	return store
}

func (s *MemoryStore) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

func (s *MemoryStore) Put(_ context.Context, key string, reader io.Reader) (ObjectMetadata, error) {
	if key == "" || reader == nil {
		return ObjectMetadata{}, errors.New("object key and body are required")
	}
	hash := sha256.New()
	data, err := io.ReadAll(io.TeeReader(reader, hash))
	if err != nil {
		return ObjectMetadata{}, err
	}
	s.mu.Lock()
	s.objects[key] = memoryObject{data: append([]byte(nil), data...)}
	s.mu.Unlock()
	return ObjectMetadata{Size: int64(len(data)), SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (s *MemoryStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	delete(s.objects, key)
	s.mu.Unlock()
	return nil
}

func (s *MemoryStore) RetainImageForJob(_ context.Context, key string) error {
	if !validImageRetentionKey(key) {
		return errors.New("invalid private image key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	object, exists := s.objects[key]
	if !exists {
		return errors.New("object not found")
	}
	object.retention = "job"
	s.objects[key] = object
	return nil
}

func (s *MemoryStore) signature(key string, expires int64) string {
	mac := hmac.New(sha256.New, s.key[:])
	fmt.Fprintf(mac, "%s\x00%d", key, expires)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *MemoryStore) PresignGet(_ context.Context, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > 15*time.Minute {
		return "", errors.New("download TTL must be in (0, 15m]")
	}
	s.mu.Lock()
	_, exists := s.objects[key]
	s.mu.Unlock()
	if !exists {
		return "", errors.New("object not found")
	}
	expires := s.now().Add(ttl).Unix()
	encodedKey := base64.RawURLEncoding.EncodeToString([]byte(key))
	return fmt.Sprintf("memory://artifact?key=%s&expires=%d&signature=%s", url.QueryEscape(encodedKey), expires, url.QueryEscape(s.signature(key, expires))), nil
}

func (s *MemoryStore) OpenURL(rawURL string) ([]byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "memory" {
		return nil, errors.New("invalid memory object URL")
	}
	keyBytes, err := base64.RawURLEncoding.DecodeString(parsed.Query().Get("key"))
	if err != nil {
		return nil, err
	}
	key := string(keyBytes)
	expires, err := strconv.ParseInt(parsed.Query().Get("expires"), 10, 64)
	if err != nil || s.now().Unix() >= expires {
		return nil, errors.New("expired object URL")
	}
	expected := s.signature(key, expires)
	if !hmac.Equal([]byte(expected), []byte(parsed.Query().Get("signature"))) {
		return nil, errors.New("invalid object URL signature")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	object, exists := s.objects[key]
	if !exists {
		return nil, errors.New("object not found")
	}
	return append([]byte(nil), object.data...), nil
}

var _ Store = (*MemoryStore)(nil)
