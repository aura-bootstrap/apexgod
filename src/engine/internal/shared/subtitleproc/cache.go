package subtitleproc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

const AlgorithmVersion = "subtitle-clean-v1"

type CacheKey struct {
	InputSHA256      string
	SourceStart      float64
	SourceEnd        float64
	Configuration    any
	Algorithm        string
	ResourceRevision string
}

type CacheMetadata struct {
	Key              string `json:"key"`
	cacheHit         bool
	InputSHA256      string       `json:"input_sha256"`
	SourceStart      float64      `json:"source_start"`
	SourceEnd        float64      `json:"source_end"`
	ConfigurationSHA string       `json:"configuration_sha256"`
	Algorithm        string       `json:"algorithm"`
	ResourceRevision string       `json:"resource_revision"`
	OutputSHA256     string       `json:"output_sha256"`
	Bytes            int64        `json:"bytes"`
	Cleaning         *CleanReport `json:"cleaning,omitempty"`
}

func FileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func NewCacheKey(key CacheKey) (string, CacheMetadata, error) {
	if len(key.InputSHA256) != 64 || key.SourceStart < 0 || key.SourceEnd <= key.SourceStart {
		return "", CacheMetadata{}, fmt.Errorf("清理缓存源身份或区间无效")
	}
	if key.Algorithm == "" {
		key.Algorithm = AlgorithmVersion
	}
	if key.ResourceRevision == "" {
		return "", CacheMetadata{}, fmt.Errorf("清理缓存资源版本为空")
	}
	configuration, err := json.Marshal(key.Configuration)
	if err != nil {
		return "", CacheMetadata{}, err
	}
	configurationSHA := sha256.Sum256(configuration)
	metadata := CacheMetadata{
		InputSHA256: key.InputSHA256, SourceStart: key.SourceStart, SourceEnd: key.SourceEnd,
		ConfigurationSHA: hex.EncodeToString(configurationSHA[:]), Algorithm: key.Algorithm, ResourceRevision: key.ResourceRevision,
	}
	identity, err := json.Marshal(metadata)
	if err != nil {
		return "", CacheMetadata{}, err
	}
	identitySHA := sha256.Sum256(identity)
	metadata.Key = hex.EncodeToString(identitySHA[:])
	return metadata.Key, metadata, nil
}

type Cache struct {
	root     string
	mu       sync.Mutex
	inflight map[string]*cacheFlight
}

type cacheFlight struct {
	done chan struct{}
	err  error
}

func NewCache(root string) (*Cache, error) {
	if root == "" {
		return nil, fmt.Errorf("清理缓存目录为空")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	return &Cache{root: root, inflight: make(map[string]*cacheFlight)}, nil
}

func (c *Cache) Paths(key string) (string, string) {
	return filepath.Join(c.root, key+".mp4"), filepath.Join(c.root, key+".json")
}

func (c *Cache) Load(key string) (string, CacheMetadata, error) {
	videoPath, metadataPath := c.Paths(key)
	data, err := os.ReadFile(metadataPath)
	if err != nil {
		return "", CacheMetadata{}, err
	}
	var metadata CacheMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return "", CacheMetadata{}, err
	}
	if metadata.Key != key || metadata.OutputSHA256 == "" || metadata.Bytes <= 0 {
		return "", CacheMetadata{}, fmt.Errorf("清理缓存元数据身份无效")
	}
	info, err := os.Stat(videoPath)
	if err != nil || info.Size() != metadata.Bytes {
		return "", CacheMetadata{}, fmt.Errorf("清理缓存媒体缺失或大小不符")
	}
	digest, err := FileSHA256(videoPath)
	if err != nil || digest != metadata.OutputSHA256 {
		return "", CacheMetadata{}, fmt.Errorf("清理缓存媒体摘要不符")
	}
	return videoPath, metadata, nil
}

func (c *Cache) Invalidate(key string) error {
	videoPath, metadataPath := c.Paths(key)
	if err := os.Remove(metadataPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(videoPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (c *Cache) GetOrCompute(ctx context.Context, expected CacheMetadata, compute func(context.Context, string) (CleanReport, error)) (string, CacheMetadata, error) {
	if expected.Key == "" {
		return "", CacheMetadata{}, fmt.Errorf("清理缓存键为空")
	}
	for {
		// Validation, invalidation and flight registration are one critical
		// section. Otherwise a waiter can invalidate a result between the
		// owner's rename and flight completion, or mistake a poisoned manifest
		// for a hit while another goroutine is rebuilding it.
		c.mu.Lock()
		if flight, ok := c.inflight[expected.Key]; ok {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", CacheMetadata{}, ctx.Err()
			case <-flight.done:
				if flight.err != nil {
					return "", CacheMetadata{}, flight.err
				}
				continue
			}
		}
		if path, metadata, err := c.Load(expected.Key); err == nil && cacheIdentityEqual(metadata, expected) {
			metadata.cacheHit = true
			c.mu.Unlock()
			return path, metadata, nil
		}
		if err := c.Invalidate(expected.Key); err != nil {
			c.mu.Unlock()
			return "", CacheMetadata{}, err
		}
		flight := &cacheFlight{done: make(chan struct{})}
		c.inflight[expected.Key] = flight
		c.mu.Unlock()
		path, metadata, err := c.compute(ctx, expected, compute)
		c.mu.Lock()
		flight.err = err
		delete(c.inflight, expected.Key)
		close(flight.done)
		c.mu.Unlock()
		return path, metadata, err
	}
}

func cacheIdentityEqual(a, b CacheMetadata) bool {
	return a.InputSHA256 == b.InputSHA256 && a.SourceStart == b.SourceStart && a.SourceEnd == b.SourceEnd &&
		a.ConfigurationSHA == b.ConfigurationSHA && a.Algorithm == b.Algorithm && a.ResourceRevision == b.ResourceRevision
}

func (c *Cache) compute(ctx context.Context, metadata CacheMetadata, compute func(context.Context, string) (CleanReport, error)) (path string, result CacheMetadata, returnErr error) {
	if err := ctx.Err(); err != nil {
		return "", CacheMetadata{}, err
	}
	videoPath, metadataPath := c.Paths(metadata.Key)
	temporary, err := os.CreateTemp(c.root, ".clean-"+strconv.Itoa(os.Getpid())+"-*.mp4")
	if err != nil {
		return "", CacheMetadata{}, err
	}
	temporaryPath := temporary.Name()
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return "", CacheMetadata{}, err
	}
	defer func() {
		if returnErr != nil {
			_ = os.Remove(temporaryPath)
		}
	}()
	cleaning, err := compute(ctx, temporaryPath)
	if err != nil {
		return "", CacheMetadata{}, err
	}
	metadata.Cleaning = &cleaning
	if err := ctx.Err(); err != nil {
		return "", CacheMetadata{}, err
	}
	info, err := os.Stat(temporaryPath)
	if err != nil || info.Size() <= 0 {
		return "", CacheMetadata{}, fmt.Errorf("清理缓存产物为空")
	}
	digest, err := FileSHA256(temporaryPath)
	if err != nil {
		return "", CacheMetadata{}, err
	}
	metadata.OutputSHA256 = digest
	metadata.Bytes = info.Size()
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return "", CacheMetadata{}, err
	}
	if err := os.Rename(temporaryPath, videoPath); err != nil {
		return "", CacheMetadata{}, err
	}
	if err := os.WriteFile(metadataPath+".tmp", data, 0o600); err != nil {
		_ = os.Remove(videoPath)
		return "", CacheMetadata{}, err
	}
	if err := os.Rename(metadataPath+".tmp", metadataPath); err != nil {
		_ = os.Remove(videoPath)
		_ = os.Remove(metadataPath + ".tmp")
		return "", CacheMetadata{}, err
	}
	return videoPath, metadata, nil
}
