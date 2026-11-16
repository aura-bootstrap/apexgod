package highlight

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

func localTestConfig() Config { return DefaultConfig() }

func TestLocalConfigAllowsEmptyKeyWithoutSecretStore(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), nil)
	saved, set, err := manager.Save(ctx, localTestConfig(), "")
	if err != nil || set || saved.SecretRevision != "" || saved.Version != 1 {
		t.Fatalf("center empty-key save: %+v set=%v err=%v", saved, set, err)
	}
	loaded, set, err := manager.Load(ctx)
	if err != nil || set || loaded.ModelExecution != string(domain.ModelExecutionCenter) || loaded.ScoreRoute != string(domain.ScoreRouteCenter) {
		t.Fatalf("center empty-key load: %+v set=%v err=%v", loaded, set, err)
	}
	snapshot, err := manager.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SecretRevision != "" {
		t.Fatalf("empty key produced a secret revision: %+v", snapshot)
	}
	if err := snapshot.Ref().Validate(); err != nil {
		t.Fatalf("empty center revision must be valid: %v", err)
	}
}

func TestLocalSecretRevisionIsImmutableAcrossLaterEdits(t *testing.T) {
	ctx := context.Background()
	secrets := NewMemorySecretStore()
	manager := NewConfigManager(t.TempDir(), secrets)
	first, set, err := manager.Save(ctx, localTestConfig(), "sk-local-first")
	if err != nil || !set || first.SecretRevision == "" {
		t.Fatalf("first center save: %+v set=%v err=%v", first, set, err)
	}
	updated := localTestConfig()
	updated.Analysis.CandidateTargetSec = 14
	second, set, err := manager.Save(ctx, updated, "")
	if err != nil || !set || second.SecretRevision != first.SecretRevision {
		t.Fatalf("blank key changed center revision: %+v set=%v err=%v", second, set, err)
	}
	third, _, err := manager.Save(ctx, updated, "sk-local-replacement")
	if err != nil || third.SecretRevision == first.SecretRevision {
		t.Fatalf("replacement did not create revision: %+v err=%v", third, err)
	}
	// 明文解析归模型中心;这里只证明轮换没有删除历史修订,旧快照身份仍可校验。
	if ok, err := secrets.Status(ctx, first.SecretRevision); err != nil || !ok {
		t.Fatalf("old snapshot revision dropped by rotation: ok=%v err=%v", ok, err)
	}
}

func TestPublicConfigHashExcludesSecretRevision(t *testing.T) {
	config := localTestConfig()
	config.Version = 4
	baseline := config.Ref().SHA256
	config.SecretRevision = "sr_private_revision"
	if got := config.Ref().SHA256; got != baseline {
		t.Fatalf("secret revision changed public hash: %s != %s", got, baseline)
	}
	config.Analysis.CandidateTargetSec = 14
	if got := config.Ref().SHA256; got == baseline {
		t.Fatal("public analysis change did not change hash")
	}
	config.Analysis.CandidateTargetSec = StreamAnalysisDefaults().CandidateTargetSec
	config.Local.SceneThreshold = 0.42
	if got := config.Ref().SHA256; got == baseline {
		t.Fatal("local media change did not change hash")
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"api_key", "sk-local", "SecretARN", "SecretVersionID"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("public config leaked %q: %s", forbidden, encoded)
		}
	}
}

func TestDefaultLocalDoesNotMigrateExplicitLegacyCloudConfig(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	loaded, set, err := manager.Load(ctx)
	if err != nil || set || loaded.Version != 0 || loaded.ModelExecution != string(domain.ModelExecutionCenter) || loaded.ScoreRoute != string(domain.ScoreRouteCenter) {
		t.Fatalf("missing config defaults: %+v set=%v err=%v", loaded, set, err)
	}
	if _, err := manager.Snapshot(ctx); err == nil {
		t.Fatal("unsaved center default produced a task snapshot")
	}

	legacy := legacyConfigDefaults()
	legacy.Version = 7
	legacy.Scoring.Model = "ep-existing-cloud"
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	delete(object, "model_execution")
	delete(object, "score_route")
	raw, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	seedManagerConfig(t, manager, raw)
	loaded, _, err = manager.Load(ctx)
	if err != nil || loaded.ModelExecution != "cloud" || loaded.ScoreRoute != "direct" || loaded.AnalysisChain != "" {
		t.Fatalf("legacy cloud selection was migrated: %+v err=%v", loaded, err)
	}
	if _, err := manager.Snapshot(ctx); err == nil {
		t.Fatal("legacy visual config was accepted for a new task")
	}
	if _, _, err := manager.Save(ctx, loaded, "sk-cloud"); err == nil {
		t.Fatal("legacy config was silently saved as a new task")
	}
	// 云端音频文本档只以历史档案形式存在:直接落盘构造,投影后不再可运行。
	explicit := legacyConfigDefaults()
	explicit.Version = 8
	explicit.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	explicit.AudioFeatureSchema = domain.AudioFeatureSchemaV1
	explicit.PromptVersion = domain.AudioTextPromptV1
	explicit.Analysis = LegacyAnalysisDefaults()
	explicit.ModelExecution, explicit.ScoreRoute = "cloud", "direct"
	explicit.Scoring = legacyScoringWire{
		Provider: "volcano", BaseURL: "https://ark.cn-beijing.volces.com/api/v3",
		Model: "ep-existing-cloud", TimeoutSec: 120,
	}
	raw, err = json.Marshal(explicit)
	if err != nil {
		t.Fatal(err)
	}
	seedManagerConfig(t, manager, raw)
	saved, _, err := manager.Load(ctx)
	if err != nil || saved.ModelExecution != "cloud" || saved.ScoreRoute != "direct" {
		t.Fatalf("explicit cloud audio-text archive: %+v err=%v", saved, err)
	}
	if err := saved.Validate(); err == nil {
		t.Fatal("历史云端音频文本档投影后仍可运行")
	}
}

func TestCenterSaveNeverReusesCloudDestinationSecret(t *testing.T) {
	ctx := context.Background()
	secrets := NewMemorySecretStore()
	manager := NewConfigManager(t.TempDir(), secrets)
	// 云端档由历史落盘构造:保存入口不再接受云端路由。
	cloud := legacyConfigDefaults()
	cloud.Version = 1
	cloud.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	cloud.AudioFeatureSchema = domain.AudioFeatureSchemaV1
	cloud.PromptVersion = domain.AudioTextPromptV1
	cloud.Analysis = LegacyAnalysisDefaults()
	cloud.ModelExecution, cloud.ScoreRoute = "cloud", "direct"
	cloud.SecretRevision = "rev-cloud-destination"
	if err := secrets.Put(ctx, cloud.SecretRevision, []byte("sk-cloud-destination")); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cloud)
	if err != nil {
		t.Fatal(err)
	}
	seedManagerConfig(t, manager, raw)
	center, set, err := manager.Save(ctx, localTestConfig(), "sk-center-destination")
	if err != nil || !set || center.SecretRevision == cloud.SecretRevision {
		t.Fatalf("cloud secret reused for center: %+v set=%v err=%v", center, set, err)
	}
	if center.ModelExecution != string(domain.ModelExecutionCenter) || center.ScoreRoute != string(domain.ScoreRouteCenter) {
		t.Fatalf("save did not converge identity: %+v", center)
	}
	// 历史云端修订不被新任务删除,旧档案证据保持可查。
	if ok, err := secrets.Status(ctx, cloud.SecretRevision); err != nil || !ok {
		t.Fatalf("historical cloud revision was destroyed: ok=%v err=%v", ok, err)
	}
}
