package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
	"fengshen-slicer/generation_server/highlight/scoring/scoringtest"
	"fengshen-slicer/generation_server/highlight/secret"
	"fengshen-slicer/generation_server/highlightapi"
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/store"
)

type engineHighlightSecretStore struct {
	*secret.MemorySecretStore
	getRevisions []string
}

func newEngineHighlightSecretStore() *engineHighlightSecretStore {
	return &engineHighlightSecretStore{MemorySecretStore: secret.NewMemorySecretStore()}
}

func (s *engineHighlightSecretStore) Get(ctx context.Context, revision string) ([]byte, error) {
	s.getRevisions = append(s.getRevisions, revision)
	return s.MemorySecretStore.Get(ctx, revision)
}

func engineLocalHighlightConfig() config.HighlightConfig {
	public := config.DefaultHighlightConfig()
	// 本测试驱动完整批处理管线模拟：plan.Run 对流式链返回
	// ErrAmbiguousStreamingExecution，流式执行入口由任务 10/11 接线。
	// 因此固定为 audio_text_v1 + legacy 分析默认值（流式字段全部为零）。
	public.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	public.Analysis = config.DefaultHighlightCore().Analysis
	public.Scoring.Model = "qwen2.5:7b"
	return public
}

func engineCloudHighlightConfig() config.HighlightConfig {
	public := engineLocalHighlightConfig()
	public.ModelExecution = string(domain.ModelExecutionCloud)
	public.ScoreRoute = string(domain.ScoreRouteHighlightAPI)
	public.Scoring.Provider = config.HighlightProviderDeepSeek
	public.Scoring.BaseURL = "https://api.deepseek.com/v1"
	public.Scoring.Model = "deepseek-chat"
	return public
}

func TestHighlightConfigAPIDefaultLocalAndKeyMasking(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	secrets := newEngineHighlightSecretStore()
	s.highlightSecrets = secrets
	s.highlightConfig = config.NewHighlightConfigManager(s.exeDir, secrets)

	get := httptest.NewRecorder()
	s.routes().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET default: %d %s", get.Code, get.Body.String())
	}
	var initial highlightConfigEnvelope
	if err := json.Unmarshal(get.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.Config.Version != 0 || initial.Config.ModelExecution != string(domain.ModelExecutionLocal) || initial.Config.Scoring.BaseURL != config.HighlightLocalBaseURL || initial.Config.Scoring.Model != "" || initial.APIKeySet || initial.APIKey != "" {
		t.Fatalf("默认本地响应错误: %+v", initial)
	}
	initial.Config.Scoring.Model = "qwen2.5:7b"
	initial.Config.LocalVision.Enabled = true
	initial.Config.LocalVision.Model = "qwen2.5vl:7b"
	body, _ := json.Marshal(highlightConfigEnvelope{Config: initial.Config, APIKey: "sk-api-mask-test", LocalVisionAPIKey: "sk-vision-mask-test"})
	put := httptest.NewRecorder()
	s.routes().ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(string(body))))
	if put.Code != http.StatusOK || strings.Contains(put.Body.String(), "sk-api-mask-test") || strings.Contains(put.Body.String(), "sk-vision-mask-test") {
		t.Fatalf("PUT local: %d %s", put.Code, put.Body.String())
	}
	var saved highlightConfigEnvelope
	if err := json.Unmarshal(put.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Config.Version != 1 || saved.Config.SecretRevision == "" || saved.Config.LocalVision.SecretRevision == "" || !saved.APIKeySet || !saved.LocalVisionAPIKeySet || saved.APIKey != "" || saved.LocalVisionAPIKey != "" || saved.ConfigRef == nil || saved.ConfigRef.SHA256 != saved.Config.Ref().SHA256 {
		t.Fatalf("本地双 Key 状态或公开引用错误: %+v", saved)
	}
	disk, err := os.ReadFile(s.highlightConfig.Path())
	if err != nil || strings.Contains(string(disk), "sk-api-mask-test") || strings.Contains(string(disk), "sk-vision-mask-test") || strings.Contains(string(disk), "api_key") {
		t.Fatalf("独立公开配置泄漏秘密: %s err=%v", disk, err)
	}
	ordinary, err := config.MarshalLocal(config.DefaultLocal())
	if err != nil || strings.Contains(string(ordinary), "model_execution") || strings.Contains(string(ordinary), "secret_revision") || strings.Contains(string(ordinary), `"analysis"`) || strings.Contains(string(ordinary), `"scoring"`) {
		t.Fatalf("普通任务旧 JSON 投影被高光模型字段污染: %s err=%v", ordinary, err)
	}
}

func TestHighlightCloudProjectionLoadsOnlyOnExplicitSelection(t *testing.T) {
	s := newHighlightTaskTestServer(t)
	s.highlightSecrets = newEngineHighlightSecretStore()
	s.highlightConfig = config.NewHighlightConfigManager(s.exeDir, s.highlightSecrets)
	calls := 0
	ref := config.HighlightConfigRef{Track: "traditional", Version: 7, SHA256: strings.Repeat("cd", 32), SecretRevision: "server-revision"}
	s.highlightCloudProjection = func(context.Context) (config.HighlightConfig, config.HighlightConfigRef, error) {
		calls++
		return engineCloudHighlightConfig(), ref, nil
	}

	get := httptest.NewRecorder()
	s.routes().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	if get.Code != http.StatusOK || calls != 0 {
		t.Fatalf("本地读取不得隐式解析云端配置: code=%d calls=%d body=%s", get.Code, calls, get.Body.String())
	}
	resolved := httptest.NewRecorder()
	s.routes().ServeHTTP(resolved, httptest.NewRequest(http.MethodPost, "/api/highlight-config/cloud", strings.NewReader("{}")))
	if resolved.Code != http.StatusOK || calls != 1 {
		t.Fatalf("显式云端公开投影读取失败: %d calls=%d %s", resolved.Code, calls, resolved.Body.String())
	}
	var projection highlightConfigEnvelope
	if err := json.Unmarshal(resolved.Body.Bytes(), &projection); err != nil {
		t.Fatal(err)
	}
	if projection.Config.ModelExecution != string(domain.ModelExecutionCloud) || projection.Config.Scoring.BaseURL != "https://api.deepseek.com/v1" || projection.Config.Scoring.Model != "deepseek-chat" || projection.ConfigRef == nil || *projection.ConfigRef != ref || projection.APIKey != "" || projection.LocalVisionAPIKey != "" {
		t.Fatalf("云端公开投影错误: %+v", projection)
	}
	body, _ := json.Marshal(highlightConfigEnvelope{Config: projection.Config})
	put := httptest.NewRecorder()
	s.routes().ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/highlight-config", strings.NewReader(string(body))))
	if put.Code != http.StatusOK {
		t.Fatalf("保存显式云端选择失败: %d %s", put.Code, put.Body.String())
	}
	reloaded := httptest.NewRecorder()
	s.routes().ServeHTTP(reloaded, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	var saved highlightConfigEnvelope
	if err := json.Unmarshal(reloaded.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if reloaded.Code != http.StatusOK || saved.Config.Version != 1 || saved.Config.ModelExecution != string(domain.ModelExecutionCloud) || saved.Config.Scoring.Model != "deepseek-chat" || calls != 1 {
		t.Fatalf("显式云端选择未保留: code=%d calls=%d saved=%+v", reloaded.Code, calls, saved)
	}
}

func TestUserHighlightScorerFactoryRoutesAndFixedSecrets(t *testing.T) {
	ctx := context.Background()
	secrets := newEngineHighlightSecretStore()
	manager := config.NewHighlightConfigManager(t.TempDir(), secrets)
	s := &server{highlightSecrets: secrets, highlightConfig: manager}
	local, _, err := manager.Save(ctx, engineLocalHighlightConfig(), "sk-fixed-route")
	if err != nil {
		t.Fatal(err)
	}
	params, _ := config.MarshalTaskSnapshot(config.DefaultLocal(), store.TaskModeHighlight, 1)
	localJSON, err := config.WithLocalHighlightExecution(string(params), local)
	if err != nil {
		t.Fatal(err)
	}
	localSnapshot, err := config.HighlightExecutionFromTask(localJSON)
	if err != nil {
		t.Fatal(err)
	}
	envelopeCalls := 0
	envelope := func(context.Context, string) (json.RawMessage, error) {
		envelopeCalls++
		return nil, errors.New("unexpected envelope")
	}
	localScorer, err := s.newHighlightScorer(ctx, "task-local", *localSnapshot, nil, envelope)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := localScorer.(*scoring.Service); !ok || len(secrets.getRevisions) != 1 || secrets.getRevisions[0] != local.SecretRevision || envelopeCalls != 0 {
		t.Fatalf("loopback 工厂错误: %T reads=%v envelopes=%d", localScorer, secrets.getRevisions, envelopeCalls)
	}

	cloudRef := config.HighlightConfigRef{Track: "traditional", Version: 3, SHA256: strings.Repeat("cd", 32), SecretRevision: "server-revision"}
	cloudJSON, err := config.WithCloudHighlightExecution(string(params), engineCloudHighlightConfig(), local.Local, cloudRef)
	if err != nil {
		t.Fatal(err)
	}
	cloudSnapshot, err := config.HighlightExecutionFromTask(cloudJSON)
	if err != nil {
		t.Fatal(err)
	}
	client, err := highlightapi.NewClient("https://highlight.invalid")
	if err != nil {
		t.Fatal(err)
	}
	cloudScorer, err := s.newHighlightScorer(ctx, "task-cloud", *cloudSnapshot, client, envelope)
	if err != nil {
		t.Fatal(err)
	}
	remote, ok := cloudScorer.(*highlightapi.RemoteScorer)
	if !ok || remote.TaskID != "task-cloud" || remote.ConfigRef != highlightapi.ConfigRef(cloudRef) || len(secrets.getRevisions) != 1 || envelopeCalls != 0 {
		t.Fatalf("highlight_api 工厂错误: %#v reads=%v envelopes=%d", cloudScorer, secrets.getRevisions, envelopeCalls)
	}

	direct := *localSnapshot
	direct.ModelExecution = string(domain.ModelExecutionCloud)
	direct.ScoreRoute = string(domain.ScoreRouteDirect)
	if scorer, err := s.newHighlightScorer(ctx, "task-direct", direct, nil, envelope); err == nil || scorer != nil {
		t.Fatalf("direct 路由未被工厂拒绝: %T %v", scorer, err)
	}
	if len(secrets.getRevisions) != 1 || envelopeCalls != 0 {
		t.Fatal("非法 direct 路由触碰秘密或授权")
	}
}

func TestHighlightLocalTaskSkipsHighlightAPIAndResumeUsesFixedRevision(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetSingle}, workers: 1})
	secrets := newEngineHighlightSecretStore()
	fixture.server.highlightSecrets = secrets
	fixture.server.highlightConfig = config.NewHighlightConfigManager(fixture.server.exeDir, secrets)
	local := engineLocalHighlightConfig()
	local.Scoring.BaseURL = fixture.mock.URL() + "/api/v3"
	local.Scoring.Model = "highlight-sim-model-v1"
	local.Scoring.TimeoutSec = 5
	saved, _, err := fixture.server.highlightConfig.Save(context.Background(), local, scoringtest.TestAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	// 即使 Highlight API 环境完全不可用，本地任务也不得构造其客户端。
	t.Setenv(highlightURLEnv, "://invalid-highlight-endpoint")
	task := fixture.createTask(t, 1)
	if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
		t.Fatal(err)
	}
	stored := fixture.storedTask(t, task.ID)
	snapshot, err := config.HighlightExecutionFromTask(stored.ParamsJSON)
	if err != nil || snapshot == nil || snapshot.ModelExecution != string(domain.ModelExecutionLocal) || snapshot.ScoreRoute != string(domain.ScoreRouteLoopback) || snapshot.ConfigRef.SecretRevision != saved.SecretRevision {
		t.Fatalf("本地首次运行未固化: %+v err=%v", snapshot, err)
	}
	if len(fixture.capture.bodies(true)) != 0 || fixture.auth.count(highlightapi.PurposeResolve) != 0 || fixture.auth.count(highlightapi.PurposeScore) != 0 {
		t.Fatal("本地任务调用了 Highlight API resolve、score 或 usage")
	}
	modelCalls := len(fixture.mock.Records())
	if modelCalls == 0 {
		t.Fatal("本地回环模型没有被调用")
	}
	if fixture.audio.callCount() != 1 || fixture.analyzer.callCount() != 1 || len(fixture.media.contactSheets) != 0 {
		t.Fatalf("本地任务音轨共享或零画面约束失败: prepare=%d analyze=%d sheets=%d", fixture.audio.callCount(), fixture.analyzer.callCount(), len(fixture.media.contactSheets))
	}
	if fixture.audio.requests[0].SourceVideoPath != fixture.episodePath || fixture.analyzer.prepared[0].WAVPath != audio.AnalysisWAVPath(fixture.audio.requests[0].TaskTempDir, 1) {
		t.Fatal("本地任务没有让分析和转写复用每集固定 WAV")
	}
	catalog, _ := readHighlightSimCatalog(t, stored)
	if catalog.Execution.ServerConfigRef != nil || catalog.Execution.LocalConfigVersion != saved.Version || catalog.Execution.LocalConfigSHA256 != snapshot.LocalConfigSHA256 || catalog.Execution.SecretRevision != saved.SecretRevision {
		t.Fatalf("本地目录身份错误: %+v", catalog.Execution)
	}

	global := saved
	global.Scoring.BaseURL = "http://localhost:9999/v1"
	global.Scoring.Model = "rotated-global-model"
	if _, _, err := fixture.server.highlightConfig.Save(context.Background(), global, "sk-rotated-global"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
		t.Fatal(err)
	}
	if len(fixture.mock.Records()) != modelCalls || len(fixture.capture.bodies(true)) != 0 {
		t.Fatal("本地目录续跑重新评分或调用 Highlight API")
	}
	for _, revision := range secrets.getRevisions {
		if revision != saved.SecretRevision {
			t.Fatalf("续跑读取了轮换后的 revision: %v", secrets.getRevisions)
		}
	}
}

func TestHighlightLocalVisionTaskUsesFixedLoopbackSecretsAndNoCloud(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetSingle}, workers: 1})
	visionMock, visionServer := scoringtest.NewServer(scoringtest.Options{Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}, APIKey: "highlightmock-fixed-vision-credential"})
	t.Cleanup(visionServer.Close)
	secrets := newEngineHighlightSecretStore()
	fixture.server.highlightSecrets = secrets
	fixture.server.highlightConfig = config.NewHighlightConfigManager(fixture.server.exeDir, secrets)
	local := engineLocalHighlightConfig()
	local.Scoring.BaseURL = fixture.mock.URL() + "/api/v3"
	local.Scoring.Model = "highlight-sim-model-v1"
	local.LocalVision.Enabled = true
	local.LocalVision.BaseURL = visionServer.URL + "/api/v3"
	local.LocalVision.Model = "highlight-sim-vision-model-v1"
	saved, textSet, visionSet, err := fixture.server.highlightConfig.SaveWithKeys(context.Background(), local, scoringtest.TestAPIKey, "highlightmock-fixed-vision-credential")
	if err != nil || !textSet || !visionSet {
		t.Fatalf("保存本地双模型配置失败: text=%t vision=%t err=%v", textSet, visionSet, err)
	}
	t.Setenv(highlightURLEnv, "://invalid-highlight-endpoint")
	task := fixture.createTask(t, 1)
	if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
		t.Fatal(err)
	}
	stored := fixture.storedTask(t, task.ID)
	snapshot, err := config.HighlightExecutionFromTask(stored.ParamsJSON)
	if err != nil || snapshot.LocalVision != saved.LocalVision {
		t.Fatalf("本地视觉快照未固定: %+v err=%v", snapshot, err)
	}
	if len(fixture.capture.bodies(true)) != 0 || fixture.auth.count(highlightapi.PurposeResolve) != 0 || fixture.auth.count(highlightapi.PurposeScore) != 0 {
		t.Fatal("启用本地视觉后调用了云端 Highlight API")
	}
	if len(fixture.mock.Records()) == 0 || len(visionMock.Records()) == 0 || len(fixture.media.contactSheets) == 0 {
		t.Fatalf("文本或本地视觉链路未执行: text=%d vision=%d sheets=%d", len(fixture.mock.Records()), len(visionMock.Records()), len(fixture.media.contactSheets))
	}
	for _, record := range visionMock.Records() {
		if record.MessageType != "vision" || record.ImageBytes == 0 || record.Model != local.LocalVision.Model {
			t.Fatalf("本地视觉请求不是独立多模态请求: %+v", record)
		}
	}
	catalogResult, _ := readHighlightSimCatalog(t, stored)
	identity := catalogResult.Execution.LocalVision
	if identity == nil || identity.ConfigVersion != saved.Version || identity.ConfigSHA256 != saved.LocalVision.PublicSHA256() || identity.SecretRevision != saved.LocalVision.SecretRevision || identity.Model != saved.LocalVision.Model {
		t.Fatalf("目录视觉执行身份错误: %+v", identity)
	}
	textCalls, visionCalls, sheetCalls := len(fixture.mock.Records()), len(visionMock.Records()), len(fixture.media.contactSheets)
	rotated := saved
	rotated.LocalVision.Model = "rotated-vision-model"
	if _, _, _, err := fixture.server.highlightConfig.SaveWithKeys(context.Background(), rotated, "sk-rotated-text", "sk-rotated-vision"); err != nil {
		t.Fatal(err)
	}
	if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
		t.Fatal(err)
	}
	if len(fixture.mock.Records()) != textCalls || len(visionMock.Records()) != visionCalls || len(fixture.media.contactSheets) != sheetCalls {
		t.Fatal("固定目录续跑重新执行文本或视觉审核")
	}
	if len(secrets.getRevisions) != 4 || secrets.getRevisions[2] != saved.SecretRevision || secrets.getRevisions[3] != saved.LocalVision.SecretRevision {
		t.Fatalf("续跑没有同时固定文本与视觉 revision: %v", secrets.getRevisions)
	}
}

func TestHighlightCloudTaskResolvesAndFreezesAudioTextBeforeScorer(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{})
	task := fixture.createTask(t, 1)
	stop := errors.New("stop after immutable cloud snapshot")
	factoryCalls := 0
	fixture.server.highlightScorerFactory = func(_ context.Context, taskID string, snapshot config.HighlightExecutionSnapshot, client *highlightapi.Client, _ highlightRequestEnvelopeFactory) (scoring.Scorer, error) {
		factoryCalls++
		if taskID != fmt.Sprint(task.ID) || client == nil || snapshot.AnalysisChain != string(domain.AnalysisChainAudioTextV1) || snapshot.AudioFeatureSchema != domain.AudioFeatureSchemaV1 || snapshot.PromptVersion != domain.AudioTextPromptV1 || snapshot.ModelExecution != string(domain.ModelExecutionCloud) || snapshot.ScoreRoute != string(domain.ScoreRouteHighlightAPI) || snapshot.ConfigRef.SecretRevision != "secret-rev-1" || snapshot.LocalConfigVersion != 0 {
			t.Fatalf("云端 resolve 身份未完整固化: %+v", snapshot)
		}
		return nil, stop
	}
	err := fixture.runTask(t, task, fixture.configForTask(t, task, "full"))
	if !errors.Is(err, stop) || factoryCalls != 1 {
		t.Fatalf("云端任务未在评分工厂前停止: calls=%d err=%v", factoryCalls, err)
	}
	stored := fixture.storedTask(t, task.ID)
	snapshot, err := config.HighlightExecutionFromTask(stored.ParamsJSON)
	if err != nil || snapshot == nil || snapshot.ConfigRef.Version != 1 || snapshot.ConfigRef.SHA256 != strings.Repeat("a", 64) {
		t.Fatalf("云端 ConfigRef 未落库: %+v err=%v", snapshot, err)
	}
	if fixture.auth.count(highlightapi.PurposeResolve) != 1 || fixture.auth.count(highlightapi.PurposeScore) != 0 || len(fixture.mock.Records()) != 0 {
		t.Fatal("云端固化阶段发生重复 resolve 或提前评分")
	}
}

func TestHighlightCloudLegacyResolveCannotStartNewTask(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{})
	fixture.auth.mu.Lock()
	legacy := fixture.auth.configs[1]
	legacy.AnalysisChain = ""
	legacy.AudioFeatureSchema = ""
	legacy.Provider = scoring.ProviderVolcano
	legacy.VisionEnabled = true
	fixture.auth.configs[1] = legacy
	fixture.auth.mu.Unlock()
	task := fixture.createTask(t, 1)
	factoryCalls := 0
	fixture.server.highlightScorerFactory = func(context.Context, string, config.HighlightExecutionSnapshot, *highlightapi.Client, highlightRequestEnvelopeFactory) (scoring.Scorer, error) {
		factoryCalls++
		return nil, errors.New("must not construct scorer")
	}
	err := fixture.runTask(t, task, fixture.configForTask(t, task, "full"))
	if err == nil || factoryCalls != 0 {
		t.Fatalf("legacy 当前服务器配置启动新任务: calls=%d err=%v", factoryCalls, err)
	}
	if fixture.auth.count(highlightapi.PurposeResolve) != 1 || fixture.auth.count(highlightapi.PurposeScore) != 0 || len(fixture.mock.Records()) != 0 {
		t.Fatal("legacy 当前配置拒绝前发生评分")
	}
}

func TestHighlightLegacySnapshotResumesWithoutResolve(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{vision: true})
	task := fixture.createTask(t, 1)
	stop := errors.New("stop after legacy route")
	fixture.server.highlightScorerFactory = func(_ context.Context, _ string, snapshot config.HighlightExecutionSnapshot, client *highlightapi.Client, _ highlightRequestEnvelopeFactory) (scoring.Scorer, error) {
		if client == nil || !config.IsLegacyHighlightExecution(snapshot) || snapshot.ConfigRef.SecretRevision != "secret-rev-1" {
			t.Fatalf("legacy 续跑身份错误: %+v", snapshot)
		}
		return nil, stop
	}
	err := fixture.runTask(t, task, fixture.configForTask(t, task, "full"))
	if !errors.Is(err, stop) {
		t.Fatalf("legacy 未进入固定远程续跑路由: %v", err)
	}
	if fixture.auth.count(highlightapi.PurposeResolve) != 0 || fixture.auth.count(highlightapi.PurposeScore) != 0 || len(fixture.mock.Records()) != 0 {
		t.Fatal("legacy 完整快照重新 resolve 或提前评分")
	}
}

func TestHighlightAmbiguousSnapshotStopsBeforeClientAndScorer(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{})
	task := fixture.createTask(t, 1)
	local := engineLocalHighlightConfig()
	local.Version = 1
	params, err := config.WithLocalHighlightExecution(task.ParamsJSON, local)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := config.HighlightExecutionFromTask(params)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.AnalysisChain = ""
	raw, _ := json.Marshal(snapshot)
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(params), &object); err != nil {
		t.Fatal(err)
	}
	object["highlight_execution"] = raw
	ambiguous, _ := json.Marshal(object)
	if err := fixture.server.taskDB.UpdateParamsJSON(task.ID, string(ambiguous)); err != nil {
		t.Fatal(err)
	}
	task.ParamsJSON = string(ambiguous)
	factoryCalls := 0
	fixture.server.highlightScorerFactory = func(context.Context, string, config.HighlightExecutionSnapshot, *highlightapi.Client, highlightRequestEnvelopeFactory) (scoring.Scorer, error) {
		factoryCalls++
		return nil, errors.New("must not construct scorer")
	}
	err = fixture.runTask(t, task, fixture.configForTask(t, task, "full"))
	if !errors.Is(err, config.ErrHighlightAmbiguousExecution) || !strings.Contains(err.Error(), "HIGHLIGHT_AMBIGUOUS_EXECUTION") {
		t.Fatalf("含混快照错误不稳定: %v", err)
	}
	if factoryCalls != 0 || len(fixture.capture.bodies(true)) != 0 || len(fixture.mock.Records()) != 0 {
		t.Fatalf("含混快照触发客户端、工厂或模型调用: factory=%d api=%d model=%d", factoryCalls, len(fixture.capture.bodies(true)), len(fixture.mock.Records()))
	}
}
