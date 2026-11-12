package core_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	redimo "github.com/aura-studio/redimo/v2"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
	"fengshen-slicer/billingserver/testsupport"
)

const (
	highlightVolcanoARN  = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:traditional-highlight-volcano"
	highlightDeepSeekARN = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:traditional-highlight-deepseek"

	legacyDefaultHighlightConfigJSON = `{"min_highlight_score":0.7,"min_completeness_score":0.8,"candidate_min_sec":20,"candidate_target_sec":60,"candidate_max_sec":120,"long_shot_step_sec":30,"min_candidate_start_gap_sec":20,"statement_pause_sec":0.6,"max_context_expansion_sec":8,"max_event_duration_sec":136,"max_lead_sec":0.12,"max_trail_sec":0.2,"min_mean_word_probability":0.5,"min_boundary_word_probability":0.35,"duplicate_overlap_ratio":0.5,"max_highlights_per_episode":3,"candidate_workers":2,"provider":"volcano","base_url":"https://ark.cn-beijing.volces.com/api/v3","model":"doubao-vision-pro-32k","timeout_sec":120,"vision_enabled":true}`
)

// mustHighlightDomain 构造统一 payload 里的 highlight 域。
func mustHighlightDomain(t *testing.T, cfg core.HighlightConfig) map[string]any {
	t.Helper()
	domain, err := core.HighlightParamsDomain(cfg, core.DraftHighlightExportPolicy())
	if err != nil {
		t.Fatal(err)
	}
	return domain
}

func highlightParamsPayload(t *testing.T, cfg core.HighlightConfig) json.RawMessage {
	t.Helper()
	return mustJSON(t, map[string]any{"highlight": mustHighlightDomain(t, cfg)})
}

func saveHighlightConfig(t *testing.T, s *core.Server, cfg core.HighlightConfig, base int64) core.HighlightConfigVersion {
	t.Helper()
	version, err := s.PutParams(context.Background(), highlightParamsPayload(t, cfg), "root", base, core.ConfigTrackV2)
	if err != nil {
		t.Fatalf("保存高光配置 base=%d: %v", base, err)
	}
	saved, err := s.GetHighlightConfig(context.Background(), version)
	if err != nil {
		t.Fatalf("读取高光配置 version=%d: %v", version, err)
	}
	return saved
}

func configureHighlightSecrets(s *core.Server) *testsupport.SecretStore {
	secrets := testsupport.NewSecretStore()
	s.ConfigureHighlightSecrets(secrets, highlightVolcanoARN, highlightDeepSeekARN)
	return secrets
}

func highlightSecretARN(provider core.HighlightProvider) string {
	if provider == core.HighlightProviderDeepSeek {
		return highlightDeepSeekARN
	}
	return highlightVolcanoARN
}

func TestHighlightImmutableConfigSecretsAndDirectAddressing(t *testing.T) {
	recorder := &generationAuthOperationRecorder{}
	s := testutil.NewServerWithAPIOptions(t, recorder.record)
	configureHighlightSecrets(s)

	v1 := saveHighlightConfig(t, s, core.DefaultHighlightConfig(), 0)
	if v1.Version != 1 || len(v1.SHA256) != 64 {
		t.Fatalf("unexpected first version: %+v", v1)
	}
	provider := core.DefaultHighlightConfig().Provider
	if _, err := s.SetHighlightSecret(context.Background(), provider, "highlight-key-one", "root"); err != nil {
		t.Fatal(err)
	}
	first, err := s.ResolveHighlightExecution(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.ConfigRef.Version != 1 || first.SecretVersionID != "version-1" || first.SecretARN != highlightSecretARN(provider) {
		t.Fatalf("first execution did not pin exact metadata: %+v", first)
	}

	updated := core.DefaultHighlightConfig()
	updated.MinHighlightScore = 0.75
	v2 := saveHighlightConfig(t, s, updated, v1.Version)
	if v2.Version != 2 || v2.SHA256 == v1.SHA256 {
		t.Fatalf("second immutable version is invalid: %+v", v2)
	}
	if _, err := s.PutParams(context.Background(), highlightParamsPayload(t, updated), "root", 0, core.ConfigTrackV2); err == nil || !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("stale base_version must conflict: %v", err)
	}
	status, err := s.SetHighlightSecret(context.Background(), provider, "highlight-key-two", "root")
	if err != nil || !status.IsSet || status.MaskedKey != "********" {
		t.Fatalf("replacement status leaked or failed: status=%+v err=%v", status, err)
	}
	second, err := s.ResolveHighlightExecution(context.Background(), nil)
	if err != nil || second.ConfigRef.Version != 2 || second.SecretVersionID != "version-2" || second.Config.MinHighlightScore != 0.75 {
		t.Fatalf("current pointers must select v2/version-2: execution=%+v err=%v", second, err)
	}

	recorder.reset()
	old, err := s.ResolveHighlightExecution(context.Background(), &first.ConfigRef)
	if err != nil || old.ConfigRef != first.ConfigRef || old.SecretVersionID != "version-1" || old.Config.MinHighlightScore != 0.70 {
		t.Fatalf("current rotation changed an old execution: old=%+v err=%v", old, err)
	}
	history, err := s.ParamsHistory(context.Background(), core.ConfigTrackV2)
	if err != nil || len(history) != 2 || history[0].Version != 2 || history[1].Version != 1 {
		t.Fatalf("highlight history is not direct and immutable: history=%+v err=%v", history, err)
	}
	if recorder.count("Scan") != 0 || recorder.count("GetItem") == 0 {
		t.Fatalf("highlight reads must use direct keys without Scan: Scan=%d GetItem=%d", recorder.count("Scan"), recorder.count("GetItem"))
	}

	badHash := first.ConfigRef
	badHash.SHA256 = strings.Repeat("0", 64)
	if _, err := s.ResolveHighlightExecution(context.Background(), &badHash); err == nil || !strings.Contains(err.Error(), core.HighlightConfigChanged) {
		t.Fatalf("hash mismatch must not fall back to current: %v", err)
	}
	badRevision := first.ConfigRef
	badRevision.SecretRevision = strings.Repeat("a", 32)
	if _, err := s.ResolveHighlightExecution(context.Background(), &badRevision); err == nil || !strings.Contains(err.Error(), core.HighlightConfigNotFound) {
		t.Fatalf("missing secret revision must not fall back to current: %v", err)
	}

	cleared, err := s.ClearHighlightSecret(context.Background(), provider, "root")
	if err != nil || cleared.IsSet || cleared.MaskedKey != "" {
		t.Fatalf("clear must only clear the current pointer: status=%+v err=%v", cleared, err)
	}
	if _, err := s.ResolveHighlightExecution(context.Background(), nil); err == nil {
		t.Fatal("new execution must fail after the current secret pointer is cleared")
	}
	if _, err := s.ResolveHighlightExecution(context.Background(), &first.ConfigRef); err != nil {
		t.Fatalf("clearing current must not delete an old exact revision: %v", err)
	}
	statuses, err := s.HighlightSecretStatuses(context.Background())
	clearedStatus := statuses.Volcano
	if provider == core.HighlightProviderDeepSeek {
		clearedStatus = statuses.DeepSeek
	}
	if err != nil || clearedStatus.IsSet || clearedStatus.MaskedKey != "" {
		t.Fatalf("cleared status is invalid: %+v err=%v", statuses, err)
	}
	wire, _ := json.Marshal(statuses)
	for _, forbidden := range []string{"highlight-key-one", "highlight-key-two", "high", highlightVolcanoARN, highlightDeepSeekARN, "version-1", "version-2", "secret_arn", "secret_version_id"} {
		if strings.Contains(string(wire), forbidden) {
			t.Fatalf("public secret status contains %q: %s", forbidden, wire)
		}
	}
}

func TestLegacyHighlightStoredVersionResolveAndReadOnlyMigrationBoundary(t *testing.T) {
	s := testutil.NewServer(t)
	configureHighlightSecrets(s)
	ctx := context.Background()
	digest := sha256.Sum256([]byte(legacyDefaultHighlightConfigJSON))
	legacyHash := hex.EncodeToString(digest[:])
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	storedRecord := mustJSON(t, map[string]any{
		"version": 1, "sha256": legacyHash, "config": json.RawMessage(legacyDefaultHighlightConfigJSON),
		"saved_at": s.Now().Unix(), "actor": "legacy-admin",
	})
	if _, err := cli.SET("fengshen-slicer:params:traditional:highlight:hist:1", string(storedRecord)); err != nil {
		t.Fatal(err)
	}
	currentRecord := mustJSON(t, struct {
		Version int64  `json:"version"`
		SHA256  string `json:"sha256"`
	}{1, legacyHash})
	if _, err := cli.SET("fengshen-slicer:params:traditional:highlight:current", string(currentRecord)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetHighlightSecret(ctx, core.HighlightProviderVolcano, "legacy-vision-secret", "root"); err != nil {
		t.Fatal(err)
	}

	legacy, err := s.ResolveHighlightExecution(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Config.AnalysisChain != core.HighlightAnalysisChainLegacyContactSheetV1 ||
		legacy.Config.AudioFeatureSchema != "" || !legacy.Config.VisionEnabled ||
		legacy.Config.Model != "doubao-vision-pro-32k" || legacy.ConfigRef.SHA256 != legacyHash {
		t.Fatalf("旧视觉配置未按 legacy 固定身份解析: %+v", legacy)
	}
	canonical, hash, err := core.CanonicalHighlightConfig(legacy.Config)
	if err != nil || string(canonical) != legacyDefaultHighlightConfigJSON || hash != legacyHash {
		t.Fatalf("旧配置 canonical JSON/SHA 不稳定: json=%s hash=%s err=%v", canonical, hash, err)
	}
	version, err := s.GetHighlightConfig(ctx, 1)
	if err != nil || version.SHA256 != legacyHash {
		t.Fatalf("旧历史版本读取失败: version=%+v err=%v", version, err)
	}
	projected, _ := json.Marshal(version.Config)
	if string(projected) != legacyDefaultHighlightConfigJSON {
		t.Fatalf("旧管理历史 JSON 被迁移: %s", projected)
	}

	newConfig := core.DefaultHighlightConfig()
	newConfig.BaseURL = legacy.Config.BaseURL // New revision must preserve the hidden historical endpoint.
	newVersion := saveHighlightConfig(t, s, newConfig, 0)
	// 统一后首个传统参数版本就是 1，与旧独立高光版本号撞号；哈希才是权威。
	if newVersion.Version != 1 || newVersion.SHA256 == legacyHash {
		t.Fatalf("新版本写入错误: %+v", newVersion)
	}
	if _, err := s.ResolveHighlightExecution(ctx, &legacy.ConfigRef); err != nil {
		t.Fatalf("新当前版本不得破坏旧视觉 ConfigRef: %v", err)
	}
	storedAfter, err := cli.GET("fengshen-slicer:params:traditional:highlight:hist:1")
	if err != nil || storedAfter.String() != string(storedRecord) {
		t.Fatalf("旧存储记录被原地迁移:\n got=%s\nwant=%s err=%v", storedAfter.String(), storedRecord, err)
	}
	current, err := s.GetHighlightConfig(ctx, 0)
	if err != nil || current.Version != 1 || current.Config.AnalysisChain != core.HighlightAnalysisChainAudioTextV1 || current.Config.VisionEnabled {
		t.Fatalf("当前新版本投影错误: current=%+v err=%v", current, err)
	}
	if current.Config.BaseURL != legacy.Config.BaseURL {
		t.Fatalf("首次统一保存丢失历史服务地址: %+v", current.Config)
	}
}

func TestHighlightAdminSaveHistoricalEndpointAndSecretPreservation(t *testing.T) {
	s := testutil.NewServer(t)
	configureHighlightSecrets(s)
	ctx := context.Background()
	cfg := core.DefaultHighlightConfig()
	cfg.BaseURL = "http://127.0.0.1:11434/historical/v1"
	canonical, hash, err := core.CanonicalHighlightConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	record := mustJSON(t, map[string]any{
		"version": 1, "sha256": hash, "config": canonical,
		"saved_at": s.Now().Unix(), "actor": "historical-admin",
	})
	if _, err := cli.SET("fengshen-slicer:params:traditional:highlight:hist:1", string(record)); err != nil {
		t.Fatal(err)
	}
	// SETCAS compares exact bytes; match highlightConfigCurrent's field order.
	currentSeed := struct {
		Version int64  `json:"version"`
		SHA256  string `json:"sha256"`
	}{Version: 1, SHA256: hash}
	if _, err := cli.SET("fengshen-slicer:params:traditional:highlight:current", string(mustJSON(t, currentSeed))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetHighlightSecret(ctx, cfg.Provider, "historical-secret", "root"); err != nil {
		t.Fatal(err)
	}
	before, err := s.ResolveHighlightExecution(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := json.RawMessage(`{"highlight":{"analysis_chain":"audio_text_v1","audio_feature_schema":"audio_features_v1","scoring":{"provider":"volcano","model":"updated-model","timeout_sec":42}}}`)
	version, err := s.PutParams(ctx, payload, "root", 0, core.ConfigTrackV2)
	if err != nil {
		t.Fatalf("首次统一保存失败: %v", err)
	}
	saved, err := s.GetHighlightConfig(ctx, version)
	if err != nil || saved.Version != 1 || saved.Config.BaseURL != cfg.BaseURL || saved.Config.Model != "updated-model" || saved.Config.TimeoutSec != 42 {
		t.Fatalf("management save lost historical endpoint or cloud edits: %+v err=%v", saved, err)
	}
	after, err := s.ResolveHighlightExecution(ctx, &before.ConfigRef)
	if err != nil || after.ConfigRef != before.ConfigRef || after.SecretVersionID != before.SecretVersionID || after.Config != before.Config {
		t.Fatalf("old execution or secret changed: %+v err=%v", after, err)
	}
	statuses, err := s.HighlightSecretStatuses(ctx)
	if err != nil || !statuses.DeepSeek.IsSet {
		t.Fatalf("config save cleared secret: %+v err=%v", statuses, err)
	}
	stored, err := cli.GET("fengshen-slicer:params:traditional:highlight:hist:1")
	if err != nil || stored.String() != string(record) {
		t.Fatal("historical record was rewritten")
	}
	cfg.BaseURL = "https://custom.example/v1"
	if _, err := s.PutParams(ctx, highlightParamsPayload(t, cfg), "root", 1, core.ConfigTrackV2); err == nil {
		t.Fatal("hidden endpoint edit accepted")
	}
	current, err := s.GetHighlightConfig(ctx, 0)
	if err != nil || current.Version != 1 || current.SHA256 != saved.SHA256 {
		t.Fatal("rejected save changed current configuration")
	}
}

func TestHighlightConfigConcurrentCAS(t *testing.T) {
	s := testutil.NewServer(t)
	saveHighlightConfig(t, s, core.DefaultHighlightConfig(), 0)
	first := core.DefaultHighlightConfig()
	first.MinHighlightScore = 0.71
	second := core.DefaultHighlightConfig()
	second.MinHighlightScore = 0.72
	type result struct {
		version int64
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, cfg := range []core.HighlightConfig{first, second} {
		payload := highlightParamsPayload(t, cfg)
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			version, err := s.PutParams(context.Background(), payload, "concurrent-admin", 1, core.ConfigTrackV2)
			results <- result{version: version, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	succeeded, conflicted := 0, 0
	for result := range results {
		switch {
		case result.err == nil && result.version == 2:
			succeeded++
		case result.err != nil && strings.Contains(result.err.Error(), core.CodeConflict):
			conflicted++
		default:
			t.Errorf("并发 CAS 结果错误: %+v", result)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("同 baseVersion 并发写入必须一成一冲突: success=%d conflict=%d", succeeded, conflicted)
	}
	current, err := s.GetHighlightConfig(context.Background(), 0)
	if err != nil || current.Version != 2 {
		t.Fatalf("CAS 后 current 错误: current=%+v err=%v", current, err)
	}
	history, err := s.ParamsHistory(context.Background(), core.ConfigTrackV2)
	if err != nil || len(history) != 2 {
		t.Fatalf("CAS 冲突不得产生额外历史: history=%+v err=%v", history, err)
	}
}

type highlightDeviceFixture struct {
	server       *core.Server
	key          string
	private      ed25519.PrivateKey
	fingerprints []core.HardwareFingerprint
	ref          core.HighlightConfigRef
}

func newHighlightDeviceFixture(t *testing.T) *highlightDeviceFixture {
	t.Helper()
	s := testutil.NewServer(t)
	configureHighlightSecrets(s)
	version := saveHighlightConfig(t, s, core.DefaultHighlightConfig(), 0)
	if _, err := s.SetHighlightSecret(context.Background(), core.DefaultHighlightConfig().Provider, "signed-highlight-secret", "root"); err != nil {
		t.Fatal(err)
	}
	execution, err := s.ResolveHighlightExecution(context.Background(), nil)
	if err != nil || execution.ConfigRef.Version != version.Version {
		t.Fatalf("resolve fixture: execution=%+v err=%v", execution, err)
	}
	_, private := deviceKeys(t)
	fingerprints := []core.HardwareFingerprint{fp("smbios_uuid", "C"), fp("disk_serial", "D")}
	key := newCard(t, s)
	activation := signedDeviceAuth(t, private, "activate", key, mhA, "highlight-activate", fingerprints, nil)
	if _, err := s.Activate(context.Background(), activation, "user"); err != nil {
		t.Fatal(err)
	}
	return &highlightDeviceFixture{server: s, key: key, private: private, fingerprints: fingerprints, ref: execution.ConfigRef}
}

func (f *highlightDeviceFixture) envelope(t *testing.T, taskInfo map[string]any, nonce string) json.RawMessage {
	t.Helper()
	rawTaskInfo, err := json.Marshal(taskInfo)
	if err != nil {
		t.Fatal(err)
	}
	auth := signedDeviceAuth(t, f.private, "verify-task", f.key, mhA, nonce, f.fingerprints, rawTaskInfo)
	auth.DevicePublicKey = ""
	envelope, err := json.Marshal(core.Envelope{Action: "verify-task", Auth: auth, TaskInfo: rawTaskInfo})
	if err != nil {
		t.Fatal(err)
	}
	return envelope
}

func highlightTask(taskID, requestID, mode string) map[string]any {
	task := map[string]any{"band": true, "target": 3.0, "task_mode": mode, "task_id": taskID}
	if requestID != "" {
		task["request_id"] = requestID
	}
	return task
}

func TestAuthorizeHighlightDeviceTaskRefQuotaAndRedactedUsage(t *testing.T) {
	fixture := newHighlightDeviceFixture(t)
	s := fixture.server
	const taskID = "highlight-task-1"
	resolve := s.AuthorizeHighlight(context.Background(), core.HighlightAuthRequest{
		SignedEnvelope: fixture.envelope(t, highlightTask(taskID, "", "highlight"), "highlight-resolve-1"),
		SourceIP:       " 10.90.0.1 ", Purpose: core.HighlightAuthResolve, TaskID: taskID,
	})
	if !resolve.OK || resolve.Execution == nil || resolve.ConfigRef == nil || resolve.DeviceID == "" {
		t.Fatalf("signed highlight resolve failed: %+v", resolve)
	}
	if resolve.Execution.SecretVersionID != "version-1" || resolve.Execution.SecretARN != highlightSecretARN(core.DefaultHighlightConfig().Provider) {
		t.Fatalf("internal execution snapshot lacks exact secret version: %+v", resolve.Execution)
	}

	standard := s.AuthorizeHighlight(context.Background(), core.HighlightAuthRequest{
		SignedEnvelope: fixture.envelope(t, highlightTask(taskID, "", "standard"), "highlight-standard"),
		SourceIP:       "10.90.0.2", Purpose: core.HighlightAuthResolve, TaskID: taskID,
	})
	if standard.OK || standard.Code != core.CodeHighlightUnauthorized {
		t.Fatalf("standard task must not authorize highlight: %+v", standard)
	}
	mismatchedTask := s.AuthorizeHighlight(context.Background(), core.HighlightAuthRequest{
		SignedEnvelope: fixture.envelope(t, highlightTask(taskID, "", "highlight"), "highlight-task-mismatch"),
		SourceIP:       "10.90.0.3", Purpose: core.HighlightAuthResolve, TaskID: "another-task",
	})
	if mismatchedTask.OK || mismatchedTask.Code != core.CodeHighlightUnauthorized {
		t.Fatalf("external task_id must match signed task_info: %+v", mismatchedTask)
	}
	var badSignatureEnvelope core.Envelope
	if err := json.Unmarshal(fixture.envelope(t, highlightTask(taskID, "", "highlight"), "highlight-bad-signature"), &badSignatureEnvelope); err != nil {
		t.Fatal(err)
	}
	badSignatureEnvelope.Auth.DeviceSignature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	badSignatureWire, _ := json.Marshal(badSignatureEnvelope)
	badSignature := s.AuthorizeHighlight(context.Background(), core.HighlightAuthRequest{
		SignedEnvelope: badSignatureWire, SourceIP: "10.90.0.7", Purpose: core.HighlightAuthResolve, TaskID: taskID,
	})
	if badSignature.OK || badSignature.Code != core.CodeHighlightUnauthorized {
		t.Fatalf("invalid device signature must be rejected: %+v", badSignature)
	}
	var wrongDeviceEnvelope core.Envelope
	signedWrongDevice := fixture.envelope(t, highlightTask(taskID, "", "highlight"), "highlight-wrong-device")
	if err := json.Unmarshal(signedWrongDevice, &wrongDeviceEnvelope); err != nil {
		t.Fatal(err)
	}
	wrongDeviceEnvelope.Auth.DeviceID = "wrong-device"
	wrongDeviceWire, _ := json.Marshal(wrongDeviceEnvelope)
	wrongDevice := s.AuthorizeHighlight(context.Background(), core.HighlightAuthRequest{
		SignedEnvelope: wrongDeviceWire, SourceIP: "10.90.0.8", Purpose: core.HighlightAuthResolve, TaskID: taskID,
	})
	if wrongDevice.OK || wrongDevice.Code != core.CodeHighlightUnauthorized {
		t.Fatalf("wrong device identity/signature must be rejected: %+v", wrongDevice)
	}

	const requestID = "highlight-request-1"
	usage := &core.HighlightUsage{
		Provider: core.DefaultHighlightConfig().Provider, Model: core.DefaultHighlightConfig().Model,
		Episode: 1, CandidateIndex: 2, CandidateID: "candidate-2", Result: "accepted",
		DurationMS: 125, Retries: 1, ImageBytes: 0, InputTokens: 20, OutputTokens: 8,
		AnalysisChain: core.HighlightAnalysisChainAudioTextV1, AudioFeatureSchema: core.HighlightAudioFeatureSchemaV1,
	}
	scoreRequest := core.HighlightAuthRequest{
		SignedEnvelope: fixture.envelope(t, highlightTask(taskID, requestID, "highlight"), "highlight-score-1"),
		SourceIP:       "10.90.0.4", Purpose: core.HighlightAuthScore, TaskID: taskID, RequestID: requestID,
		ConfigRef: &fixture.ref,
	}
	score := s.AuthorizeHighlight(context.Background(), scoreRequest)
	if !score.OK || score.Idempotent {
		t.Fatalf("first score authorization failed: %+v", score)
	}
	scoreRequest.SignedEnvelope = fixture.envelope(t, highlightTask(taskID, requestID, "highlight"), "highlight-score-usage")
	scoreRequest.Usage = usage
	reported := s.AuthorizeHighlight(context.Background(), scoreRequest)
	if !reported.OK || !reported.Idempotent {
		t.Fatalf("post-score usage report failed: %+v", reported)
	}
	scoreRequest.SignedEnvelope = fixture.envelope(t, highlightTask(taskID, requestID, "highlight"), "highlight-score-2")
	retryUsage := *usage
	retryUsage.DurationMS++
	scoreRequest.Usage = &retryUsage
	retry := s.AuthorizeHighlight(context.Background(), scoreRequest)
	if !retry.OK || !retry.Idempotent {
		t.Fatalf("same task/device/request/ref must be idempotent: %+v", retry)
	}
	for _, test := range []struct {
		name   string
		mutate func(*core.HighlightUsage)
	}{
		{name: "missing_chain", mutate: func(usage *core.HighlightUsage) { usage.AnalysisChain = "" }},
		{name: "wrong_schema", mutate: func(usage *core.HighlightUsage) { usage.AudioFeatureSchema = "audio_features_v2" }},
		{name: "image_bytes", mutate: func(usage *core.HighlightUsage) { usage.ImageBytes = 1 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalidUsage := *usage
			test.mutate(&invalidUsage)
			scoreRequest.Usage = &invalidUsage
			scoreRequest.SignedEnvelope = fixture.envelope(t, highlightTask(taskID, requestID, "highlight"), "highlight-invalid-"+test.name)
			response := s.AuthorizeHighlight(context.Background(), scoreRequest)
			if response.OK || response.Code != core.CodeBadRequest {
				t.Fatalf("invalid audio-text usage must be rejected: %+v", response)
			}
		})
	}

	mismatchedRequest := core.HighlightAuthRequest{
		SignedEnvelope: fixture.envelope(t, highlightTask(taskID, "signed-other-request", "highlight"), "highlight-request-mismatch"),
		SourceIP:       "10.90.0.5", Purpose: core.HighlightAuthScore, TaskID: taskID, RequestID: requestID,
		ConfigRef: &fixture.ref,
	}
	mismatched := s.AuthorizeHighlight(context.Background(), mismatchedRequest)
	if mismatched.OK || mismatched.Code != core.CodeHighlightUnauthorized {
		t.Fatalf("external request_id must match signed task_info: %+v", mismatched)
	}
	badRef := fixture.ref
	badRef.SHA256 = strings.Repeat("0", 64)
	badRefResponse := s.AuthorizeHighlight(context.Background(), core.HighlightAuthRequest{
		SignedEnvelope: fixture.envelope(t, highlightTask(taskID, "highlight-request-bad-ref", "highlight"), "highlight-score-bad-ref"),
		SourceIP:       "10.90.0.9", Purpose: core.HighlightAuthScore, TaskID: taskID, RequestID: "highlight-request-bad-ref",
		ConfigRef: &badRef,
	})
	if badRefResponse.OK || badRefResponse.Code != core.HighlightConfigChanged {
		t.Fatalf("score must reject an altered config ref without current fallback: %+v", badRefResponse)
	}

	audits, err := s.AuditList(context.Background(), "__highlight__:"+taskID)
	if err != nil || len(audits) != 1 {
		t.Fatalf("expected one redacted highlight usage audit: audits=%+v err=%v", audits, err)
	}
	auditWire, _ := json.Marshal(audits)
	for _, required := range []string{taskID, requestID, "candidate_index=2", "accepted", "duration_ms=125", "input_tokens=20", "image_bytes=0", "analysis_chain=audio_text_v1", "audio_feature_schema=audio_features_v1"} {
		if !strings.Contains(string(auditWire), required) {
			t.Errorf("safe usage metadata %q missing from audit: %s", required, auditWire)
		}
	}
	for _, forbidden := range []string{"signed-highlight-secret", "sign", highlightVolcanoARN, highlightDeepSeekARN, "secret_version_id", "data_base64", "prompt", "dialogue", "raw_response", "candidate-2"} {
		if strings.Contains(string(auditWire), forbidden) {
			t.Errorf("audit leaked forbidden material %q: %s", forbidden, auditWire)
		}
	}

	day := s.Now().UTC().Format("20060102")
	taskDigest := sha256.Sum256([]byte(taskID))
	quotaKey := "fengshen-slicer:params:traditional:highlight:quota:task:" + day + ":" + hex.EncodeToString(taskDigest[:16])
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	if _, err := cli.SET(quotaKey, int64(1000)); err != nil {
		t.Fatal(err)
	}
	overQuota := s.AuthorizeHighlight(context.Background(), core.HighlightAuthRequest{
		SignedEnvelope: fixture.envelope(t, highlightTask(taskID, "highlight-request-quota", "highlight"), "highlight-score-quota"),
		SourceIP:       "10.90.0.6", Purpose: core.HighlightAuthScore, TaskID: taskID, RequestID: "highlight-request-quota",
		ConfigRef: &fixture.ref,
	})
	if overQuota.OK || overQuota.Code != core.CodeHighlightQuota {
		t.Fatalf("task daily quota must be enforced: %+v", overQuota)
	}
}

func TestHighlightAdminHTTPPermissionCASValidationAndMasking(t *testing.T) {
	s := testutil.NewServer(t)
	configureHighlightSecrets(s)
	testutil.SeedUser(t, s, "root", "test-root-password", core.RoleRoot)
	token := testutil.LoginToken(t, s, "root", "test-root-password")
	callAdmin := func(method, path string, body any, auth string) core.Resp {
		t.Helper()
		var raw []byte
		if body != nil {
			raw = mustJSON(t, body)
		}
		return s.HandleRequest(context.Background(), core.Request{Method: method, Path: path, Body: raw, SourceIP: "10.91.0.1", AuthHeader: auth})
	}

	unauthorized := callAdmin("GET", "/admin/params?track=v2", nil, "")
	if unauthorized.OK || unauthorized.Code != core.CodeUnauthorized {
		t.Fatalf("highlight admin route requires a session: %+v", unauthorized)
	}
	bearer := "Bearer " + token
	putHighlight := func(domain map[string]any, base int64) core.Resp {
		t.Helper()
		return callAdmin("PUT", "/admin/params?track=v2", map[string]any{"payload": map[string]any{"highlight": domain}, "base_version": base}, bearer)
	}
	newDomain := func() map[string]any {
		t.Helper()
		return mustHighlightDomain(t, core.DefaultHighlightConfig())
	}
	created := putHighlight(newDomain(), 0)
	if !created.OK || created.ParamVersion != 1 {
		t.Fatalf("create highlight config over HTTP: %+v", created)
	}
	createdProjection, err := s.GetHighlightConfig(context.Background(), created.ParamVersion)
	if err != nil {
		t.Fatal(err)
	}
	if createdProjection.Config.AnalysisChain != core.HighlightAnalysisChainAudioTextV1 ||
		createdProjection.Config.AudioFeatureSchema != core.HighlightAudioFeatureSchemaV1 ||
		createdProjection.Config.Model != "deepseek-chat" || createdProjection.Config.VisionEnabled {
		t.Fatalf("管理接口新音频文本投影错误: %+v", createdProjection.Config)
	}
	conflict := putHighlight(newDomain(), 0)
	if conflict.OK || conflict.Code != core.CodeConflict {
		t.Fatalf("stale HTTP base_version must conflict: %+v", conflict)
	}
	invalid := putHighlight(map[string]any{"api_key": "must-not-be-accepted"}, 1)
	if invalid.OK || invalid.Code != core.CodeBadRequest {
		t.Fatalf("unknown/secret config fields must be rejected: %+v", invalid)
	}
	for _, test := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"missing chain", func(domain map[string]any) { delete(domain, "analysis_chain") }},
		{"legacy chain", func(domain map[string]any) {
			domain["analysis_chain"] = core.HighlightAnalysisChainLegacyContactSheetV1
		}},
		{"invalid schema", func(domain map[string]any) { domain["audio_feature_schema"] = "audio_features_v2" }},
		{"cloud vision", func(domain map[string]any) { domain["scoring"].(map[string]any)["vision_enabled"] = true }},
		{"local vision", func(domain map[string]any) { domain["analysis"].(map[string]any)["local_vision_enabled"] = true }},
		{"local subdomain", func(domain map[string]any) { domain["local"] = map[string]any{"vision_enabled": true} }},
	} {
		domain := newDomain()
		test.mutate(domain)
		response := putHighlight(domain, 1)
		if response.OK || response.Code != core.CodeBadRequest {
			t.Errorf("%s 必须在管理写入边界拒绝: %+v", test.name, response)
		}
	}
	wrongProviderField := callAdmin("PUT", "/admin/params/highlight-secret", map[string]any{"provider": "volcano", "key": "s3cr-highlight-key"}, bearer)
	if wrongProviderField.OK || wrongProviderField.Code != core.CodeBadRequest {
		t.Fatalf("V3 provider field must not address highlight secrets: %+v", wrongProviderField)
	}
	const audioTextKey = "s3cr-audio-text-9Z8"
	provider := core.DefaultHighlightConfig().Provider
	set := callAdmin("PUT", "/admin/params/highlight-secret", map[string]any{"highlight_provider": provider, "key": audioTextKey}, bearer)
	if !set.OK || !set.IsSet || set.MaskedKey != "********" {
		t.Fatalf("set highlight secret over HTTP: %+v", set)
	}
	for _, response := range []core.Resp{
		set,
		callAdmin("GET", "/admin/params/highlight-secret", nil, bearer),
		callAdmin("GET", "/admin/params?track=v2", nil, bearer),
	} {
		wire, _ := json.Marshal(response)
		for _, forbidden := range []string{audioTextKey, "s3cr", "9Z8", highlightVolcanoARN, highlightDeepSeekARN, "version-1", "secret_arn", "secret_version_id", "api_key"} {
			if strings.Contains(string(wire), forbidden) {
				t.Fatalf("admin GET/PUT leaked %q: %s", forbidden, wire)
			}
		}
	}
	history := callAdmin("GET", "/admin/params/history?track=v2", nil, bearer)
	if !history.OK || !strings.Contains(history.Message, `"version":1`) {
		t.Fatalf("highlight history route failed: %+v", history)
	}
	detail := callAdmin("GET", "/admin/params/history/1?track=v2", nil, bearer)
	if !detail.OK || detail.ParamVersion != 1 {
		t.Fatalf("highlight history detail route failed: %+v", detail)
	}
	// Admin uses per-provider secret pointers, not the device revision carried
	// in dev/user payloads. A full UI-shaped provider switch must stay independent.
	oldExecution, err := s.ResolveHighlightExecution(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	nextConfig := createdProjection.Config
	nextConfig.Provider, nextConfig.Model = core.HighlightProviderVolcano, "ep-new-cloud"
	newKey := callAdmin("PUT", "/admin/params/highlight-secret", map[string]any{"highlight_provider": nextConfig.Provider, "key": "new-volcano-cloud-key"}, bearer)
	if !newKey.OK {
		t.Fatalf("new provider key: %+v", newKey)
	}
	switched := putHighlight(mustHighlightDomain(t, nextConfig), 1)
	if !switched.OK || switched.ParamVersion != 2 {
		t.Fatalf("UI-shaped provider switch: %+v", switched)
	}
	newExecution, err := s.ResolveHighlightExecution(context.Background(), nil)
	if err != nil || newExecution.Config.Provider != nextConfig.Provider || newExecution.Config.BaseURL != createdProjection.Config.BaseURL || newExecution.ConfigRef.SecretRevision == oldExecution.ConfigRef.SecretRevision {
		t.Fatalf("provider switch lost history or reused other provider secret: %+v %v", newExecution, err)
	}
	oldAgain, err := s.ResolveHighlightExecution(context.Background(), &oldExecution.ConfigRef)
	if err != nil || oldAgain.Config != oldExecution.Config || oldAgain.ConfigRef != oldExecution.ConfigRef || oldAgain.SecretVersionID != oldExecution.SecretVersionID {
		t.Fatalf("provider switch changed historical execution: %+v %v", oldAgain, err)
	}
	detailAgain := callAdmin("GET", "/admin/params/history/1?track=v2", nil, bearer)
	if !detailAgain.OK || detailAgain.Message != detail.Message {
		t.Fatal("provider switch rewrote old config history")
	}
	cleared := callAdmin("POST", "/admin/params/highlight-secret/clear", map[string]any{"highlight_provider": provider}, bearer)
	if !cleared.OK || cleared.IsSet || cleared.MaskedKey != "" {
		t.Fatalf("clear highlight current pointer over HTTP: %+v", cleared)
	}
}
