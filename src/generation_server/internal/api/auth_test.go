package api

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
)

type invokeStub struct {
	output *lambda.InvokeOutput
	err    error
	body   []byte
}

func (s *invokeStub) Invoke(_ context.Context, input *lambda.InvokeInput, _ ...func(*lambda.Options)) (*lambda.InvokeOutput, error) {
	s.body = append([]byte(nil), input.Payload...)
	return s.output, s.err
}

const (
	billingWireFixturePath = "../../../billing_server/internal/core/testdata/generation_auth_success.json"
	billingWireExpiresAt   = int64(1767229200)
)

func readBillingWireFixture(t *testing.T) []byte {
	t.Helper()
	payload, err := os.ReadFile(billingWireFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func mutateBillingWireFixture(t *testing.T, mutate func(map[string]any)) []byte {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(readBillingWireFixture(t), &payload); err != nil {
		t.Fatal(err)
	}
	mutate(payload)
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func billingWireRequest() AuthorizationRequest {
	return AuthorizationRequest{
		SignedEnvelope: json.RawMessage(`{"signed":"envelope"}`), SourceIP: "192.0.2.1",
		ConfigRef: testPolicyConfigRef(), ClientVersion: "3.0.0", Purpose: AuthorizationCreateJob,
		TemplateID: "template-1", TemplateVersion: 3,
		Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	}
}

func TestAuthorizationAcceptsOfficialGenerationRanges(t *testing.T) {
	for _, resolution := range []string{"480p", "768P", "1080p", "2K"} {
		if !validGenerationResolution(resolution) {
			t.Errorf("official resolution %q rejected", resolution)
		}
	}
	for _, ratio := range []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"} {
		if !validGenerationRatio(ratio) {
			t.Errorf("official ratio %q rejected", ratio)
		}
	}
	for _, duration := range []int{4, 30} {
		request := billingWireRequest()
		request.DurationSeconds = duration
		if err := validateAuthorizationPurpose(testExecutionSnapshot(3), request); err != nil {
			t.Errorf("official duration %d rejected: %v", duration, err)
		}
	}
}

func TestBillingWirePolicyFieldSetMatchesPolicySnapshot(t *testing.T) {
	var response map[string]json.RawMessage
	if err := json.Unmarshal(readBillingWireFixture(t), &response); err != nil {
		t.Fatal(err)
	}
	var wireFields map[string]json.RawMessage
	if err := json.Unmarshal(response["server_policy_snapshot"], &wireFields); err != nil {
		t.Fatal(err)
	}
	actual := make(map[string]bool, len(wireFields))
	for name := range wireFields {
		actual[name] = true
	}
	expected := make(map[string]bool)
	policyType := reflect.TypeOf(contracts.PolicySnapshot{})
	for index := 0; index < policyType.NumField(); index++ {
		name := strings.Split(policyType.Field(index).Tag.Get("json"), ",")[0]
		expected[name] = true
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("billing policy fields differ from contracts.PolicySnapshot: actual=%v expected=%v", actual, expected)
	}
}

func TestLambdaAuthorizerStrictContractAndSecretRejection(t *testing.T) {
	valid := readBillingWireFixture(t)
	stub := &invokeStub{output: &lambda.InvokeOutput{Payload: valid}}
	authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
	if err != nil {
		t.Fatal(err)
	}
	request := billingWireRequest()
	authorized, err := authorizer.AuthorizeGeneration(context.Background(), request)
	if err != nil || authorized.Principal != "principal" {
		t.Fatalf("valid billing authorization failed: %#v, %v", authorized, err)
	}
	if !authorized.ExpiresAt.Equal(time.Unix(billingWireExpiresAt, 0).UTC()) {
		t.Fatalf("Unix expires_at decoded incorrectly: %s", authorized.ExpiresAt)
	}
	if !reflect.DeepEqual(authorized.Policy, expectedBillingWirePolicy()) {
		t.Fatalf("policy wire mismatch:\n got=%#v\nwant=%#v", authorized.Policy, expectedBillingWirePolicy())
	}
	if !reflect.DeepEqual(authorized.Execution, testExecutionSnapshot(3)) {
		t.Fatalf("execution wire mismatch:\n got=%#v\nwant=%#v", authorized.Execution, testExecutionSnapshot(3))
	}
	if err := authorized.Validate(request, time.Unix(billingWireExpiresAt-1, 0)); err != nil {
		t.Fatalf("complete billing authorization did not validate: %v", err)
	}
	if err := authorized.Validate(request, time.Unix(billingWireExpiresAt, 0)); err == nil {
		t.Fatal("authorization must expire at the exact Unix second boundary")
	}
	var wire map[string]any
	if err := json.Unmarshal(stub.body, &wire); err != nil {
		t.Fatal(err)
	}
	wantRef := map[string]any{"track": "v3", "param_version": float64(7), "contract_version": float64(contracts.ContractVersionV3)}
	wantEnvelope := map[string]any{"signed": "envelope"}
	if wire["source_ip"] != "192.0.2.1" || wire["client_version"] != "3.0.0" || wire["purpose"] != "create_job" ||
		wire["template_id"] != "template-1" || wire["template_version"] != float64(3) ||
		wire["resolution"] != "768P" || wire["duration_seconds"] != float64(8) || wire["ratio"] != "16:9" ||
		!reflect.DeepEqual(wire["signed_envelope"], wantEnvelope) || !reflect.DeepEqual(wire["config_ref"], wantRef) {
		t.Fatalf("authorization invocation changed identity fields: %#v", wire)
	}
	secretPayload := mutateBillingWireFixture(t, func(payload map[string]any) {
		payload["upstream_token"] = "canary-upstream-secret"
	})
	stub.output = &lambda.InvokeOutput{Payload: secretPayload}
	if _, err := authorizer.AuthorizeGeneration(context.Background(), request); err == nil {
		t.Fatal("authorization response containing a secret field was accepted")
	} else if strings.Contains(err.Error(), "canary-upstream-secret") {
		t.Fatalf("authorization error leaked the secret value: %v", err)
	}
	functionError := "Unhandled"
	stub.output = &lambda.InvokeOutput{Payload: valid, FunctionError: &functionError}
	if _, err := authorizer.AuthorizeGeneration(context.Background(), request); err == nil {
		t.Fatal("Lambda authorization failure was not fail-closed")
	}
}

func TestLambdaAuthorizerImageUploadRequiresNoProviderExecution(t *testing.T) {
	request := billingWireRequest()
	request.Purpose = AuthorizationImageUpload
	request.TemplateID = ""
	request.TemplateVersion = 0
	request.Resolution = ""
	request.DurationSeconds = 0
	request.Ratio = ""
	payload := mutateBillingWireFixture(t, func(payload map[string]any) { delete(payload, "execution_snapshot") })
	stub := &invokeStub{output: &lambda.InvokeOutput{Payload: payload}}
	authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
	if err != nil {
		t.Fatal(err)
	}
	authorized, err := authorizer.AuthorizeGeneration(context.Background(), request)
	if err != nil || authorized.Execution != (contracts.ExecutionSnapshot{}) {
		t.Fatalf("image upload authorization = %#v, %v", authorized, err)
	}
	if err := authorized.Validate(request, time.Unix(billingWireExpiresAt-1, 0)); err != nil {
		t.Fatalf("image upload authorization did not validate: %v", err)
	}
	var wire map[string]any
	if err := json.Unmarshal(stub.body, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["purpose"] != "image_upload" || wire["template_id"] != "" || wire["template_version"] != float64(0) {
		t.Fatalf("image upload invocation leaked template selection: %#v", wire)
	}
	if _, present := wire["resolution"]; present {
		t.Fatalf("image upload invocation leaked generation resolution: %#v", wire)
	}
	if _, present := wire["duration_seconds"]; present {
		t.Fatalf("image upload invocation leaked generation duration: %#v", wire)
	}
	if _, present := wire["ratio"]; present {
		t.Fatalf("image upload invocation leaked generation ratio: %#v", wire)
	}
	request.DevelopmentTemplate = &contracts.TextTemplate{}
	if _, err := authorizer.AuthorizeGeneration(context.Background(), request); err == nil {
		t.Fatal("image upload authorization containing a development template was accepted")
	}
	request.DevelopmentTemplate = nil
	stub.output = &lambda.InvokeOutput{Payload: readBillingWireFixture(t)}
	if _, err := authorizer.AuthorizeGeneration(context.Background(), request); err == nil {
		t.Fatal("image upload authorization containing provider execution was accepted")
	}
}

func TestLambdaAuthorizerDevelopmentTemplateFullRoundTrip(t *testing.T) {
	development := contracts.TextTemplate{
		ID: "template-1", Version: 3, Name: "开发模板全文",
		VisualRequirement: "开发画面需求全文", CameraRequirement: "开发运镜需求全文", DialogueText: "开发台词全文",
	}
	developmentWire := func() map[string]any {
		return map[string]any{
			"id": development.ID, "version": development.Version, "name": development.Name,
			"visual_requirement": development.VisualRequirement,
			"camera_requirement": development.CameraRequirement,
			"dialogue_text":      development.DialogueText,
		}
	}
	request := billingWireRequest()
	request.DevelopmentTemplate = &development
	stub := &invokeStub{output: &lambda.InvokeOutput{Payload: mutateBillingWireFixture(t, func(payload map[string]any) {
		payload["execution_snapshot"].(map[string]any)["template"] = developmentWire()
	})}}
	authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
	if err != nil {
		t.Fatal(err)
	}
	authorized, err := authorizer.AuthorizeGeneration(context.Background(), request)
	if err != nil || authorized.Execution.Template != development {
		t.Fatalf("Lambda 开发模板全文往返失败: got=%+v err=%v", authorized.Execution.Template, err)
	}
	var forwarded AuthorizationRequest
	if err := json.Unmarshal(stub.body, &forwarded); err != nil {
		t.Fatal(err)
	}
	if forwarded.DevelopmentTemplate == nil || *forwarded.DevelopmentTemplate != development {
		t.Fatalf("Lambda 调用未透传开发模板全文: %+v", forwarded.DevelopmentTemplate)
	}

	for _, field := range []string{"name", "visual_requirement", "camera_requirement", "dialogue_text"} {
		t.Run(field, func(t *testing.T) {
			stub.output = &lambda.InvokeOutput{Payload: mutateBillingWireFixture(t, func(payload map[string]any) {
				template := developmentWire()
				template[field] = "被篡改的模板正文"
				payload["execution_snapshot"].(map[string]any)["template"] = template
			})}
			if _, err := authorizer.AuthorizeGeneration(context.Background(), request); err == nil {
				t.Fatalf("Lambda 返回的开发模板字段 %s 与请求不一致仍被接受", field)
			}
		})
	}
}

func TestLambdaAuthorizerRejectsUnknownFieldsAtEveryLevel(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"root", func(payload map[string]any) { payload["unexpected"] = true }},
		{"config ref", func(payload map[string]any) {
			payload["config_ref"].(map[string]any)["unexpected"] = true
		}},
		{"policy", func(payload map[string]any) {
			payload["server_policy_snapshot"].(map[string]any)["unexpected"] = true
		}},
		{"execution", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["unexpected"] = true
		}},
		{"execution template", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["template"].(map[string]any)["unexpected"] = true
		}},
		{"execution provider", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["deepseek"].(map[string]any)["unexpected"] = true
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stub := &invokeStub{output: &lambda.InvokeOutput{Payload: mutateBillingWireFixture(t, test.mutate)}}
			authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := authorizer.AuthorizeGeneration(context.Background(), billingWireRequest()); err == nil {
				t.Fatal("authorization response with an unknown field was accepted")
			}
		})
	}
}

func TestLambdaAuthorizerNilInvokeOutputFailsClosed(t *testing.T) {
	stub := &invokeStub{}
	authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := authorizer.AuthorizeGeneration(context.Background(), billingWireRequest()); err == nil {
		t.Fatal("nil Lambda output was accepted")
	}
}

func TestLambdaAuthorizerRequiresOKAndUnixSecondExpiry(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"ok false", func(payload map[string]any) { payload["ok"] = false }},
		{"ok missing", func(payload map[string]any) { delete(payload, "ok") }},
		{"principal missing", func(payload map[string]any) { delete(payload, "principal") }},
		{"config ref missing", func(payload map[string]any) { delete(payload, "config_ref") }},
		{"policy missing", func(payload map[string]any) { delete(payload, "server_policy_snapshot") }},
		{"execution missing", func(payload map[string]any) { delete(payload, "execution_snapshot") }},
		{"config track missing", func(payload map[string]any) {
			delete(payload["config_ref"].(map[string]any), "track")
		}},
		{"config param version missing", func(payload map[string]any) {
			delete(payload["config_ref"].(map[string]any), "param_version")
		}},
		{"config contract version missing", func(payload map[string]any) {
			delete(payload["config_ref"].(map[string]any), "contract_version")
		}},
		{"config param version mismatch", func(payload map[string]any) {
			payload["config_ref"].(map[string]any)["param_version"] = 8
		}},
		{"RFC3339 expiry", func(payload map[string]any) { payload["expires_at"] = "2026-01-01T01:00:00Z" }},
		{"fractional expiry", func(payload map[string]any) { payload["expires_at"] = 1767229200.5 }},
		{"expiry missing", func(payload map[string]any) { delete(payload, "expires_at") }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload := mutateBillingWireFixture(t, test.mutate)
			stub := &invokeStub{output: &lambda.InvokeOutput{Payload: payload}}
			authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := authorizer.AuthorizeGeneration(context.Background(), billingWireRequest()); err == nil {
				t.Fatal("invalid billing wire response was accepted")
			}
		})
	}

	denial := []byte(`{"ok":false,"code":"CONFIG_STALE","message":"canary-upstream-secret"}`)
	stub := &invokeStub{output: &lambda.InvokeOutput{Payload: denial}}
	authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
	if err != nil {
		t.Fatal(err)
	}
	_, err = authorizer.AuthorizeGeneration(context.Background(), billingWireRequest())
	if err == nil {
		t.Fatal("billing business denial was accepted as authorization")
	}
	normalized := contracts.NormalizeError(err)
	if normalized.Code != contracts.CodeConfigStale || normalized.Retryable {
		t.Fatalf("billing stale denial was not preserved as a bounded refresh signal: %+v", normalized)
	}
	if strings.Contains(err.Error(), "canary-upstream-secret") {
		t.Fatalf("billing denial message leaked through authorization: %v", err)
	}
}

func TestLambdaAuthorizerRequiresValidMatchingExecutionSnapshot(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"template id mismatch", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["template"].(map[string]any)["id"] = "template-2"
		}},
		{"template version mismatch", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["template"].(map[string]any)["version"] = 2
		}},
		{"deepseek url missing", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["deepseek"].(map[string]any)["url"] = ""
		}},
		{"deepseek model mismatch", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["deepseek"].(map[string]any)["model"] = "other"
		}},
		{"deepseek arn missing", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["deepseek"].(map[string]any)["secret_arn"] = ""
		}},
		{"minimax url missing", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["minimax"].(map[string]any)["url"] = ""
		}},
		{"minimax model mismatch", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["minimax"].(map[string]any)["model"] = "other"
		}},
		{"minimax arn missing", func(payload map[string]any) {
			payload["execution_snapshot"].(map[string]any)["minimax"].(map[string]any)["secret_arn"] = ""
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stub := &invokeStub{output: &lambda.InvokeOutput{Payload: mutateBillingWireFixture(t, test.mutate)}}
			authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := authorizer.AuthorizeGeneration(context.Background(), billingWireRequest()); err == nil {
				t.Fatal("invalid or mismatched execution snapshot was accepted")
			}
		})
	}
}

func TestLambdaAuthorizerRejectsEveryIncompletePolicyField(t *testing.T) {
	for _, field := range []string{
		"provider", "allowed_artifact_kinds", "max_jobs_per_principal", "quota_units",
		"max_active_quota_units", "max_input_bytes", "max_output_duration_ms", "max_width",
		"max_height", "max_fps", "max_artifacts", "max_artifact_bytes", "max_refinement_attempts",
		"refine_lease_ms", "max_submit_attempts", "submit_lease_ms", "poll_initial_ms", "poll_max_ms", "poll_lease_ms", "max_polls",
		"artifact_retention_seconds",
	} {
		t.Run(field, func(t *testing.T) {
			payload := mutateBillingWireFixture(t, func(payload map[string]any) {
				policy := payload["server_policy_snapshot"].(map[string]any)
				delete(policy, field)
			})
			stub := &invokeStub{output: &lambda.InvokeOutput{Payload: payload}}
			authorizer, err := NewLambdaAuthorizer(stub, "generation_auth")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := authorizer.AuthorizeGeneration(context.Background(), billingWireRequest()); err == nil {
				t.Fatalf("policy missing %s was accepted", field)
			}
		})
	}
}

func expectedBillingWirePolicy() contracts.PolicySnapshot {
	return contracts.PolicySnapshot{
		Provider: "minimax-h3", AllowedArtifactKinds: []contracts.ArtifactKind{contracts.ArtifactVideo},
		MaxJobsPerPrincipal: 2, QuotaUnits: 1, MaxActiveQuotaUnits: 2, MaxInputBytes: 15728640,
		MaxOutputDurationMS: 3600000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
		MaxArtifacts: 4, MaxArtifactBytes: 1073741824, MaxRefinementAttempts: 3, RefineLeaseMS: 30000,
		MaxSubmitAttempts: 3, SubmitLeaseMS: 30000, PollInitialMS: 5000, PollMaxMS: 5000, PollLeaseMS: 30000,
		MaxPolls: 720, ArtifactRetentionSeconds: 604800,
	}
}

func testPolicyConfigRef() contracts.ConfigRef {
	return contracts.ConfigRef{Track: "v3", ParamVersion: 7, ContractVersion: contracts.ContractVersionV3}
}
