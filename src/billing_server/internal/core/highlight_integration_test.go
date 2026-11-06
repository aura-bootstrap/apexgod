package core_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	redimo "github.com/aura-studio/redimo/v2"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
	"fengshen-slicer/billingserver/testsupport"
)

const (
	highlightVolcanoARN  = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:traditional-highlight-volcano"
	highlightDeepSeekARN = "arn:aws:secretsmanager:ap-east-1:123456789012:secret:traditional-highlight-deepseek"
)

func saveHighlightConfig(t *testing.T, s *core.Server, cfg core.HighlightConfig, base int64) core.HighlightConfigVersion {
	t.Helper()
	payload, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.PutHighlightConfig(context.Background(), payload, "root", base)
	if err != nil {
		t.Fatalf("保存高光配置 base=%d: %v", base, err)
	}
	return version
}

func configureHighlightSecrets(s *core.Server) *testsupport.SecretStore {
	secrets := testsupport.NewSecretStore()
	s.ConfigureHighlightSecrets(secrets, highlightVolcanoARN, highlightDeepSeekARN)
	return secrets
}

func TestHighlightImmutableConfigSecretsAndDirectAddressing(t *testing.T) {
	recorder := &generationAuthOperationRecorder{}
	s := testutil.NewServerWithAPIOptions(t, recorder.record)
	configureHighlightSecrets(s)

	v1 := saveHighlightConfig(t, s, core.DefaultHighlightConfig(), 0)
	if v1.Version != 1 || len(v1.SHA256) != 64 {
		t.Fatalf("unexpected first version: %+v", v1)
	}
	if _, err := s.SetHighlightSecret(context.Background(), core.HighlightProviderVolcano, "highlight-key-one", "root"); err != nil {
		t.Fatal(err)
	}
	first, err := s.ResolveHighlightExecution(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.ConfigRef.Version != 1 || first.SecretVersionID != "version-1" || first.SecretARN != highlightVolcanoARN {
		t.Fatalf("first execution did not pin exact metadata: %+v", first)
	}

	updated := core.DefaultHighlightConfig()
	updated.MinHighlightScore = 0.75
	v2 := saveHighlightConfig(t, s, updated, v1.Version)
	if v2.Version != 2 || v2.SHA256 == v1.SHA256 {
		t.Fatalf("second immutable version is invalid: %+v", v2)
	}
	if _, err := s.PutHighlightConfig(context.Background(), mustJSON(t, updated), "root", 0); err == nil || !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("stale base_version must conflict: %v", err)
	}
	status, err := s.SetHighlightSecret(context.Background(), core.HighlightProviderVolcano, "highlight-key-two", "root")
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
	history, err := s.HighlightConfigHistory(context.Background())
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

	cleared, err := s.ClearHighlightSecret(context.Background(), core.HighlightProviderVolcano, "root")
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
	if err != nil || statuses.Volcano.IsSet || statuses.Volcano.MaskedKey != "" {
		t.Fatalf("cleared status is invalid: %+v err=%v", statuses, err)
	}
	wire, _ := json.Marshal(statuses)
	for _, forbidden := range []string{"highlight-key-one", "highlight-key-two", "high", highlightVolcanoARN, "version-1", "version-2", "secret_arn", "secret_version_id"} {
		if strings.Contains(string(wire), forbidden) {
			t.Fatalf("public secret status contains %q: %s", forbidden, wire)
		}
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
	if _, err := s.SetHighlightSecret(context.Background(), core.HighlightProviderVolcano, "signed-highlight-secret", "root"); err != nil {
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
	if resolve.Execution.SecretVersionID != "version-1" || resolve.Execution.SecretARN != highlightVolcanoARN {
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
		Provider: core.HighlightProviderVolcano, Model: core.DefaultHighlightConfig().Model,
		Episode: 1, CandidateIndex: 2, CandidateID: "candidate-2", Result: "accepted",
		DurationMS: 125, Retries: 1, ImageBytes: 1024, InputTokens: 20, OutputTokens: 8,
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
	for _, required := range []string{taskID, requestID, "candidate-2", "accepted", "duration_ms=125", "input_tokens=20"} {
		if !strings.Contains(string(auditWire), required) {
			t.Errorf("safe usage metadata %q missing from audit: %s", required, auditWire)
		}
	}
	for _, forbidden := range []string{"signed-highlight-secret", "sign", highlightVolcanoARN, "secret_version_id", "data_base64", "prompt", "dialogue", "raw_response"} {
		if strings.Contains(string(auditWire), forbidden) {
			t.Errorf("audit leaked forbidden material %q: %s", forbidden, auditWire)
		}
	}

	day := s.Now().UTC().Format("20060102")
	taskDigest := sha256.Sum256([]byte(taskID))
	quotaKey := "fengshen-slicer:params:traditional:highlight:quota:task:" + day + ":" + hex.EncodeToString(taskDigest[:16])
	cli := redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
	if _, err := cli.SET(quotaKey, "1000"); err != nil {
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

	unauthorized := callAdmin("GET", "/admin/params/highlight", nil, "")
	if unauthorized.OK || unauthorized.Code != core.CodeUnauthorized {
		t.Fatalf("highlight admin route requires a session: %+v", unauthorized)
	}
	bearer := "Bearer " + token
	created := callAdmin("PUT", "/admin/params/highlight", map[string]any{"payload": core.DefaultHighlightConfig(), "base_version": 0}, bearer)
	if !created.OK || created.ParamVersion != 1 {
		t.Fatalf("create highlight config over HTTP: %+v", created)
	}
	conflict := callAdmin("PUT", "/admin/params/highlight", map[string]any{"payload": core.DefaultHighlightConfig(), "base_version": 0}, bearer)
	if conflict.OK || conflict.Code != core.CodeConflict {
		t.Fatalf("stale HTTP base_version must conflict: %+v", conflict)
	}
	invalid := callAdmin("PUT", "/admin/params/highlight", map[string]any{"payload": map[string]any{"api_key": "must-not-be-accepted"}, "base_version": 1}, bearer)
	if invalid.OK || invalid.Code != core.CodeBadRequest {
		t.Fatalf("unknown/secret config fields must be rejected: %+v", invalid)
	}
	wrongProviderField := callAdmin("PUT", "/admin/params/highlight-secret", map[string]any{"provider": "volcano", "key": "s3cr-highlight-key"}, bearer)
	if wrongProviderField.OK || wrongProviderField.Code != core.CodeBadRequest {
		t.Fatalf("V3 provider field must not address highlight secrets: %+v", wrongProviderField)
	}
	set := callAdmin("PUT", "/admin/params/highlight-secret", map[string]any{"highlight_provider": "volcano", "key": "s3cr-highlight-key"}, bearer)
	if !set.OK || !set.IsSet || set.MaskedKey != "********" {
		t.Fatalf("set highlight secret over HTTP: %+v", set)
	}
	for _, response := range []core.Resp{
		set,
		callAdmin("GET", "/admin/params/highlight-secret", nil, bearer),
		callAdmin("GET", "/admin/params/highlight", nil, bearer),
	} {
		wire, _ := json.Marshal(response)
		for _, forbidden := range []string{"s3cr-highlight-key", "s3cr", highlightVolcanoARN, "version-1", "secret_arn", "secret_version_id"} {
			if strings.Contains(string(wire), forbidden) {
				t.Fatalf("admin GET/PUT leaked %q: %s", forbidden, wire)
			}
		}
	}
	history := callAdmin("GET", "/admin/params/highlight/history", nil, bearer)
	if !history.OK || !strings.Contains(history.Message, `"version":1`) {
		t.Fatalf("highlight history route failed: %+v", history)
	}
	detail := callAdmin("GET", "/admin/params/highlight/history/1", nil, bearer)
	if !detail.OK || detail.ParamVersion != 1 {
		t.Fatalf("highlight history detail route failed: %+v", detail)
	}
	cleared := callAdmin("POST", "/admin/params/highlight-secret/clear", map[string]any{"highlight_provider": "volcano"}, bearer)
	if !cleared.OK || cleared.IsSet || cleared.MaskedKey != "" {
		t.Fatalf("clear highlight current pointer over HTTP: %+v", cleared)
	}
}
