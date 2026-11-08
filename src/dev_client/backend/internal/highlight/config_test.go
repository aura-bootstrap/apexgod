package highlight

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
)

func validTestConfig() Config {
	config := DefaultConfig()
	config.Scoring = ScoringConfig{Provider: ProviderVolcano, BaseURL: VolcanoBaseURL, Model: "ep-test-model", TimeoutSec: DefaultTimeout}
	config.ModelExecution = "cloud"
	config.ScoreRoute = "direct"
	return config
}

func TestDefaultConfigAndValidation(t *testing.T) {
	config := DefaultConfig()
	if config.Local.TranscriptCacheDir != "highlight-cache" {
		t.Fatalf("local defaults: %+v", config.Local)
	}
	if config.Scoring.Provider != ProviderLocal || config.Scoring.BaseURL != LocalBaseURL || config.Scoring.TimeoutSec != 120 || config.Scoring.VisionEnabled || config.Scoring.Model != "" {
		t.Fatalf("defaults: %+v", config.Scoring)
	}
	if config.AnalysisChain != "audio_text_stream_v1" || config.AudioFeatureSchema != "audio_features_v1" || config.PromptVersion != "audio_text_prompt_v1" || config.ModelExecution != "local" || config.ScoreRoute != "loopback" {
		t.Fatalf("execution defaults: %+v", config)
	}
	if config.Analysis != StreamAnalysisDefaults() {
		t.Fatalf("全新安装默认分析配置须携带完整流式默认值: %+v", config.Analysis)
	}
	if err := config.Validate(); err == nil {
		t.Fatal("local default accepted without an explicit model")
	}
	config.Scoring.Model = "qwen2.5:3b"
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
		field  string
	}{
		{"model", func(c *Config) { c.Scoring.Model = "" }, "scoring.model"},
		{"url", func(c *Config) { c.Scoring.BaseURL = "http://example.com" }, "scoring.base_url"},
		{"timeout", func(c *Config) { c.Scoring.TimeoutSec = 0 }, "scoring.timeout_sec"},
		{"deepseek vision", func(c *Config) {
			c.Scoring.Provider = ProviderDeepSeek
			c.Scoring.BaseURL = DeepSeekBaseURL
			c.Scoring.Model = "deepseek-chat"
			c.Scoring.VisionEnabled = true
		}, "scoring.vision_enabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := validTestConfig()
			tc.mutate(&candidate)
			err := candidate.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("error=%v, want field %s", err, tc.field)
			}
		})
	}
	loopback := validTestConfig()
	loopback.Scoring.BaseURL = "http://127.0.0.1:18090"
	if err := loopback.Validate(); err != nil {
		t.Fatalf("loopback development URL rejected: %v", err)
	}
}

func TestHighlightLocalValidationBoundaries(t *testing.T) {
	for _, test := range []struct {
		name      string
		threads   int
		threshold float64
		wantField string
	}{
		{"automatic threads", 0, 0.3, ""},
		{"maximum threads", 64, 0.3, ""},
		{"minimum scene threshold", 4, 0.05, ""},
		{"maximum scene threshold", 4, 0.95, ""},
		{"negative threads", -1, 0.3, "local.whisper_threads"},
		{"threads above maximum", 65, 0.3, "local.whisper_threads"},
		{"scene threshold below minimum", 4, 0.049999, "local.scene_threshold"},
		{"scene threshold above maximum", 4, 0.950001, "local.scene_threshold"},
		{"zero scene threshold", 4, 0, "local.scene_threshold"},
		{"one scene threshold", 4, 1, "local.scene_threshold"},
		{"NaN scene threshold", 4, math.NaN(), "local.scene_threshold"},
		{"infinite scene threshold", 4, math.Inf(1), "local.scene_threshold"},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := validTestConfig()
			candidate.Local.WhisperThreads = test.threads
			candidate.Local.SceneThreshold = test.threshold
			err := candidate.Validate()
			if test.wantField != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantField) {
					t.Fatalf("error=%v, want field %s", err, test.wantField)
				}
				return
			}
			if err != nil {
				t.Fatalf("合法本地边界值被拒绝: %v", err)
			}

			manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
			if _, _, err := manager.Save(context.Background(), candidate, "sk-boundary-test"); err != nil {
				t.Fatalf("合法本地边界值无法保存: %v", err)
			}
			snapshot, err := manager.Snapshot(context.Background())
			if err != nil {
				t.Fatalf("合法本地边界值无法从快照解析: %v", err)
			}
			if snapshot.Local != candidate.Local {
				t.Fatalf("快照本地配置改变: got=%+v want=%+v", snapshot.Local, candidate.Local)
			}
		})
	}
}

func TestConfigManagerLoadDefaultsMissingLocalFields(t *testing.T) {
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	config := validTestConfig()
	config.Version = 1
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	local := object["local"].(map[string]any)
	for _, field := range []string{"subtitle_enabled", "transcript_cache_dir", "whisper_threads", "scene_threshold"} {
		delete(local, field)
	}
	raw, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := manager.Load(context.Background())
	if err != nil {
		t.Fatalf("缺少本地字段的旧配置无法加载: %v", err)
	}
	defaults := DefaultConfig().Local
	if loaded.Local.SubtitleEnabled != defaults.SubtitleEnabled || loaded.Local.TranscriptCacheDir != "highlight-cache" || loaded.Local.WhisperThreads != defaults.WhisperThreads || loaded.Local.SceneThreshold != defaults.SceneThreshold {
		t.Fatalf("旧配置缺省字段未保留默认语义: %+v", loaded.Local)
	}
}

func TestConfigManagerVersionsAndImmutableSecretRevisions(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	secrets := NewMemorySecretStore()
	manager := NewConfigManager(root, secrets)

	first, set, err := manager.Save(ctx, validTestConfig(), "sk-first-secret")
	if err != nil || !set {
		t.Fatalf("first save: set=%v err=%v", set, err)
	}
	firstRevision := first.SecretRevision
	if first.Version != 1 || firstRevision == "" {
		t.Fatalf("first version/revision: %+v", first)
	}
	updated := validTestConfig()
	updated.Scoring.Model = "ep-new-model"
	second, set, err := manager.Save(ctx, updated, "")
	if err != nil || !set || second.Version != 2 || second.SecretRevision != firstRevision {
		t.Fatalf("blank key must retain revision: %+v set=%v err=%v", second, set, err)
	}
	third, _, err := manager.Save(ctx, updated, "sk-replacement-secret")
	if err != nil || third.Version != 3 || third.SecretRevision == firstRevision {
		t.Fatalf("replacement: %+v err=%v", third, err)
	}
	oldSnapshot, err := manager.Snapshot(ctx)
	if err != nil || oldSnapshot.SecretRevision != third.SecretRevision {
		t.Fatalf("current snapshot: %+v err=%v", oldSnapshot, err)
	}
	oldKey, err := manager.ResolveSecret(ctx, first)
	if err != nil || string(oldKey) != "sk-first-secret" {
		t.Fatalf("old task key resolution changed: err=%v", err)
	}
	clear(oldKey)
	currentKey, err := manager.ResolveSecret(ctx, third)
	if err != nil || string(currentKey) != "sk-replacement-secret" {
		t.Fatalf("current key resolution: err=%v", err)
	}
	clear(currentKey)

	encoded, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"sk-first-secret", "sk-replacement-secret", "api_key", "SecretARN", "SecretVersionID"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("snapshot leaked %q: %s", forbidden, encoded)
		}
	}
	disk, err := os.ReadFile(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(disk), "sk-replacement-secret") || strings.Contains(string(disk), "api_key") {
		t.Fatalf("public config contains secret: %s", disk)
	}
	if _, set, err := manager.Load(ctx); err != nil || !set {
		t.Fatalf("load status: set=%v err=%v", set, err)
	}
}

func TestConfigManagerFailureDoesNotPartiallyUpdate(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	if _, _, err := manager.Save(ctx, validTestConfig(), ""); err == nil {
		t.Fatal("initial save without key accepted")
	}
	if _, _, err := manager.Save(ctx, validTestConfig(), "sk-old"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	invalid := validTestConfig()
	invalid.Scoring.Provider = ProviderDeepSeek
	invalid.Scoring.BaseURL = DeepSeekBaseURL
	invalid.Scoring.Model = "deepseek-reasoner"
	invalid.Scoring.VisionEnabled = true
	if _, _, err := manager.Save(ctx, invalid, "sk-new"); err == nil {
		t.Fatal("invalid provider/vision saved")
	}
	after, err := os.ReadFile(manager.Path())
	if err != nil || string(after) != string(before) {
		t.Fatalf("public config partially changed: %v", err)
	}
}

func TestMemorySecretStoreImmutableAndConcurrentReads(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySecretStore()
	if err := store.Put(ctx, "rev_one", []byte("value")); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, "rev_one", []byte("replacement")); err != ErrSecretExists {
		t.Fatalf("overwrite error=%v", err)
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, err := store.Get(ctx, "rev_one")
			if err != nil || string(value) != "value" {
				t.Errorf("concurrent get: %q %v", value, err)
			}
			value[0] = 'X'
		}()
	}
	wg.Wait()
	value, _ := store.Get(ctx, "rev_one")
	if string(value) != "value" {
		t.Fatalf("caller mutated stored value: %q", value)
	}
}

type putCountingSecretStore struct {
	*MemorySecretStore
	puts int
}

func (s *putCountingSecretStore) Put(ctx context.Context, revision string, plaintext []byte) error {
	s.puts++
	return s.MemorySecretStore.Put(ctx, revision, plaintext)
}

func TestLocalVisionSecretLifecycleAndNoCloudWrites(t *testing.T) {
	ctx := context.Background()
	secrets := &putCountingSecretStore{MemorySecretStore: NewMemorySecretStore()}
	manager := NewConfigManager(t.TempDir(), secrets)
	initial := DefaultConfig()
	initial.Scoring.Model = "qwen2.5:7b"
	initial.LocalVision.Enabled = true
	initial.LocalVision.Model = "qwen2.5vl:7b"
	saved, textSet, visionSet, err := manager.SaveWithKeys(ctx, initial, "sk-text-old", "sk-vision-old")
	if err != nil || !textSet || !visionSet || saved.SecretRevision == saved.LocalVision.SecretRevision {
		t.Fatalf("双秘密保存失败: %+v text=%t vision=%t err=%v", saved, textSet, visionSet, err)
	}
	withoutRevision := saved.LocalVision
	withoutRevision.SecretRevision = ""
	changedModel := saved
	changedModel.LocalVision.Model = "qwen2.5vl:32b"
	if saved.LocalVision.PublicSHA256() != withoutRevision.PublicSHA256() || saved.Ref().SHA256 == changedModel.Ref().SHA256 {
		t.Fatal("视觉公开身份或秘密哈希边界错误")
	}
	frozen, err := manager.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rotated := saved
	rotated.LocalVision.Model = "qwen2.5vl:32b"
	if _, _, _, err := manager.SaveWithKeys(ctx, rotated, "sk-text-new", "sk-vision-new"); err != nil {
		t.Fatal(err)
	}
	vision, err := manager.ResolveLocalVisionSecret(ctx, frozen)
	if err != nil || string(vision) != "sk-vision-old" {
		t.Fatalf("固定视觉秘密被轮换: %q err=%v", vision, err)
	}
	clear(vision)
	beforePuts := secrets.puts
	cloud := validTestConfig()
	if _, _, _, err := manager.SaveWithKeys(ctx, cloud, "sk-cloud-text", "sk-cloud-vision"); err == nil {
		t.Fatal("云端视觉 Key 未被拒绝")
	}
	if secrets.puts != beforePuts {
		t.Fatalf("云端拒绝前写入文本秘密: before=%d after=%d", beforePuts, secrets.puts)
	}
	cloud.LocalVision.Enabled = true
	cloud.LocalVision.Model = "qwen2.5vl:7b"
	if _, _, _, err := manager.SaveWithKeys(ctx, cloud, "sk-cloud-text", ""); err == nil {
		t.Fatal("云端启用本地视觉未被拒绝")
	}
	if secrets.puts != beforePuts {
		t.Fatal("非法云端视觉配置写入秘密")
	}
}
