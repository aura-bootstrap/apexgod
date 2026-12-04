package subtitleproc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testCacheMetadata(t *testing.T) CacheMetadata {
	t.Helper()
	_, metadata, err := NewCacheKey(CacheKey{
		InputSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		SourceStart: 1.25, SourceEnd: 3.75,
		Configuration: struct {
			Motion bool `json:"motion"`
		}{Motion: true},
		ResourceRevision: "fonts-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	return metadata
}

func TestCacheComputesOnceAndReusesAcrossVersions(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	metadata := testCacheMetadata(t)
	var calls atomic.Int32
	compute := func(ctx context.Context, output string) (CleanReport, error) {
		calls.Add(1)
		select {
		case <-ctx.Done():
			return CleanReport{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		return CleanReport{Frames: 3}, os.WriteFile(output, []byte("clean-video"), 0o600)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path, got, err := cache.GetOrCompute(context.Background(), metadata, compute)
			if err != nil || got.Key != metadata.Key {
				t.Errorf("并发缓存失败: %+v %v", got, err)
				return
			}
			if _, err := os.Stat(path); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("相同源区间计算了 %d 次", calls.Load())
	}
	if _, _, err := cache.GetOrCompute(context.Background(), metadata, compute); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("缓存命中仍重新计算")
	}
}

func TestCacheRejectsCorruptionAndIdentityChange(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	metadata := testCacheMetadata(t)
	compute := func(_ context.Context, output string) (CleanReport, error) {
		return CleanReport{}, os.WriteFile(output, []byte("v1"), 0o600)
	}
	path, _, err := cache.GetOrCompute(context.Background(), metadata, compute)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cache.GetOrCompute(context.Background(), metadata, compute); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "v1" {
		t.Fatalf("损坏缓存未重建: %q", data)
	}
}

func TestCacheRejectsPoisonedIdentityBeforeReuse(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	expected := testCacheMetadata(t)
	path, computed, err := cache.GetOrCompute(context.Background(), expected, func(_ context.Context, output string) (CleanReport, error) {
		return CleanReport{}, os.WriteFile(output, []byte("valid"), 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	computed.InputSHA256 = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	data, err := json.Marshal(computed)
	if err != nil {
		t.Fatal(err)
	}
	_, manifest := cache.Paths(expected.Key)
	if err := os.WriteFile(manifest, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	_, got, err := cache.GetOrCompute(context.Background(), expected, func(_ context.Context, output string) (CleanReport, error) {
		calls.Add(1)
		return CleanReport{}, os.WriteFile(output, []byte("rebuilt"), 0o600)
	})
	if err != nil || calls.Load() != 1 || got.cacheHit {
		t.Fatalf("身份污染的缓存被复用: calls=%d hit=%t err=%v", calls.Load(), got.cacheHit, err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "rebuilt" {
		t.Fatalf("身份污染缓存未重建: %q", data)
	}
}

func TestCacheCancellationDoesNotPublish(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	metadata := testCacheMetadata(t)
	ctx, cancel := context.WithCancel(context.Background())
	_, _, err = cache.GetOrCompute(ctx, metadata, func(context.Context, string) (CleanReport, error) {
		cancel()
		return CleanReport{}, context.Canceled
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("取消未传播: %v", err)
	}
	video, manifest := cache.Paths(metadata.Key)
	for _, path := range []string{video, manifest} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("取消后留下已提交缓存 %s", path)
		}
	}
}

func TestCacheWaiterCancellationKeepsOwnerCommit(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	metadata := testCacheMetadata(t)
	started := make(chan struct{})
	release := make(chan struct{})
	ownerDone := make(chan error, 1)
	go func() {
		_, _, err := cache.GetOrCompute(context.Background(), metadata, func(ctx context.Context, output string) (CleanReport, error) {
			close(started)
			select {
			case <-release:
				return CleanReport{Frames: 9}, os.WriteFile(output, []byte("committed"), 0o600)
			case <-ctx.Done():
				return CleanReport{}, ctx.Err()
			}
		})
		ownerDone <- err
	}()
	<-started
	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	waiterDone := make(chan error, 1)
	go func() {
		_, _, err := cache.GetOrCompute(waiterCtx, metadata, func(context.Context, string) (CleanReport, error) {
			t.Error("取消的等待者不得启动第二次清理")
			return CleanReport{}, nil
		})
		waiterDone <- err
	}()
	cancelWaiter()
	if err := <-waiterDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("等待者取消未返回: %v", err)
	}
	close(release)
	if err := <-ownerDone; err != nil {
		t.Fatalf("等待者取消影响拥有者: %v", err)
	}
	path, loaded, err := cache.Load(metadata.Key)
	if err != nil || loaded.Cleaning == nil || loaded.Cleaning.Frames != 9 {
		t.Fatalf("已提交缓存未保留: %+v %v", loaded, err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "committed" {
		t.Fatalf("缓存内容=%q", data)
	}
}

func TestCacheKeyIncludesConfigurationAndResource(t *testing.T) {
	base := testCacheMetadata(t)
	_, same, err := NewCacheKey(CacheKey{
		InputSHA256: base.InputSHA256, SourceStart: base.SourceStart, SourceEnd: base.SourceEnd,
		Configuration: struct {
			Motion bool `json:"motion"`
		}{Motion: true}, ResourceRevision: "fonts-1",
	})
	if err != nil || same.Key != base.Key {
		t.Fatalf("相同输入键不稳定: %v", err)
	}
	_, different, err := NewCacheKey(CacheKey{
		InputSHA256: base.InputSHA256, SourceStart: base.SourceStart, SourceEnd: base.SourceEnd,
		Configuration: struct {
			Motion bool `json:"motion"`
		}{Motion: false}, ResourceRevision: "fonts-1",
	})
	if err != nil || different.Key == base.Key {
		t.Fatal("配置变化未使缓存失效")
	}
	_, different, err = NewCacheKey(CacheKey{
		InputSHA256: base.InputSHA256, SourceStart: base.SourceStart, SourceEnd: base.SourceEnd,
		Configuration: struct {
			Motion bool `json:"motion"`
		}{Motion: true}, ResourceRevision: "fonts-2",
	})
	if err != nil || different.Key == base.Key {
		t.Fatal("资源版本变化未使缓存失效")
	}
}
