package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
)

type AuthorizationPurpose string

const (
	AuthorizationCreateJob   AuthorizationPurpose = "create_job"
	AuthorizationImageUpload AuthorizationPurpose = "image_upload"
)

type AuthorizationRequest struct {
	SignedEnvelope      json.RawMessage         `json:"signed_envelope"`
	SourceIP            string                  `json:"source_ip"`
	ConfigRef           contracts.ConfigRef     `json:"config_ref"`
	ClientVersion       string                  `json:"client_version"`
	Purpose             AuthorizationPurpose    `json:"purpose"`
	TemplateID          string                  `json:"template_id"`
	TemplateVersion     int64                   `json:"template_version"`
	Resolution          string                  `json:"resolution,omitempty"`
	DurationSeconds     int                     `json:"duration_seconds,omitempty"`
	Ratio               string                  `json:"ratio,omitempty"`
	DevelopmentTemplate *contracts.TextTemplate `json:"development_template,omitempty"`
}

// AuthorizationResult is the normalized in-process result. The Lambda wire
// representation is deliberately separate because expires_at is a Unix second
// integer, not time.Time's RFC3339 JSON string.
type AuthorizationResult struct {
	Principal string                      `json:"principal"`
	ConfigRef contracts.ConfigRef         `json:"config_ref"`
	Policy    contracts.PolicySnapshot    `json:"server_policy_snapshot"`
	Execution contracts.ExecutionSnapshot `json:"execution_snapshot"`
	ExpiresAt time.Time                   `json:"expires_at"`
}

// authorizationResponseWire freezes the billing generation_auth response.
// Success requires ok=true and all success fields. code/message are accepted
// only so billing's typed business-denial response remains strict-decodable.
type authorizationResponseWire struct {
	OK        bool                         `json:"ok"`
	Code      string                       `json:"code,omitempty"`
	Message   string                       `json:"message,omitempty"`
	Principal string                       `json:"principal,omitempty"`
	ConfigRef *contracts.ConfigRef         `json:"config_ref,omitempty"`
	Policy    *contracts.PolicySnapshot    `json:"server_policy_snapshot,omitempty"`
	Execution *contracts.ExecutionSnapshot `json:"execution_snapshot,omitempty"`
	ExpiresAt *int64                       `json:"expires_at,omitempty"`
}

// Authorizer is called only for new image uploads and jobs. Existing job access
// uses the independent job bearer token and never calls this interface.
type Authorizer interface {
	AuthorizeGeneration(context.Context, AuthorizationRequest) (AuthorizationResult, error)
}

type LambdaInvokeAPI interface {
	Invoke(context.Context, *lambda.InvokeInput, ...func(*lambda.Options)) (*lambda.InvokeOutput, error)
}

type LambdaAuthorizer struct {
	client       LambdaInvokeAPI
	functionName string
}

func NewLambdaAuthorizer(client LambdaInvokeAPI, functionName string) (*LambdaAuthorizer, error) {
	if client == nil || functionName == "" {
		return nil, errors.New("Lambda client and generation_auth function are required")
	}
	return &LambdaAuthorizer{client: client, functionName: functionName}, nil
}

func (a *LambdaAuthorizer) AuthorizeGeneration(ctx context.Context, request AuthorizationRequest) (AuthorizationResult, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return AuthorizationResult{}, err
	}
	output, err := a.client.Invoke(ctx, &lambda.InvokeInput{
		FunctionName: aws.String(a.functionName), Payload: payload,
	})
	if err != nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization service unavailable", Retryable: true, Cause: err}
	}
	if output == nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization service returned no response"}
	}
	if output.FunctionError != nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization service rejected invocation", Retryable: true}
	}
	decoder := json.NewDecoder(bytes.NewReader(output.Payload))
	decoder.DisallowUnknownFields()
	var wire authorizationResponseWire
	if err := decoder.Decode(&wire); err != nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization response is invalid", Cause: err}
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization response has trailing data"}
	}
	if !wire.OK || wire.Principal == "" {
		code := contracts.CodeForbidden
		message := "generation was not authorized"
		if !wire.OK && wire.Code == string(contracts.CodeConfigStale) {
			code = contracts.CodeConfigStale
			message = "generation config is stale"
		}
		return AuthorizationResult{}, &contracts.Error{Code: code, Message: message}
	}
	if wire.Code != "" || wire.Message != "" || wire.ConfigRef == nil || wire.Policy == nil || wire.ExpiresAt == nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization response is missing required success fields"}
	}
	result := AuthorizationResult{
		Principal: wire.Principal, ConfigRef: *wire.ConfigRef, Policy: *wire.Policy,
		ExpiresAt: time.Unix(*wire.ExpiresAt, 0).UTC(),
	}
	if wire.Execution != nil {
		result.Execution = *wire.Execution
	}
	if result.ConfigRef != request.ConfigRef {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeForbidden, Message: "authorization config reference mismatch"}
	}
	if err := result.ConfigRef.Validate(); err != nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeForbidden, Message: "authorization config reference is invalid", Cause: err}
	}
	if err := result.Policy.Validate(); err != nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization policy is invalid", Cause: err}
	}
	if err := validateAuthorizationPurpose(result.Execution, request); err != nil {
		return AuthorizationResult{}, &contracts.Error{Code: contracts.CodeAuthorizationFailed, Message: "authorization execution snapshot is invalid", Cause: err}
	}
	return result, nil
}

func validateExecutionTemplate(execution contracts.ExecutionSnapshot, request AuthorizationRequest) error {
	if execution.Template.ID != request.TemplateID || execution.Template.Version != request.TemplateVersion {
		return errors.New("authorization template mismatch")
	}
	if request.DevelopmentTemplate != nil && execution.Template != *request.DevelopmentTemplate {
		return errors.New("authorization development template mismatch")
	}
	return execution.Validate()
}

func validGenerationResolution(value string) bool {
	switch value {
	case "480p", "768P", "1080p", "2K":
		return true
	default:
		return false
	}
}

func validGenerationRatio(value string) bool {
	switch value {
	case "adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16":
		return true
	default:
		return false
	}
}

func validateAuthorizationPurpose(execution contracts.ExecutionSnapshot, request AuthorizationRequest) error {
	switch request.Purpose {
	case AuthorizationCreateJob:
		if !validGenerationResolution(request.Resolution) || request.DurationSeconds < 4 || request.DurationSeconds > 30 ||
			!validGenerationRatio(request.Ratio) {
			return errors.New("create job authorization requires valid generation settings")
		}
		return validateExecutionTemplate(execution, request)
	case AuthorizationImageUpload:
		if request.TemplateID != "" || request.TemplateVersion != 0 || request.DevelopmentTemplate != nil {
			return errors.New("image upload authorization cannot select a template")
		}
		if request.Resolution != "" || request.DurationSeconds != 0 || request.Ratio != "" {
			return errors.New("image upload authorization cannot contain generation settings")
		}
		if execution != (contracts.ExecutionSnapshot{}) {
			return errors.New("image upload authorization cannot contain provider execution")
		}
		return nil
	default:
		return errors.New("authorization purpose is invalid")
	}
}

func (r AuthorizationResult) Validate(request AuthorizationRequest, now time.Time) error {
	if r.Principal == "" || len(r.Principal) > 512 || r.ConfigRef != request.ConfigRef {
		return fmt.Errorf("authorization principal/config mismatch")
	}
	if err := r.ConfigRef.Validate(); err != nil {
		return err
	}
	if !r.ExpiresAt.After(now) {
		return errors.New("authorization is expired")
	}
	if err := r.Policy.Validate(); err != nil {
		return err
	}
	return validateAuthorizationPurpose(r.Execution, request)
}
