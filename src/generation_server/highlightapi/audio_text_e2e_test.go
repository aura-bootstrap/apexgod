package highlightapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/scoring"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
)

type loopbackBilling struct {
	mu          sync.Mutex
	current     int64
	configs     map[int64]PublicConfig
	refs        map[int64]ConfigRef
	requestRefs map[string]ConfigRef
	usages      map[string]Usage
	taskQuota   int
	deviceQuota int
	audits      []string
}

func newLoopbackBilling() *loopbackBilling {
	return &loopbackBilling{
		configs: map[int64]PublicConfig{}, refs: map[int64]ConfigRef{}, requestRefs: map[string]ConfigRef{}, usages: map[string]Usage{},
	}
}

func (b *loopbackBilling) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Content-Type", "application/json")
	switch request.URL.Path {
	case "/admin/params/highlight":
		b.saveConfig(response, request)
	case "/highlightauth":
		var input AuthorizationRequest
		if err := decodeOne(http.MaxBytesReader(response, request.Body, MaxBodyBytes), &input); err != nil {
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(response).Encode(b.authorize(input))
	case "/audit":
		b.mu.Lock()
		audits := append([]string(nil), b.audits...)
		b.mu.Unlock()
		_ = json.NewEncoder(response).Encode(audits)
	default:
		response.WriteHeader(http.StatusNotFound)
	}
}

func (b *loopbackBilling) saveConfig(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPut {
		response.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var input struct {
		Payload     json.RawMessage `json:"payload"`
		BaseVersion int64           `json:"base_version"`
	}
	if err := decodeOne(http.MaxBytesReader(response, request.Body, MaxBodyBytes), &input); err != nil {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	var config PublicConfig
	if err := decodeOne(bytes.NewReader(input.Payload), &config); err != nil || config.Validate() != nil || config.AnalysisChain != AnalysisChainAudioTextV1 || config.VisionEnabled {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if input.BaseVersion != int64(b.current) {
		response.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(response).Encode(map[string]any{"code": "CONFLICT", "current_version": b.current})
		return
	}
	canonical, err := json.Marshal(config)
	if err != nil {
		response.WriteHeader(http.StatusBadRequest)
		return
	}
	digest := sha256.Sum256(canonical)
	b.current++
	ref := ConfigRef{Track: TrackTraditional, Version: int64(b.current), SHA256: hex.EncodeToString(digest[:]), SecretRevision: "secret-revision-" + strconv.FormatInt(b.current, 10)}
	b.configs[b.current] = config
	b.refs[b.current] = ref
	_ = json.NewEncoder(response).Encode(map[string]any{
		"version": b.current, "config": config, "config_ref": ref, "api_key_set": true, "masked_key": "********",
	})
}

func (b *loopbackBilling) seedLegacy(config PublicConfig, version int) ConfigRef {
	canonical, _ := json.Marshal(config)
	digest := sha256.Sum256(canonical)
	ref := ConfigRef{Track: TrackTraditional, Version: int64(version), SHA256: hex.EncodeToString(digest[:]), SecretRevision: "legacy-secret"}
	b.mu.Lock()
	b.configs[int64(version)] = config
	b.refs[int64(version)] = ref
	b.mu.Unlock()
	return ref
}

func (b *loopbackBilling) authorize(input AuthorizationRequest) authorizationWire {
	fail := func(code ErrorCode) authorizationWire {
		return authorizationWire{OK: false, Code: string(code), Message: safeErrorMessage(code)}
	}
	if !validEnvelope(input.SignedEnvelope) || strings.TrimSpace(input.SourceIP) == "" || !validIdentifier(input.TaskID) {
		return fail(CodeUnauthorized)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	version := b.current
	if input.ConfigRef != nil {
		version = input.ConfigRef.Version
	}
	config, ok := b.configs[version]
	if !ok {
		return fail(CodeConfigNotFound)
	}
	ref := b.refs[version]
	if input.ConfigRef != nil && *input.ConfigRef != ref {
		return fail(CodeConfigChanged)
	}
	if input.Purpose == PurposeResolve {
		if input.RequestID != "" || input.Usage != nil {
			return fail(CodeUnauthorized)
		}
	} else if input.Purpose == PurposeScore {
		if input.ConfigRef == nil || !validIdentifier(input.RequestID) {
			return fail(CodeUnauthorized)
		}
	} else {
		return fail(CodeUnauthorized)
	}
	idempotent := false
	key := input.TaskID + "\x00" + input.RequestID
	if input.Purpose == PurposeScore {
		if previous, exists := b.requestRefs[key]; exists {
			if previous != ref {
				return fail(CodeConfigChanged)
			}
			idempotent = true
		} else {
			b.requestRefs[key] = ref
			b.taskQuota++
			b.deviceQuota++
		}
	}
	if input.Usage != nil {
		if input.Purpose != PurposeScore || !idempotent {
			return fail(CodeUnauthorized)
		}
		usage := *input.Usage
		if config.AnalysisChain == AnalysisChainAudioTextV1 {
			if usage.AnalysisChain != AnalysisChainAudioTextV1 || usage.AudioFeatureSchema != AudioFeatureSchemaV1 || usage.ImageBytes != 0 {
				return fail(CodeForbidden)
			}
		} else if usage.AnalysisChain != "" || usage.AudioFeatureSchema != "" {
			return fail(CodeForbidden)
		}
		if _, recorded := b.usages[key]; !recorded {
			b.usages[key] = usage
			detail := "task_id=" + input.TaskID + " device_id=device-loopback request_id=" + input.RequestID +
				" track=traditional config_version=" + strconv.FormatInt(ref.Version, 10) +
				" config_sha256=" + ref.SHA256 + " secret_revision=" + ref.SecretRevision +
				" provider=" + usage.Provider + " model=" + usage.Model +
				" candidate_index=" + strconv.Itoa(usage.CandidateIndex) + " result=" + usage.Result +
				" duration_ms=" + strconv.FormatInt(usage.DurationMS, 10) + " retries=" + strconv.Itoa(usage.Retries) +
				" image_bytes=" + strconv.Itoa(usage.ImageBytes) +
				" input_tokens=" + strconv.Itoa(usage.InputTokens) + " output_tokens=" + strconv.Itoa(usage.OutputTokens)
			if usage.AnalysisChain != "" {
				detail += " analysis_chain=" + usage.AnalysisChain + " audio_feature_schema=" + usage.AudioFeatureSchema
			}
			b.audits = append(b.audits, detail)
		}
	}
	expires := time.Now().Add(time.Hour).Unix()
	configCopy := config
	refCopy := ref
	return authorizationWire{
		OK: true, Principal: "card:loopback", DeviceID: "device-loopback", ConfigRef: &refCopy, Config: &configCopy,
		Execution: &executionSnapshotWire{Config: config, ConfigRef: ref, SecretARN: "arn:loopback:test", SecretVersionID: ref.SecretRevision},
		ExpiresAt: &expires, Idempotent: idempotent,
	}
}

type httpLambdaInvoke struct {
	endpoint string
	client   *http.Client
}

func (i *httpLambdaInvoke) Invoke(ctx context.Context, input *lambda.InvokeInput, _ ...func(*lambda.Options)) (*lambda.InvokeOutput, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, i.endpoint, bytes.NewReader(input.Payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := i.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, MaxBodyBytes+1))
	if err != nil || response.StatusCode != http.StatusOK || len(payload) > MaxBodyBytes {
		return nil, errors.New("loopback Billing invocation failed")
	}
	return &lambda.InvokeOutput{Payload: payload}, nil
}

func saveLoopbackConfig(t *testing.T, client *http.Client, endpoint string, config PublicConfig, baseVersion int) (*httptest.ResponseRecorder, map[string]json.RawMessage) {
	t.Helper()
	configPayload, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"payload": json.RawMessage(configPayload), "base_version": baseVersion})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPut, endpoint, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	recorder.Code = response.StatusCode
	recorder.Body = bytes.NewBuffer(body)
	var object map[string]json.RawMessage
	if len(body) > 0 {
		if err := json.Unmarshal(body, &object); err != nil {
			t.Fatal(err)
		}
	}
	return recorder, object
}

func TestManagementResolveScoreBillingAuditLoopback(t *testing.T) {
	billing := newLoopbackBilling()
	billingServer := httptest.NewServer(billing)
	defer billingServer.Close()

	var cloudMu sync.Mutex
	cloudAttempts := map[string]int{}
	cloudBodies := map[string][]byte{}
	var cloudModels []string
	cloud := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, MaxBodyBytes))
		if err != nil {
			t.Errorf("read cloud request: %v", err)
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		var envelope struct {
			Model          string          `json:"model"`
			ResponseFormat json.RawMessage `json:"response_format"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil || envelope.Model == "" {
			t.Errorf("invalid OpenAI-compatible cloud request: %v", err)
			response.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.URL.Path != "/chat/completions" || request.Header.Get("Authorization") != "Bearer sk-test-highlight" {
			t.Errorf("cloud path or credential changed")
			response.WriteHeader(http.StatusUnauthorized)
			return
		}
		requestID := request.Header.Get("X-Request-ID")
		cloudMu.Lock()
		cloudAttempts[requestID]++
		attempt := cloudAttempts[requestID]
		cloudModels = append(cloudModels, envelope.Model)
		if previous, exists := cloudBodies[requestID]; exists && !bytes.Equal(previous, body) {
			t.Errorf("same logical request changed provider body for %s", requestID)
		} else if !exists {
			cloudBodies[requestID] = append([]byte(nil), body...)
		}
		cloudMu.Unlock()
		isAudioText := len(envelope.ResponseFormat) != 0
		if isAudioText {
			var textRequest scoring.TextRequest
			if err := decodeOne(bytes.NewReader(body), &textRequest); err != nil {
				t.Errorf("cloud did not receive shared TextRequest: %v", err)
			}
			for _, forbidden := range []string{"image_url", "data:image", "base64", "contact_sheet", "visual_score"} {
				if bytes.Contains(body, []byte(forbidden)) {
					t.Errorf("audio-text provider body contains %q", forbidden)
				}
			}
		}
		if requestID == "e2e-retry" && attempt <= scoring.DefaultMaxRetries+1 {
			response.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if isAudioText {
			writeAudioTextProviderResponse(t, response)
		} else {
			writeProviderResponse(t, response)
		}
	}))
	defer cloud.Close()

	lambdaAuthorizer, err := NewLambdaAuthorizer(&httpLambdaInvoke{endpoint: billingServer.URL + "/highlightauth", client: billingServer.Client()}, "loopback-highlightauth")
	if err != nil {
		t.Fatal(err)
	}
	secrets := &fakeSecrets{}
	factory := func(config PublicConfig, key string) (ScoreService, error) {
		if key != "sk-test-highlight" {
			return nil, errors.New("unexpected test secret")
		}
		return defaultScorerFactory(config, key)
	}
	server, err := NewServer(lambdaAuthorizer, secrets, factory)
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(server)
	defer api.Close()
	client, err := NewClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.AllowInsecure = true
	client.Attempts = 2
	client.Sleep = func(context.Context, time.Duration) error { return nil }

	fixedConfig := DefaultPublicConfig()
	fixedConfig.BaseURL = cloud.URL
	fixedConfig.Model = "fixed-e2e-text-model"
	created, createdBody := saveLoopbackConfig(t, billingServer.Client(), billingServer.URL+"/admin/params/highlight", fixedConfig, 0)
	if created.Code != http.StatusOK {
		t.Fatalf("management config save failed: %d %s", created.Code, created.Body.String())
	}
	if string(createdBody["api_key_set"]) != "true" || string(createdBody["masked_key"]) != `"********"` || bytes.Contains(created.Body.Bytes(), []byte("sk-test-highlight")) {
		t.Fatalf("management secret projection is unsafe: %s", created.Body.String())
	}
	var fixedRef ConfigRef
	if err := json.Unmarshal(createdBody["config_ref"], &fixedRef); err != nil {
		t.Fatal(err)
	}
	conflict, _ := saveLoopbackConfig(t, billingServer.Client(), billingServer.URL+"/admin/params/highlight", fixedConfig, 0)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("stale management base_version did not conflict: %d", conflict.Code)
	}
	resolved, err := client.Resolve(context.Background(), "e2e-task", "3.14.0", nil, testEnvelope)
	if err != nil || resolved.ConfigRef != fixedRef || resolved.Config.Model != fixedConfig.Model {
		t.Fatalf("initial resolve failed: %+v %v", resolved, err)
	}
	currentConfig := fixedConfig
	currentConfig.Model = "current-e2e-text-model"
	updated, _ := saveLoopbackConfig(t, billingServer.Client(), billingServer.URL+"/admin/params/highlight", currentConfig, 1)
	if updated.Code != http.StatusOK {
		t.Fatalf("second config save failed: %d %s", updated.Code, updated.Body.String())
	}
	fixed, err := client.Resolve(context.Background(), "e2e-task", "3.14.0", &fixedRef, testEnvelope)
	if err != nil || fixed.Config.Model != fixedConfig.Model || fixed.ConfigRef != fixedRef {
		t.Fatalf("fixed ref drifted after current update: %+v %v", fixed, err)
	}

	remote := &RemoteScorer{Client: client, TaskID: "e2e-task", ClientVersion: "3.14.0", ConfigRef: fixedRef, EnvelopeFactory: testEnvelope}
	success := audioTextCandidateForAPI()
	success.TaskID = "e2e-task"
	success.RequestID = "e2e-success"
	for attempt := 0; attempt < 2; attempt++ {
		events, err := remote.ScoreEvents(context.Background(), success)
		if err != nil || len(events) != 2 {
			t.Fatalf("idempotent success attempt %d failed: events=%v err=%v", attempt, events, err)
		}
	}
	retry := audioTextCandidateForAPI()
	retry.TaskID = "e2e-task"
	retry.RequestID = "e2e-retry"
	if events, err := remote.ScoreEvents(context.Background(), retry); err != nil || len(events) != 2 {
		t.Fatalf("same-request retry failed: events=%v err=%v", events, err)
	}

	legacyConfig := legacyPublicConfig()
	legacyConfig.BaseURL = cloud.URL
	legacyRef := billing.seedLegacy(legacyConfig, 50)
	legacyRemote := &RemoteScorer{Client: client, TaskID: "e2e-task", ClientVersion: "3.14.0", ConfigRef: legacyRef, EnvelopeFactory: testEnvelope}
	legacy := scoring.ContractCandidate()
	legacy.TaskID = "e2e-task"
	legacy.RequestID = "e2e-legacy"
	legacy.Image = &scoring.ImageInput{MIMEType: "image/jpeg", DataBase64: "/9j/2Q=="}
	if events, err := legacyRemote.ScoreEvents(context.Background(), legacy); err != nil || len(events) != 2 {
		t.Fatalf("legacy fixed-ref regression failed: events=%v err=%v", events, err)
	}

	auditResponse, err := billingServer.Client().Get(billingServer.URL + "/audit")
	if err != nil {
		t.Fatal(err)
	}
	var audits []string
	if err := json.NewDecoder(auditResponse.Body).Decode(&audits); err != nil {
		t.Fatal(err)
	}
	auditResponse.Body.Close()
	if len(audits) != 3 {
		t.Fatalf("idempotent audit count = %d, want 3: %+v", len(audits), audits)
	}
	billing.mu.Lock()
	taskQuota, deviceQuota := billing.taskQuota, billing.deviceQuota
	successUsage := billing.usages["e2e-task\x00e2e-success"]
	retryUsage := billing.usages["e2e-task\x00e2e-retry"]
	legacyUsage := billing.usages["e2e-task\x00e2e-legacy"]
	billing.mu.Unlock()
	if taskQuota != 3 || deviceQuota != 3 {
		t.Fatalf("retries or idempotency consumed extra quota: task=%d device=%d", taskQuota, deviceQuota)
	}
	if successUsage.Result != "accepted" || successUsage.AnalysisChain != AnalysisChainAudioTextV1 || successUsage.ImageBytes != 0 || successUsage.InputTokens != 21 {
		t.Fatalf("accepted usage was not persisted: %+v", successUsage)
	}
	if retryUsage.Result != "failed" || retryUsage.AnalysisChain != AnalysisChainAudioTextV1 || retryUsage.ImageBytes != 0 {
		t.Fatalf("first idempotent retry usage was not preserved: %+v", retryUsage)
	}
	if legacyUsage.ImageBytes != 4 || legacyUsage.AnalysisChain != "" || legacyUsage.AudioFeatureSchema != "" {
		t.Fatalf("legacy usage changed: %+v", legacyUsage)
	}
	joinedAudits := strings.Join(audits, "\n")
	for _, required := range []string{"analysis_chain=audio_text_v1", "audio_feature_schema=audio_features_v1", "image_bytes=0", "image_bytes=4", "request_id=e2e-success"} {
		if !strings.Contains(joinedAudits, required) {
			t.Errorf("audit missing %q: %s", required, joinedAudits)
		}
	}
	for _, forbidden := range []string{"第一句", "data_base64", "audio_features\":", "prompt", "raw_response", "sk-test-highlight", "arn:loopback:test"} {
		if strings.Contains(joinedAudits, forbidden) {
			t.Errorf("audit leaked %q: %s", forbidden, joinedAudits)
		}
	}
	for _, audit := range audits {
		if strings.Contains(audit, "request_id=e2e-legacy") && (strings.Contains(audit, "analysis_chain=") || strings.Contains(audit, "audio_feature_schema=")) {
			t.Fatalf("legacy audit detail gained new fields: %s", audit)
		}
	}
	cloudMu.Lock()
	models := append([]string(nil), cloudModels...)
	cloudMu.Unlock()
	expectedProviderCalls := 2 + scoring.DefaultMaxRetries + 2 + 1
	if len(models) != expectedProviderCalls || models[0] != fixedConfig.Model || models[1] != fixedConfig.Model || models[len(models)-1] != "doubao-vision-pro-32k" {
		t.Fatalf("fixed config or legacy model was not preserved: %s", fmt.Sprint(models))
	}
}
