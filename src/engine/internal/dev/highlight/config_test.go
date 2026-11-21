package highlight

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

func TestDefaultConfigAndValidation(t *testing.T) {
	config := DefaultConfig()
	if config.Media != (CenterMediaConfig{SubtitleEnabled: true, SceneThreshold: 0.3}) {
		t.Fatalf("media defaults: %+v", config.Media)
	}
	if config.Local != (LocalConfig{SubtitleEnabled: true, SceneThreshold: 0.3}) {
		t.Fatalf("local defaults: %+v", config.Local)
	}
	if config.AnalysisChain != string(domain.AnalysisChainAudioTextStreamV1) || config.AudioFeatureSchema != domain.AudioFeatureSchemaV1 || config.PromptVersion != domain.AudioTextPromptV1 || config.ModelExecution != string(domain.ModelExecutionCenter) || config.ScoreRoute != string(domain.ScoreRouteCenter) {
		t.Fatalf("execution defaults: %+v", config)
	}
	if config.HighlightAnalysisCfg != StreamAnalysisDefaults() {
		t.Fatalf("全新安装默认分析配置须携带完整流式默认值: %+v", config.HighlightAnalysisCfg)
	}
	// 模型名与推理地址不再是本机配置项:默认档无需任何显式模型即可运行。
	if err := config.Validate(); err != nil {
		t.Fatalf("center default rejected: %v", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
		field  string
	}{
		{"scene threshold", func(c *Config) { c.Media.SceneThreshold = 0 }, "media.scene_threshold"},
		{"identity", func(c *Config) { c.ModelExecution = "cloud" }, "model_execution"},
		{"chain", func(c *Config) { c.AnalysisChain = "" }, "analysis_chain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := localTestConfig()
			tc.mutate(&candidate)
			err := candidate.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("error=%v, want field %s", err, tc.field)
			}
		})
	}
}

func TestHighlightLocalValidationBoundaries(t *testing.T) {
	for _, test := range []struct {
		name      string
		threshold float64
		wantField string
	}{
		{"minimum scene threshold", 0.05, ""},
		{"maximum scene threshold", 0.95, ""},
		{"scene threshold below minimum", 0.049999, "media.scene_threshold"},
		{"scene threshold above maximum", 0.950001, "media.scene_threshold"},
		{"zero scene threshold", 0, "media.scene_threshold"},
		{"one scene threshold", 1, "media.scene_threshold"},
		{"NaN scene threshold", math.NaN(), "media.scene_threshold"},
		{"infinite scene threshold", math.Inf(1), "media.scene_threshold"},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := localTestConfig()
			candidate.Media.SceneThreshold = test.threshold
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
			if snapshot.Media != candidate.Media {
				t.Fatalf("快照媒体配置改变: got=%+v want=%+v", snapshot.Media, candidate.Media)
			}
		})
	}
}

func TestConfigManagerLoadDefaultsMissingLocalFields(t *testing.T) {
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	config := localTestConfig()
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
	for _, field := range []string{"subtitle_enabled", "scene_threshold"} {
		delete(local, field)
	}
	raw, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	seedManagerConfig(t, manager, raw)
	loaded, _, err := manager.Load(context.Background())
	if err != nil {
		t.Fatalf("缺少本地字段的旧配置无法加载: %v", err)
	}
	if loaded.Local != DefaultConfig().Local {
		t.Fatalf("旧配置缺省字段未保留默认语义: %+v", loaded.Local)
	}
}

func TestConfigManagerVersionsAndImmutableSecretRevisions(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	secrets := NewMemorySecretStore()
	manager := NewConfigManager(root, secrets)

	first, set, err := manager.Save(ctx, localTestConfig(), "sk-first-secret")
	if err != nil || !set {
		t.Fatalf("first save: set=%v err=%v", set, err)
	}
	firstRevision := first.SecretRevision
	if first.Version != 1 || firstRevision == "" {
		t.Fatalf("first version/revision: %+v", first)
	}
	updated := localTestConfig()
	updated.HighlightAnalysisCfg.Window.CandidateTargetSec = 14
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
	// 明文解析归模型中心;这里只校验历史修订未被轮换删除。
	if ok, err := secrets.Status(ctx, firstRevision); err != nil || !ok {
		t.Fatalf("old task revision dropped: ok=%v err=%v", ok, err)
	}
	if ok, err := secrets.Status(ctx, third.SecretRevision); err != nil || !ok {
		t.Fatalf("current revision unavailable: ok=%v err=%v", ok, err)
	}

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
	unknownChain := localTestConfig()
	unknownChain.AnalysisChain = ""
	if _, _, err := manager.Save(ctx, unknownChain, ""); err == nil {
		t.Fatal("unknown analysis chain accepted")
	}
	if _, _, err := manager.Save(ctx, localTestConfig(), "sk-old"); err != nil {
		t.Fatal(err)
	}
	before := readManagerConfig(t, manager)
	invalid := localTestConfig()
	invalid.Media.SceneThreshold = 0
	if _, _, err := manager.Save(ctx, invalid, "sk-new"); err == nil {
		t.Fatal("invalid local media saved")
	}
	after := readManagerConfig(t, manager)
	if string(after) != string(before) {
		t.Fatal("public config partially changed")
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

func TestInvalidConfigWritesNoSecret(t *testing.T) {
	ctx := context.Background()
	secrets := &putCountingSecretStore{MemorySecretStore: NewMemorySecretStore()}
	manager := NewConfigManager(t.TempDir(), secrets)
	saved, set, err := manager.Save(ctx, localTestConfig(), "sk-text-old")
	if err != nil || !set || saved.SecretRevision == "" {
		t.Fatalf("首次保存失败: %+v set=%t err=%v", saved, set, err)
	}
	if _, err := manager.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	beforePuts := secrets.puts
	invalid := localTestConfig()
	invalid.Media.SceneThreshold = 0
	if err := invalid.Validate(); err == nil {
		t.Fatal("非法本机媒体配置未被拒绝")
	}
	if _, _, err := manager.Save(ctx, invalid, "sk-text-new"); err == nil {
		t.Fatal("非法配置被保存")
	}
	if secrets.puts != beforePuts {
		t.Fatalf("非法配置拒绝前写入秘密: before=%d after=%d", beforePuts, secrets.puts)
	}
}
