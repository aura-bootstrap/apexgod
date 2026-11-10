package highlightapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"fengshen-slicer/generation_server/highlight/domain"
)

const (
	CodeExportPolicyMissing ErrorCode = "highlight_export_policy_missing"
	CodeExportPolicyChanged ErrorCode = "highlight_export_policy_changed"
)

type ExportPolicyResolveRequest struct {
	SignedEnvelope json.RawMessage         `json:"signed_envelope"`
	TaskID         string                  `json:"task_id"`
	ClientVersion  string                  `json:"client_version"`
	PolicyRef      *domain.ExportPolicyRef `json:"policy_ref,omitempty"`
}
type ExportPolicyResolveResponse struct {
	PolicyRef domain.ExportPolicyRef `json:"policy_ref"`
	Policy    domain.ExportPolicy    `json:"policy"`
}

func (r ExportPolicyResolveResponse) Validate() error {
	_, hash, err := domain.CanonicalExportPolicy(r.Policy)
	if err != nil || r.PolicyRef.Validate() != nil || hash != r.PolicyRef.SHA256 {
		return errors.New("highlight_export_policy_changed")
	}
	return nil
}
func (s *Server) resolveExportPolicy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, &Error{Code: CodeInvalidRequest, Message: "method not allowed", Status: http.StatusMethodNotAllowed})
		return
	}
	var input ExportPolicyResolveRequest
	if decodeOne(http.MaxBytesReader(w, r.Body, MaxBodyBytes), &input) != nil || !validIdentifier(input.TaskID) || !validClientVersion(input.ClientVersion) || !validEnvelope(input.SignedEnvelope) || input.PolicyRef != nil && input.PolicyRef.Validate() != nil {
		s.writeError(w, &Error{Code: CodeInvalidRequest, Message: "invalid export policy resolve request", Status: http.StatusBadRequest})
		return
	}
	auth, err := s.authorizer.AuthorizeHighlight(r.Context(), AuthorizationRequest{Purpose: PurposePolicyResolve, SignedEnvelope: input.SignedEnvelope, SourceIP: sourceIP(r), TaskID: input.TaskID})
	if err != nil {
		s.writeAuthorizationError(w, err)
		return
	}
	if strings.TrimSpace(auth.Principal) == "" || !auth.ExpiresAt.After(s.now()) || auth.Policy == nil || auth.PolicyRef == nil {
		s.writeError(w, &Error{Code: CodeExportPolicyMissing, Message: safeErrorMessage(CodeExportPolicyMissing), Status: http.StatusServiceUnavailable})
		return
	}
	result := ExportPolicyResolveResponse{Policy: *auth.Policy, PolicyRef: *auth.PolicyRef}
	if result.Validate() != nil {
		s.writeError(w, &Error{Code: CodeExportPolicyChanged, Message: safeErrorMessage(CodeExportPolicyChanged), Status: http.StatusBadGateway})
		return
	}
	if input.PolicyRef != nil && *input.PolicyRef != result.PolicyRef {
		s.writeError(w, &Error{Code: CodeExportPolicyChanged, Message: safeErrorMessage(CodeExportPolicyChanged), Status: http.StatusConflict})
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}

// ResolveExportPolicy reads the current published policy without cloud credentials.
// It deliberately performs one request; callers explicitly retry with a fresh envelope.
func (c *Client) ResolveExportPolicy(ctx context.Context, taskID, clientVersion string, ref *domain.ExportPolicyRef, factory EnvelopeFactory) (ExportPolicyResolveResponse, error) {
	var result ExportPolicyResolveResponse
	if err := c.validate(); err != nil {
		return result, err
	}
	if factory == nil || !validIdentifier(taskID) || !validClientVersion(clientVersion) || ref != nil && ref.Validate() != nil {
		return result, &Error{Code: CodeInvalidRequest, Message: "invalid export policy resolve request", Status: http.StatusBadRequest}
	}
	envelope, err := factory(ctx)
	if err != nil {
		return result, err
	}
	if !validEnvelope(envelope) {
		return result, &Error{Code: CodeInvalidRequest, Message: "invalid export policy envelope", Status: http.StatusBadRequest}
	}
	body, err := json.Marshal(ExportPolicyResolveRequest{envelope, taskID, clientVersion, ref})
	if err != nil {
		return result, err
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/highlight-export/resolve", body, &result); err != nil {
		return result, err
	}
	if result.Validate() != nil || ref != nil && *ref != result.PolicyRef {
		return ExportPolicyResolveResponse{}, &Error{Code: CodeExportPolicyChanged, Message: safeErrorMessage(CodeExportPolicyChanged), Status: http.StatusBadGateway}
	}
	return result, nil
}
