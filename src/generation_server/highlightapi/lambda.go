package highlightapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
)

func (s *Server) HandleLambda(ctx context.Context, event events.LambdaFunctionURLRequest) (events.LambdaFunctionURLResponse, error) {
	body := []byte(event.Body)
	if event.IsBase64Encoded {
		decoded, err := base64.StdEncoding.DecodeString(event.Body)
		if err != nil {
			return events.LambdaFunctionURLResponse{StatusCode: http.StatusBadRequest, Body: `{"error":{"code":"HIGHLIGHT_INVALID_REQUEST","message":"invalid base64 body"}}`}, nil
		}
		body = decoded
	}
	path := event.RawPath
	if path == "" {
		path = event.RequestContext.HTTP.Path
	}
	if path == "" {
		path = "/"
	}
	target := path
	if event.RawQueryString != "" {
		target += "?" + event.RawQueryString
	}
	request, err := http.NewRequestWithContext(ctx, event.RequestContext.HTTP.Method, target, bytes.NewReader(body))
	if err != nil {
		return events.LambdaFunctionURLResponse{}, err
	}
	for name, value := range event.Headers {
		request.Header.Set(name, value)
	}
	request.RemoteAddr = event.RequestContext.HTTP.SourceIP + ":0"
	recorder := httptest.NewRecorder()
	s.ServeHTTP(recorder, request)
	result := recorder.Result()
	headers := make(map[string]string, len(result.Header))
	for name, values := range result.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ",")
	}
	return events.LambdaFunctionURLResponse{StatusCode: result.StatusCode, Headers: headers, Body: recorder.Body.String()}, nil
}

type LambdaInvokeAPI interface {
	Invoke(context.Context, *lambda.InvokeInput, ...func(*lambda.Options)) (*lambda.InvokeOutput, error)
}

type LambdaAuthorizer struct {
	client       LambdaInvokeAPI
	functionName string
}

func NewLambdaAuthorizer(client LambdaInvokeAPI, functionName string) (*LambdaAuthorizer, error) {
	if client == nil || strings.TrimSpace(functionName) == "" {
		return nil, errors.New("highlight Lambda client and authorizer function are required")
	}
	return &LambdaAuthorizer{client: client, functionName: functionName}, nil
}

type executionSnapshotWire struct {
	Config          PublicConfig `json:"config"`
	ConfigRef       ConfigRef    `json:"config_ref"`
	SecretARN       string       `json:"secret_arn"`
	SecretVersionID string       `json:"secret_version_id"`
}

type authorizationWire struct {
	PolicyRef  *domain.ExportPolicyRef `json:"policy_ref,omitempty"`
	Policy     *domain.ExportPolicy    `json:"policy,omitempty"`
	OK         bool                    `json:"ok"`
	Code       string                  `json:"code,omitempty"`
	Message    string                  `json:"message,omitempty"`
	Principal  string                  `json:"principal,omitempty"`
	DeviceID   string                  `json:"device_id,omitempty"`
	ConfigRef  *ConfigRef              `json:"config_ref,omitempty"`
	Config     *PublicConfig           `json:"config,omitempty"`
	Execution  *executionSnapshotWire  `json:"execution_snapshot,omitempty"`
	ExpiresAt  *int64                  `json:"expires_at,omitempty"`
	Idempotent bool                    `json:"idempotent,omitempty"`
}

func (a *LambdaAuthorizer) RecordHighlightUsage(ctx context.Context, request AuthorizationRequest, usage Usage) error {
	request.Usage = &usage
	_, err := a.AuthorizeHighlight(ctx, request)
	return err
}

func (a *LambdaAuthorizer) AuthorizeHighlight(ctx context.Context, request AuthorizationRequest) (Authorization, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return Authorization{}, &Error{Code: CodeInvalidRequest, Message: "cannot encode highlight authorization", Status: http.StatusBadRequest}
	}
	output, err := a.client.Invoke(ctx, &lambda.InvokeInput{FunctionName: aws.String(a.functionName), Payload: payload})
	if err != nil {
		return Authorization{}, &Error{Code: CodeTemporarilyUnavailable, Message: "highlight authorization unavailable", Status: http.StatusServiceUnavailable, Retryable: true}
	}
	if output == nil || output.FunctionError != nil {
		return Authorization{}, &Error{Code: CodeUnauthorized, Message: "highlight authorization rejected", Status: http.StatusForbidden}
	}
	decoder := json.NewDecoder(bytes.NewReader(output.Payload))
	decoder.DisallowUnknownFields()
	var wire authorizationWire
	if err := decoder.Decode(&wire); err != nil {
		return Authorization{}, &Error{Code: CodeTemporarilyUnavailable, Message: "highlight authorization response is invalid", Status: http.StatusServiceUnavailable}
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return Authorization{}, &Error{Code: CodeTemporarilyUnavailable, Message: "highlight authorization response has trailing data", Status: http.StatusServiceUnavailable}
	}
	if !wire.OK {
		code := ErrorCode(wire.Code)
		switch code {
		case CodeExportPolicyMissing, CodeExportPolicyChanged, CodeQuotaExceeded, CodeConfigNotFound, CodeConfigChanged, CodeRateLimited, CodeTemporarilyUnavailable, CodeUnauthorized, CodeForbidden:
		default:
			code = CodeForbidden
		}
		status := http.StatusForbidden
		if code == CodeExportPolicyMissing {
			status = http.StatusServiceUnavailable
		}
		if code == CodeExportPolicyChanged {
			status = http.StatusConflict
		}
		return Authorization{}, &Error{Code: code, Message: safeErrorMessage(code), Status: status}
	}
	if request.Purpose == PurposePolicyResolve {
		if wire.Principal == "" || wire.Policy == nil || wire.PolicyRef == nil || wire.ExpiresAt == nil || wire.Execution != nil || wire.ConfigRef != nil || wire.Config != nil {
			return Authorization{}, &Error{Code: CodeExportPolicyMissing, Message: safeErrorMessage(CodeExportPolicyMissing), Status: http.StatusServiceUnavailable}
		}
		result := ExportPolicyResolveResponse{Policy: *wire.Policy, PolicyRef: *wire.PolicyRef}
		if result.Validate() != nil {
			return Authorization{}, &Error{Code: CodeExportPolicyChanged, Message: safeErrorMessage(CodeExportPolicyChanged), Status: http.StatusConflict}
		}
		return Authorization{Principal: wire.Principal, Policy: wire.Policy, PolicyRef: wire.PolicyRef, ExpiresAt: time.Unix(*wire.ExpiresAt, 0).UTC()}, nil
	}
	if wire.Principal == "" || wire.ConfigRef == nil || wire.Config == nil || wire.Execution == nil || wire.ExpiresAt == nil {
		return Authorization{}, &Error{Code: CodeTemporarilyUnavailable, Message: "highlight authorization response is incomplete", Status: http.StatusServiceUnavailable}
	}
	execution := wire.Execution
	if *wire.ConfigRef != execution.ConfigRef || *wire.Config != execution.Config {
		return Authorization{}, &Error{Code: CodeConfigChanged, Message: "highlight authorization snapshot is inconsistent", Status: http.StatusConflict}
	}
	return Authorization{
		Principal: wire.Principal, ConfigRef: execution.ConfigRef, Config: execution.Config,
		SecretARN: execution.SecretARN, SecretVersionID: execution.SecretVersionID,
		ExpiresAt: time.Unix(*wire.ExpiresAt, 0).UTC(),
	}, nil
}
