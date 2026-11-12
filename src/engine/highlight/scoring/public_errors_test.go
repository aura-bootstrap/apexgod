package scoring

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestLegacyErrorCodesAndMessagesRemainUnchanged(t *testing.T) {
	for _, test := range []struct {
		kind ErrorKind
		code string
	}{
		{kind: ErrorKindConfig, code: CodeConfigInvalid},
		{kind: ErrorKindRequest, code: CodeRequestInvalid},
		{kind: ErrorKindUnauthorized, code: CodeUnauthorized},
		{kind: ErrorKindQuota, code: CodeQuotaExceeded},
		{kind: ErrorKindTimeout, code: CodeProviderTimeout},
		{kind: ErrorKindCanceled, code: CodeCanceled},
		{kind: ErrorKindProtocol, code: CodeResponseInvalid},
		{kind: ErrorKindJSON, code: CodeResponseInvalid},
		{kind: ErrorKindTransport, code: CodeProviderUnavailable},
		{kind: ErrorKindHTTP, code: CodeProviderUnavailable},
	} {
		err := NewStableError(test.kind, "legacy diagnostic")
		if err.Code != test.code {
			t.Fatalf("kind %q code = %q, want %q", test.kind, err.Code, test.code)
		}
		expected := test.code + " (" + string(test.kind) + "): legacy diagnostic"
		if err.Error() != expected || err.Message() != "legacy diagnostic" {
			t.Fatalf("kind %q legacy text changed: %q", test.kind, err.Error())
		}
	}
	withStatus := newError(ErrorKindUnauthorized, 401, "", "provider returned a non-success status", nil)
	const expectedStatus = "HIGHLIGHT_UNAUTHORIZED (unauthorized, status 401): provider returned a non-success status"
	if withStatus.Error() != expectedStatus {
		t.Fatalf("legacy status message changed: %q", withStatus.Error())
	}
}

func TestPublicAudioTextErrorClassifications(t *testing.T) {
	for _, test := range []struct {
		kind ErrorKind
		code string
	}{
		{kind: ErrorKindAudioAnalysis, code: CodeAudioAnalysisFailed},
		{kind: ErrorKindTranscript, code: CodeTranscriptFailed},
		{kind: ErrorKindLocalModelConfig, code: CodeLocalModelConfigInvalid},
		{kind: ErrorKindLocalEndpoint, code: CodeLocalEndpointRejected},
		{kind: ErrorKindLocalSecret, code: CodeLocalSecretUnavailable},
		{kind: ErrorKindLocalModel, code: CodeLocalModelUnavailable},
		{kind: ErrorKindAudioFeatures, code: CodeAudioFeaturesInvalid},
		{kind: ErrorKindAnalysisChain, code: CodeAnalysisChainInvalid},
		{kind: ErrorKindAmbiguousExecution, code: CodeAmbiguousExecution},
		{kind: ErrorKindLocalVision, code: CodeLocalVisionFailed},
	} {
		err := NewStableError(test.kind, "safe diagnostic")
		if err.Code != test.code || err.Message() != "safe diagnostic" {
			t.Fatalf("kind %q produced unsafe or unstable error: %#v", test.kind, err)
		}
		data, marshalErr := json.Marshal(err)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if strings.Contains(string(data), "safe diagnostic") || strings.Contains(string(data), "message") {
			t.Fatalf("internal diagnostic unexpectedly serialized: %s", data)
		}
	}
}

func TestSharedErrorContractMatchesGoStableCodes(t *testing.T) {
	data, err := os.ReadFile("../../../testdata/highlight_error_contract.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Version int `json:"version"`
		Cases   []struct {
			Code         string `json:"code"`
			GoKind       string `json:"go_kind"`
			Category     string `json:"category"`
			UserMessage  string `json:"user_message"`
			DevMessage   string `json:"dev_message"`
			AdminMessage string `json:"admin_message"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Version != 1 || len(fixture.Cases) == 0 {
		t.Fatalf("invalid shared error fixture: version=%d cases=%d", fixture.Version, len(fixture.Cases))
	}
	seen := make(map[string]bool, len(fixture.Cases))
	for _, test := range fixture.Cases {
		if seen[test.Code] || test.GoKind == "" || test.Category == "" || test.UserMessage == "" || test.DevMessage == "" || test.AdminMessage == "" {
			t.Fatalf("incomplete shared error fixture entry: %+v", test)
		}
		seen[test.Code] = true
		stable := NewStableError(ErrorKind(test.GoKind), "sensitive provider detail")
		if stable.Code != test.Code {
			t.Fatalf("kind %q code=%q want %q", test.GoKind, stable.Code, test.Code)
		}
		encoded, marshalErr := json.Marshal(stable)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if strings.Contains(string(encoded), "sensitive provider detail") {
			t.Fatalf("internal detail entered public error JSON: %s", encoded)
		}
	}
}

func TestNewPublicErrorsRetainSecretRedaction(t *testing.T) {
	const apiKey = "sk-local-test-secret"
	err := newError(ErrorKindLocalSecret, 0, apiKey, "local api_key="+apiKey+" is unavailable", nil)
	for _, output := range []string{err.Error(), err.Message()} {
		if strings.Contains(output, apiKey) || !strings.Contains(output, "[REDACTED]") {
			t.Fatalf("secret redaction failed: %q", output)
		}
	}
	if err.Code != CodeLocalSecretUnavailable {
		t.Fatalf("wrong local secret code: %s", err.Code)
	}
}
