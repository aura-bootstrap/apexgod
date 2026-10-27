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
		ConfigRef: testPolicyConfigRef(), ClientVersion: "3.0.0",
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
	wantRef := map[string]any{"track": "v3", "param_version": float64(7), "contract_version": float64(1)}
	wantEnvelope := map[string]any{"signed": "envelope"}
	if wire["source_ip"] != "192.0.2.1" || wire["client_version"] != "3.0.0" ||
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

func TestLambdaAuthorizerRejectsEveryIncompletePolicyField(t *testing.T) {
	for _, field := range []string{
		"provider", "allowed_artifact_kinds", "max_jobs_per_principal", "quota_units",
		"max_active_quota_units", "max_input_bytes", "max_materials",
		"max_source_duration_ms", "max_plan_segments", "max_output_duration_ms", "max_width",
		"max_height", "max_fps", "max_artifacts", "max_artifact_bytes", "max_submit_attempts",
		"submit_lease_ms", "poll_initial_ms", "poll_max_ms", "poll_lease_ms", "max_polls",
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
		MaxJobsPerPrincipal: 2, QuotaUnits: 1, MaxActiveQuotaUnits: 2, MaxInputBytes: 1048576,
		MaxMaterials: 8, MaxSourceDurationMS: 7200000, MaxPlanSegments: 256,
		MaxOutputDurationMS: 3600000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
		MaxArtifacts: 4, MaxArtifactBytes: 1073741824, MaxSubmitAttempts: 3,
		SubmitLeaseMS: 30000, PollInitialMS: 5000, PollMaxMS: 5000, PollLeaseMS: 30000,
		MaxPolls: 720, ArtifactRetentionSeconds: 604800,
	}
}

func testPolicyConfigRef() contracts.ConfigRef {
	return contracts.ConfigRef{Track: "v3", ParamVersion: 7, ContractVersion: 1}
}
