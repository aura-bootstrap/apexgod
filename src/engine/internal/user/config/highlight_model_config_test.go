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

func validUserLocalHighlightConfig() HighlightConfig {
	config := DefaultHighlightConfig()
	config.Scoring.Model = "qwen2.5:7b"
	return config
}

func validUserCloudHighlightConfig() HighlightConfig {
	config := validUserLocalHighlightConfig()
	config.ModelExecution = string(domain.ModelExecutionCloud)
	config.ScoreRoute = string(domain.ScoreRouteHighlightAPI)
	config.Scoring.Provider = HighlightProviderDeepSeek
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
	if err != nil || set || initial.Version != 0 || initial.ModelExecution != string(domain.ModelExecutionLocal) || initial.ScoreRoute != string(domain.ScoreRouteLoopback) || initial.Scoring.BaseURL != HighlightLocalBaseURL || initial.Scoring.Model != "" {
		t.Fatalf("全新默认配置错误: %+v set=%t err=%v", initial, set, err)
	}
	if _, err := manager.Snapshot(ctx); err == nil {
		t.Fatal("未保存且模型名为空的默认配置不得启动任务")
	}

	legacy := legacyHighlightConfigDefaults()
	legacy.Version = 7
	legacy.Scoring.Model = "legacy-cloud-model"
	data, _ := json.Marshal(legacy)
	if err := os.WriteFile(manager.Path(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, set, err := manager.Load(ctx)
	if err != nil || set || loaded.Version != 7 || loaded.ModelExecution != string(domain.ModelExecutionCloud) || loaded.Scoring.Model != "legacy-cloud-model" || loaded.Scoring.Provider != HighlightProviderVolcano {
		t.Fatalf("已有 cloud 被迁移或丢失: %+v set=%t err=%v", loaded, set, err)
	}
	if _, err := manager.Snapshot(ctx); err == nil || !strings.Contains(err.Error(), "旧视觉配置") {
		t.Fatalf("legacy 当前配置不得用于新任务: %v", err)
	}
	if secrets.puts != 0 || secrets.gets != 0 || secrets.status != 0 {
		t.Fatalf("读取云端配置触碰了本机秘密: %+v", secrets)
	}
}

func TestHighlightConfigLocalKeyLifecycleCanonicalVersionAndFixedSnapshot(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	secrets := newCountingHighlightSecretStore()
	manager := NewHighlightConfigManager(root, secrets)
	first, set, err := manager.Save(ctx, validUserLocalHighlightConfig(), "")
	if err != nil || set || first.Version != 1 || first.SecretRevision != "" {
		t.Fatalf("无 Key 本地保存失败: %+v set=%t err=%v", first, set, err)
	}
	if snapshot, err := manager.Snapshot(ctx); err != nil || snapshot.SecretRevision != "" {
		t.Fatalf("无 Key 本地配置不可启动: %+v err=%v", snapshot, err)
	}
	if plaintext, err := manager.ResolveSecret(ctx, first); err != nil || plaintext != nil || secrets.gets != 0 {
		t.Fatalf("空 Key 被错误解析或回退: %q err=%v", plaintext, err)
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
	pathChanged := second
	pathChanged.Local.WhisperModelPath = `W:\private\models\whisper.bin`
	if second.Ref().SHA256 != pathChanged.Ref().SHA256 {
		t.Fatal("本机媒体路径进入 canonical SHA-256")
	}
	modelChanged := second
	modelChanged.Scoring.Model = "qwen2.5:14b"
	if second.Ref().SHA256 == modelChanged.Ref().SHA256 {
		t.Fatal("模型变化未改变 canonical SHA-256")
	}
	thresholdChanged := second
	thresholdChanged.Local.SceneThreshold = 0.4
	if second.Ref().SHA256 == thresholdChanged.Ref().SHA256 {
		t.Fatal("公开执行参数未纳入 canonical SHA-256")
	}

	params, err := MarshalTaskSnapshot(DefaultLocal(), store.TaskModeHighlight, 2)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := manager.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	frozen.Local.WhisperCLIPath = `W:\private\whisper-cli.exe`
	frozen.Local.WhisperModelPath = `W:\private\ggml-small.bin`
	frozen.Local.VADModelPath = `W:\private\ggml-silero.bin`
	updated, err := WithLocalHighlightExecution(string(params), frozen)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := HighlightExecutionFromTask(updated)
	if err != nil || snapshot == nil {
		t.Fatalf("本地快照不可读: %+v err=%v", snapshot, err)
	}
	if snapshot.LocalConfigVersion != 2 || snapshot.LocalConfigSHA256 != snapshot.ConfigRef.SHA256 || snapshot.ModelExecution != string(domain.ModelExecutionLocal) || snapshot.ScoreRoute != string(domain.ScoreRouteLoopback) || snapshot.ConfigRef.SecretRevision != second.SecretRevision {
		t.Fatalf("本地执行身份未固化: %+v", snapshot)
	}
	if snapshot.Local != frozen.Local {
		t.Fatalf("高光管理器的本机 Whisper 配置被普通任务配置覆盖: got=%+v want=%+v", snapshot.Local, frozen.Local)
	}
	if strings.Contains(updated, "sk-fixed-old") || strings.Contains(updated, "api_key") {
		t.Fatalf("快照泄漏秘密: %s", updated)
	}

	global := second
	global.Scoring.BaseURL = "http://localhost:9999/v1"
	global.Scoring.Model = "changed-global-model"
	third, set, err := manager.Save(ctx, global, "sk-new-global")
	if err != nil || !set || third.Version != 3 || third.SecretRevision == second.SecretRevision {
		t.Fatalf("全局轮换保存失败: %+v set=%t err=%v", third, set, err)
	}
	plaintext, err := manager.ResolveSecret(ctx, snapshot.ModelConfig())
	if err != nil || string(plaintext) != "sk-fixed-old" {
		t.Fatalf("续跑秘密被全局轮换污染: %q err=%v", plaintext, err)
	}
	clear(plaintext)
	if snapshot.Scoring.BaseURL != second.Scoring.BaseURL || snapshot.Scoring.Model != second.Scoring.Model || len(secrets.getRevs) != 1 || secrets.getRevs[0] != second.SecretRevision {
		t.Fatalf("续跑端点/模型/revision 未固定: %+v reads=%v", snapshot.Scoring, secrets.getRevs)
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

func TestHighlightConfigCloudSaveUsesNoDeviceSecretAndSnapshotFreezesServerRef(t *testing.T) {
	ctx := context.Background()
	secrets := newCountingHighlightSecretStore()
	manager := NewHighlightConfigManager(t.TempDir(), secrets)
	cloud := validUserCloudHighlightConfig()
	// 云端档只以历史档案形式存在:落盘构造,保存入口已收敛本地身份。
	cloud.Version = 1
	raw, err := json.Marshal(cloud)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	saved, err := manager.LoadPublic()
	if err != nil || saved.Version != 1 || saved.SecretRevision != "" {
		t.Fatalf("云端历史档读取失败: %+v err=%v", saved, err)
	}
	if secrets.puts != 0 || secrets.gets != 0 || secrets.status != 0 {
		t.Fatalf("云端历史档读取触碰本机秘密: puts=%d gets=%d status=%d", secrets.puts, secrets.gets, secrets.status)
	}
	// 保存入口把历史云端档收敛为内置本地身份,此后本机 Provider Key 合法;
	// 云端档只以历史档案形式存在,不再经保存入口产生。
	converged, set, err := manager.Save(ctx, cloud, "sk-local-after-revision")
	if err != nil || !set || converged.ModelExecution != string(domain.ModelExecutionLocal) || converged.ScoreRoute != string(domain.ScoreRouteLoopback) {
		t.Fatalf("历史云端档保存未收敛本地身份: %+v set=%t err=%v", converged, set, err)
	}

	params, _ := MarshalTaskSnapshot(DefaultLocal(), store.TaskModeHighlight, 1)
	saved.Local.WhisperCLIPath = `W:\private\whisper-cli.exe`
	saved.Local.WhisperModelPath = `W:\private\ggml-small.bin`
	ref := HighlightConfigRef{Track: "traditional", Version: 9, SHA256: strings.Repeat("ab", 32), SecretRevision: "server-revision-9"}
	updated, err := WithCloudHighlightExecution(string(params), saved, saved.Local, ref)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := HighlightExecutionFromTask(updated)
	if err != nil || snapshot == nil || snapshot.ConfigRef != ref || snapshot.ModelExecution != string(domain.ModelExecutionCloud) || snapshot.ScoreRoute != string(domain.ScoreRouteHighlightAPI) || snapshot.LocalConfigVersion != 0 || snapshot.ModelConfig().SecretRevision != "" {
		t.Fatalf("云端服务器引用/本机秘密边界错误: %+v err=%v", snapshot, err)
	}
	if snapshot.Local != saved.Local {
		t.Fatalf("云端任务未固化本机 Whisper 配置: got=%+v want=%+v", snapshot.Local, saved.Local)
	}
	legacy := saved
	legacy.AnalysisChain = ""
	legacy.AudioFeatureSchema = ""
	legacy.PromptVersion = ""
	if _, err := WithCloudHighlightExecution(string(params), legacy, saved.Local, ref); err == nil {
		t.Fatal("legacy 当前配置不得固化为新云端任务")
	}
}

func TestHighlightExecutionRejectsAmbiguousAndDirectRoutes(t *testing.T) {
	params, _ := MarshalTaskSnapshot(DefaultLocal(), store.TaskModeHighlight, 1)
	local := validUserLocalHighlightConfig()
	local.Version = 1
	updated, err := WithLocalHighlightExecution(string(params), local)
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
		func(s *HighlightExecutionSnapshot) { s.LocalConfigSHA256 = "" },
	} {
		ambiguous := *snapshot
		mutate(&ambiguous)
		raw, _ := json.Marshal(ambiguous)
		if _, err := DecodeHighlightExecution(raw); !errors.Is(err, ErrHighlightAmbiguousExecution) {
			t.Fatalf("含混快照未返回稳定错误: %v", err)
		}
	}
	direct := *snapshot
	direct.ModelExecution = string(domain.ModelExecutionCloud)
	direct.ScoreRoute = string(domain.ScoreRouteDirect)
	direct.LocalConfigVersion = 0
	direct.LocalConfigSHA256 = ""
	direct.ConfigRef.SecretRevision = "server-secret"
	raw, _ := json.Marshal(direct)
	if _, err := DecodeHighlightExecution(raw); err == nil {
		t.Fatal("用户版 direct 路由必须拒绝")
	}
}

func TestHighlightLocalVisionSecretLifecycleAndFixedSnapshot(t *testing.T) {
	ctx := context.Background()
	secrets := newCountingHighlightSecretStore()
	manager := NewHighlightConfigManager(t.TempDir(), secrets)
	initial := validUserLocalHighlightConfig()
	initial.LocalVision.Enabled = true
	initial.LocalVision.Model = "qwen2.5vl:7b"
	saved, textSet, visionSet, err := manager.SaveWithKeys(ctx, initial, "sk-text-old", "sk-vision-old")
	if err != nil || !textSet || !visionSet || saved.SecretRevision == "" || saved.LocalVision.SecretRevision == "" || saved.SecretRevision == saved.LocalVision.SecretRevision {
		t.Fatalf("双秘密保存失败: %+v text=%t vision=%t err=%v", saved, textSet, visionSet, err)
	}
	loaded, textSet, visionSet, err := manager.LoadStatus(ctx)
	if err != nil || !textSet || !visionSet || loaded.LocalVision != saved.LocalVision {
		t.Fatalf("双秘密重开状态错误: %+v text=%t vision=%t err=%v", loaded, textSet, visionSet, err)
	}
	withoutRevision := saved.LocalVision
	withoutRevision.SecretRevision = ""
	if saved.LocalVision.PublicSHA256() != withoutRevision.PublicSHA256() {
		t.Fatal("视觉秘密 revision 进入公开哈希")
	}
	params, _ := MarshalTaskSnapshot(DefaultLocal(), store.TaskModeHighlight, 1)
	frozenJSON, err := WithLocalHighlightExecution(string(params), saved)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := HighlightExecutionFromTask(frozenJSON)
	if err != nil || frozen.LocalVision != saved.LocalVision {
		t.Fatalf("视觉快照未固定: %+v err=%v", frozen, err)
	}
	if strings.Contains(frozenJSON, "sk-text-old") || strings.Contains(frozenJSON, "sk-vision-old") || strings.Contains(frozenJSON, "api_key") {
		t.Fatalf("视觉任务快照泄漏秘密: %s", frozenJSON)
	}

	rotated := saved
	rotated.Scoring.Model = "qwen2.5:14b"
	rotated.LocalVision.Model = "qwen2.5vl:32b"
	if _, _, _, err := manager.SaveWithKeys(ctx, rotated, "sk-text-new", "sk-vision-new"); err != nil {
		t.Fatal(err)
	}
	text, err := manager.ResolveSecret(ctx, frozen.ModelConfig())
	if err != nil || string(text) != "sk-text-old" {
		t.Fatalf("固定文本秘密被轮换: %q err=%v", text, err)
	}
	clear(text)
	vision, err := manager.ResolveLocalVisionSecret(ctx, frozen.ModelConfig())
	if err != nil || string(vision) != "sk-vision-old" {
		t.Fatalf("固定视觉秘密被轮换: %q err=%v", vision, err)
	}
	clear(vision)
	if len(secrets.getRevs) != 2 || secrets.getRevs[0] != saved.SecretRevision || secrets.getRevs[1] != saved.LocalVision.SecretRevision {
		t.Fatalf("续跑读取了非固定 revision: %v", secrets.getRevs)
	}

	beforePuts := secrets.puts
	invalid := rotated
	invalid.LocalVision.BaseURL = "https://vision.example.com/v1"
	if _, _, _, err := manager.SaveWithKeys(ctx, invalid, "sk-must-not-write", "sk-must-not-write"); err == nil || !strings.Contains(err.Error(), "local_vision.base_url") {
		t.Fatalf("非回环视觉端点未被拒绝: %v", err)
	}
	cloud := validUserCloudHighlightConfig()
	if _, _, _, err := manager.SaveWithKeys(ctx, cloud, "", "sk-cloud-vision"); err == nil {
		t.Fatal("云端视觉 Key 未被拒绝")
	}
	if secrets.puts != beforePuts {
		t.Fatalf("非法配置在拒绝前写入秘密: before=%d after=%d", beforePuts, secrets.puts)
	}
}

func TestHighlightWhisperPathsMustBeComplete(t *testing.T) {
	config := validUserLocalHighlightConfig()
	config.Local.WhisperCLIPath = `W:\tools\whisper-cli.exe`
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "须同时填写") {
		t.Fatalf("单独 CLI 路径未被拒绝: %v", err)
	}
	config.Local.WhisperModelPath = `W:\models\ggml-small.bin`
	if err := config.Validate(); err != nil {
		t.Fatalf("完整 Whisper 路径不应被拒绝: %v", err)
	}
	config.Local.WhisperCLIPath = ""
	config.Local.WhisperModelPath = ""
	config.Local.VADModelPath = `W:\models\ggml-silero.bin`
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "配置 VAD 前") {
		t.Fatalf("无 Whisper 的 VAD 路径未被拒绝: %v", err)
	}
}

func TestHighlightExportOverrideValidationAndRefExclusion(t *testing.T) {
	base := validUserLocalHighlightConfig()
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
	base := validUserLocalHighlightConfig()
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
