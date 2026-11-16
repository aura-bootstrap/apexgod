package config

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/secret"
	"fengshen-slicer/engine/internal/user/store"
)

type countingHighlightSecretStore struct {
	*secret.MemorySecretStore
	puts    int
	gets    int
	status  int
	getRevs []string
}

func newCountingHighlightSecretStore() *countingHighlightSecretStore {
	return &countingHighlightSecretStore{MemorySecretStore: secret.NewMemorySecretStore()}
}

func (s *countingHighlightSecretStore) Put(ctx context.Context, revision string, plaintext []byte) error {
	s.puts++
	return s.MemorySecretStore.Put(ctx, revision, plaintext)
}

func (s *countingHighlightSecretStore) Get(ctx context.Context, revision string) ([]byte, error) {
	s.gets++
	s.getRevs = append(s.getRevs, revision)
	return s.MemorySecretStore.Get(ctx, revision)
}

func (s *countingHighlightSecretStore) Status(ctx context.Context, revision string) (bool, error) {
	s.status++
	return s.MemorySecretStore.Status(ctx, revision)
}

func validUserHighlightConfig() HighlightConfig {
	return DefaultHighlightConfig()
}

func centerHighlightSnapshot(config HighlightConfig) HighlightExecutionSnapshot {
	return HighlightExecutionSnapshot{
		Local: config.Local, Analysis: config.Analysis,
		ConfigRef: config.Ref(), AnalysisChain: config.AnalysisChain,
		AudioFeatureSchema: config.AudioFeatureSchema, PromptVersion: config.PromptVersion,
		ModelExecution: config.ModelExecution, ScoreRoute: config.ScoreRoute,
	}
}

// legacyUserCloudHighlightConfig 构造历史云端档案。cloud/highlight_api 与
// scoring 子域已是只读 wire 字面量:枚举收敛为 center 单值后,这种身份只能来自
// 升级前的落盘文件,不可运行,只供解码兼容与 fail-closed 回归。
func legacyUserCloudHighlightConfig() legacyHighlightConfigWire {
	config := legacyHighlightConfigDefaults()
	config.ModelExecution = "cloud"
	config.ScoreRoute = "highlight_api"
	config.Scoring.Provider = "deepseek"
	config.Scoring.BaseURL = "https://api.deepseek.com/v1"
	config.Scoring.Model = "deepseek-chat"
	config.SecretRevision = ""
	return config
}

func TestHighlightConfigDefaultOnlyForMissingFileAndLegacyCloudPreserved(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	secrets := newCountingHighlightSecretStore()
	manager := NewHighlightConfigManager(root, secrets)
	initial, set, err := manager.Load(ctx)
	if err != nil || set || initial.Version != 0 || initial.ModelExecution != string(domain.ModelExecutionCenter) || initial.ScoreRoute != string(domain.ScoreRouteCenter) {
		t.Fatalf("全新默认配置错误: %+v set=%t err=%v", initial, set, err)
	}
	if _, err := manager.Snapshot(ctx); err == nil {
		t.Fatal("未保存的默认配置不得启动任务")
	}

	legacy := legacyHighlightConfigDefaults()
	legacy.Version = 7
	legacy.Scoring.Model = "legacy-cloud-model"
	writeHighlightArchive(t, root, legacy)
	loaded, set, err := manager.Load(ctx)
	if err != nil || set || loaded.Version != 7 || loaded.ModelExecution != "cloud" || loaded.ScoreRoute != "highlight_api" {
		t.Fatalf("已有 cloud 被迁移或丢失: %+v set=%t err=%v", loaded, set, err)
	}
	if err := loaded.Validate(); err == nil {
		t.Fatal("历史云端身份仍可运行")
	}
	if _, err := manager.Snapshot(ctx); err == nil || !strings.Contains(err.Error(), "旧视觉配置") {
		t.Fatalf("legacy 当前配置不得用于新任务: %v", err)
	}
	if secrets.puts != 0 || secrets.gets != 0 || secrets.status != 0 {
		t.Fatalf("读取云端配置触碰了本机秘密: %+v", secrets)
	}
}

func TestHighlightConfigKeyLifecycleCanonicalVersionAndFixedSnapshot(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	secrets := newCountingHighlightSecretStore()
	manager := NewHighlightConfigManager(root, secrets)
	first, set, err := manager.Save(ctx, validUserHighlightConfig(), "")
	if err != nil || set || first.Version != 1 || first.SecretRevision != "" {
		t.Fatalf("无 Key 保存失败: %+v set=%t err=%v", first, set, err)
	}
	if snapshot, err := manager.Snapshot(ctx); err != nil || snapshot.SecretRevision != "" {
		t.Fatalf("无 Key 配置不可启动: %+v err=%v", snapshot, err)
	}
	second, set, err := manager.Save(ctx, first, "sk-fixed-old")
	if err != nil || !set || second.Version != 2 || second.SecretRevision == "" || second.SecretRevision == first.SecretRevision {
		t.Fatalf("固定 Key 保存失败: %+v set=%t err=%v", second, set, err)
	}
	if len(second.Ref().SHA256) != 64 {
		t.Fatal("canonical 哈希长度错误")
	}
	withoutSecret := second
	withoutSecret.SecretRevision = ""
	if second.Ref().SHA256 != withoutSecret.Ref().SHA256 {
		t.Fatal("秘密 revision 进入 canonical SHA-256")
	}
	exportChanged := second
	exportChanged.Export = &HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 5, Max: 40, Default: 40}}
	if second.Ref().SHA256 != exportChanged.Ref().SHA256 {
		t.Fatal("本地导出覆盖进入 canonical SHA-256")
	}
	analysisChanged := second
	analysisChanged.Analysis.CandidateTargetSec = 14
	if second.Ref().SHA256 == analysisChanged.Ref().SHA256 {
		t.Fatal("公开执行参数变化未改变 canonical SHA-256")
	}
	thresholdChanged := second
	thresholdChanged.Local.SceneThreshold = 0.4
	if second.Ref().SHA256 == thresholdChanged.Ref().SHA256 {
		t.Fatal("本机场景阈值未纳入 canonical SHA-256")
	}

	params, err := MarshalTaskSnapshot(DefaultLocal(), store.TaskModeHighlight, 2)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := manager.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := WithCenterSnapshotHighlightExecution(string(params), frozen)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := HighlightExecutionFromTask(updated)
	if err != nil || snapshot == nil {
		t.Fatalf("中心快照不可读: %+v err=%v", snapshot, err)
	}
	if snapshot.ModelExecution != string(domain.ModelExecutionCenter) || snapshot.ScoreRoute != string(domain.ScoreRouteCenter) || snapshot.ConfigRef.SecretRevision != second.SecretRevision {
		t.Fatalf("中心执行身份未固化: %+v", snapshot)
	}
	if snapshot.Local != frozen.Local {
		t.Fatalf("高光管理器的本机媒体配置被普通任务配置覆盖: got=%+v want=%+v", snapshot.Local, frozen.Local)
	}
	if strings.Contains(updated, "sk-fixed-old") || strings.Contains(updated, "api_key") {
		t.Fatalf("快照泄漏秘密: %s", updated)
	}

	global := second
	global.Analysis.CandidateTargetSec = 14
	third, set, err := manager.Save(ctx, global, "sk-new-global")
	if err != nil || !set || third.Version != 3 || third.SecretRevision == second.SecretRevision {
		t.Fatalf("全局轮换保存失败: %+v set=%t err=%v", third, set, err)
	}
	// 续跑身份固定在快照里:全局轮换既不改快照的公开参数,也不改其秘密修订。
	if snapshot.Analysis != second.Analysis || snapshot.ConfigRef.SecretRevision != second.SecretRevision {
		t.Fatalf("续跑参数/revision 被全局轮换污染: %+v", snapshot)
	}
	if snapshot.ModelConfig().SecretRevision != second.SecretRevision {
		t.Fatalf("ModelConfig 未携带固定修订: %+v", snapshot.ModelConfig())
	}
	// 明文解析归中心:配置管理器只写修订与查状态,绝不读取明文。
	if secrets.gets != 0 || len(secrets.getRevs) != 0 {
		t.Fatalf("配置管理器读取了秘密明文: gets=%d revs=%v", secrets.gets, secrets.getRevs)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".highlight-config-") {
			t.Fatalf("公开配置原子写入残留临时文件: %s", entry.Name())
		}
	}
}

func TestLegacyCloudArchiveLoadsWithoutDeviceSecretAndSaveRejects(t *testing.T) {
	ctx := context.Background()
	secrets := newCountingHighlightSecretStore()
	root := t.TempDir()
	manager := NewHighlightConfigManager(root, secrets)
	cloud := legacyUserCloudHighlightConfig()
	// 云端档只以历史档案形式存在:落盘构造,保存入口已收敛中心身份。
	cloud.Version = 1
	writeHighlightArchive(t, root, cloud)
	saved, err := manager.LoadPublic()
	if err != nil || saved.Version != 1 || saved.SecretRevision != "" {
		t.Fatalf("云端历史档读取失败: %+v err=%v", saved, err)
	}
	if secrets.puts != 0 || secrets.gets != 0 || secrets.status != 0 {
		t.Fatalf("云端历史档读取触碰本机秘密: puts=%d gets=%d status=%d", secrets.puts, secrets.gets, secrets.status)
	}
	if err := saved.Validate(); err == nil {
		t.Fatal("历史云端身份仍可表达")
	}
	// 历史档原样回存必须被拒:链不是音频文本,身份不是中心。
	if _, _, err := manager.Save(ctx, saved, "sk-must-not-write"); err == nil {
		t.Fatal("历史云端档被静默保存")
	}
	if secrets.puts != 0 {
		t.Fatalf("拒绝前写入了秘密: puts=%d", secrets.puts)
	}
	// 显式保存音频文本档才收敛到中心身份。
	converged, set, err := manager.Save(ctx, validUserHighlightConfig(), "sk-center-after-revision")
	if err != nil || !set || converged.ModelExecution != string(domain.ModelExecutionCenter) || converged.ScoreRoute != string(domain.ScoreRouteCenter) {
		t.Fatalf("显式保存未收敛中心身份: %+v set=%t err=%v", converged, set, err)
	}
}

func TestHighlightExecutionRejectsAmbiguousAndNonCenterRoutes(t *testing.T) {
	params, _ := MarshalTaskSnapshot(DefaultLocal(), store.TaskModeHighlight, 1)
	center := validUserHighlightConfig()
	center.Version = 1
	updated, err := WithCenterSnapshotHighlightExecution(string(params), center)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := HighlightExecutionFromTask(updated)
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*HighlightExecutionSnapshot){
		func(s *HighlightExecutionSnapshot) { s.AnalysisChain = "" },
		func(s *HighlightExecutionSnapshot) { s.ModelExecution = "" },
		func(s *HighlightExecutionSnapshot) { s.ScoreRoute = "" },
		func(s *HighlightExecutionSnapshot) { s.AudioFeatureSchema = "" },
	} {
		ambiguous := *snapshot
		mutate(&ambiguous)
		raw, _ := json.Marshal(ambiguous)
		if _, err := DecodeHighlightExecution(raw); !errors.Is(err, ErrHighlightAmbiguousExecution) {
			t.Fatalf("含混快照未返回稳定错误: %v", err)
		}
	}
	for _, identity := range []struct{ execution, route string }{
		{"local", "loopback"},
		{"cloud", "direct"},
		{"cloud", "highlight_api"},
	} {
		nonCenter := *snapshot
		nonCenter.ModelExecution, nonCenter.ScoreRoute = identity.execution, identity.route
		raw, _ := json.Marshal(nonCenter)
		if _, err := DecodeHighlightExecution(raw); !errors.Is(err, ErrHighlightAmbiguousExecution) {
			t.Fatalf("非中心身份未返回稳定错误: %+v err=%v", identity, err)
		}
	}
}

func TestHighlightExportOverrideValidationAndRefExclusion(t *testing.T) {
	base := validUserHighlightConfig()
	if base.Export != nil {
		t.Fatal("默认配置不应携带本地导出覆盖")
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("默认配置校验失败: %v", err)
	}
	baseHash := base.Ref().SHA256
	baseBytes, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(baseBytes), `"export"`) {
		t.Fatalf("nil 覆盖不应进入线协议: %s", baseBytes)
	}

	override := base
	override.Export = &HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 15, Default: 15}}
	if err := override.Validate(); err != nil {
		t.Fatalf("合法本地覆盖被拒绝: %v", err)
	}
	if override.Ref().SHA256 != baseHash {
		t.Fatal("本地导出覆盖改写了旧公开执行身份哈希")
	}
	encoded, err := json.Marshal(override)
	if err != nil {
		t.Fatal(err)
	}
	var decoded HighlightConfig
	if err := json.Unmarshal(encoded, &decoded); err != nil || decoded.Export == nil || decoded.Export.ExportDurationSeconds != override.Export.ExportDurationSeconds {
		t.Fatalf("导出覆盖 JSON 往返丢失: %+v err=%v", decoded.Export, err)
	}

	for _, bad := range []domain.ExportDurationSeconds{
		{Min: 2, Max: 15, Default: 15},
		{Min: 3, Max: 15, Default: 2},
		{Min: 3, Max: 15, Default: 16},
		{Min: 3, Max: 61, Default: 15},
		{Min: 20, Max: 15, Default: 15},
	} {
		invalid := base
		invalid.Export = &HighlightExportCfg{ExportDurationSeconds: bad}
		if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "export.export_duration_seconds") {
			t.Fatalf("越界覆盖未被拒绝: %+v err=%v", bad, err)
		}
	}
}

func TestHighlightScoringSelectionDisabledRefStability(t *testing.T) {
	base := validUserHighlightConfig()
	if base.Analysis.ScoringSelectionDisabled {
		t.Fatal("默认配置应开启评分选择(反向开关零值)")
	}
	baseHash := base.Ref().SHA256
	baseBytes, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(baseBytes), "scoring_selection_disabled") {
		t.Fatalf("零值反向开关不应进入线协议: %s", baseBytes)
	}

	explicit := base
	explicit.Analysis.ScoringSelectionDisabled = false
	explicitBytes, err := json.Marshal(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if string(explicitBytes) != string(baseBytes) {
		t.Fatal("显式 false 改写了 canonical 线协议字节")
	}
	if explicit.Ref().SHA256 != baseHash {
		t.Fatal("评分选择零值改写了旧公开执行身份哈希")
	}

	disabled := base
	disabled.Analysis.ScoringSelectionDisabled = true
	if disabled.Ref().SHA256 == baseHash {
		t.Fatal("关闭评分选择未改变公开执行身份哈希")
	}
	disabledBytes, err := json.Marshal(disabled)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(disabledBytes), `"scoring_selection_disabled":true`) {
		t.Fatalf("true 开关未进入线协议: %s", disabledBytes)
	}
	var decoded HighlightConfig
	if err := json.Unmarshal(disabledBytes, &decoded); err != nil || !decoded.Analysis.ScoringSelectionDisabled {
		t.Fatalf("评分选择开关 JSON 往返丢失: %+v err=%v", decoded.Analysis, err)
	}
}
