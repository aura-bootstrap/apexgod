package highlightapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/scoring"
)

type Server struct {
	authorizer Authorizer
	secrets    SecretResolver
	factory    ScorerFactory
	logger     *log.Logger
	now        func() time.Time
}

func NewServer(authorizer Authorizer, secrets SecretResolver, factory ScorerFactory) (*Server, error) {
	if authorizer == nil || secrets == nil {
		return nil, errors.New("highlight authorizer and secret resolver are required")
	}
	if factory == nil {
		factory = defaultScorerFactory
	}
	return &Server{authorizer: authorizer, secrets: secrets, factory: factory, logger: log.Default(), now: time.Now}, nil
}

func (s *Server) SetLogger(logger *log.Logger) { s.logger = logger }

func (s *Server) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	switch request.URL.Path {
	case "/v1/health":
		if request.Method != http.MethodGet {
			s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "method not allowed", Status: http.StatusMethodNotAllowed})
			return
		}
		s.writeJSON(response, http.StatusOK, map[string]bool{"ready": true})
	case "/v1/highlight-export/resolve":
		s.resolveExportPolicy(response, request)
	case "/v1/highlight-config/resolve":
		if request.Method != http.MethodPost {
			s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "method not allowed", Status: http.StatusMethodNotAllowed})
			return
		}
		s.resolve(response, request)
	case "/v1/highlight-scores":
		if request.Method != http.MethodPost {
			s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "method not allowed", Status: http.StatusMethodNotAllowed})
			return
		}
		s.score(response, request)
	default:
		s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "route not found", Status: http.StatusNotFound})
	}
}

func (s *Server) resolve(response http.ResponseWriter, request *http.Request) {
	var input ResolveRequest
	if err := decodeOne(http.MaxBytesReader(response, request.Body, MaxBodyBytes), &input); err != nil {
		s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "invalid highlight resolve JSON", Status: http.StatusBadRequest})
		return
	}
	if err := input.Validate(); err != nil {
		s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "invalid highlight resolve request", Status: http.StatusBadRequest})
		return
	}
	authorized, err := s.authorizer.AuthorizeHighlight(request.Context(), AuthorizationRequest{
		Purpose: PurposeResolve, SignedEnvelope: input.SignedEnvelope, SourceIP: sourceIP(request),
		TaskID: input.TaskID, ConfigRef: input.ConfigRef,
	})
	if err != nil {
		s.writeAuthorizationError(response, err)
		return
	}
	if err := validateAuthorization(authorized, input.ConfigRef, false, s.now()); err != nil {
		s.writeError(response, &Error{Code: CodeConfigInvalid, Message: "highlight authorization result is invalid", Status: http.StatusForbidden})
		return
	}
	s.writeJSON(response, http.StatusOK, ResolveResponse{ConfigRef: authorized.ConfigRef, Config: authorized.Config})
}

func (s *Server) score(response http.ResponseWriter, request *http.Request) {
	started := s.now()
	body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, MaxBodyBytes))
	if err != nil {
		s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "invalid highlight score JSON", Status: http.StatusBadRequest})
		return
	}
	if err := validateAudioTextWire(body); err != nil {
		s.writeScoreValidationError(response, err)
		return
	}
	var input ScoreRequest
	if err := decodeOne(bytes.NewReader(body), &input); err != nil {
		s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "invalid highlight score JSON", Status: http.StatusBadRequest})
		return
	}
	if err := input.Validate(); err != nil {
		s.writeScoreValidationError(response, err)
		return
	}
	var image []byte
	if !domain.IsAudioTextAnalysis(input.Candidate.AnalysisChain) {
		image, err = decodeImage(input.Candidate.Image)
		if err != nil {
			s.writeError(response, &Error{Code: CodeInvalidRequest, Message: "invalid highlight contact sheet", Status: http.StatusBadRequest})
			return
		}
	}
	authorizationRequest := AuthorizationRequest{
		Purpose: PurposeScore, SignedEnvelope: input.SignedEnvelope, SourceIP: sourceIP(request),
		TaskID: input.TaskID, RequestID: input.RequestID, ConfigRef: &input.ConfigRef,
	}
	authorized, err := s.authorizer.AuthorizeHighlight(request.Context(), authorizationRequest)
	if err != nil {
		s.writeAuthorizationError(response, err)
		return
	}
	if err := validateAuthorization(authorized, &input.ConfigRef, true, s.now()); err != nil {
		s.writeError(response, &Error{Code: CodeConfigChanged, Message: "highlight execution reference is invalid or changed", Status: http.StatusConflict})
		return
	}
	if err := validateAuthorizedAnalysis(input.Candidate, authorized.Config); err != nil {
		s.writeError(response, &Error{Code: CodeConfigChanged, Message: "highlight analysis chain does not match the fixed config", Status: http.StatusConflict})
		return
	}
	key, err := s.secrets.ResolveSecret(request.Context(), authorized.SecretARN, authorized.SecretVersionID)
	if err != nil {
		s.writeError(response, &Error{Code: CodeTemporarilyUnavailable, Message: "highlight scoring credential is unavailable", Status: http.StatusServiceUnavailable, Retryable: true})
		return
	}
	scorer, err := s.factory(authorized.Config, key)
	if err != nil || scorer == nil {
		s.writeError(response, &Error{Code: CodeConfigInvalid, Message: "highlight scoring configuration is invalid", Status: http.StatusServiceUnavailable})
		return
	}
	candidate := input.Candidate
	candidate.TaskID = input.TaskID
	candidate.RequestID = input.RequestID
	candidate.ContactSheetPath = ""
	result, scoreErr := scorer.Score(request.Context(), candidate)
	attempts := result.Usage.Attempts
	if scoreErr != nil {
		var classified *scoring.Error
		if errors.As(scoreErr, &classified) {
			attempts = classified.Attempts
		}
	}
	if attempts < 1 {
		attempts = 1
	}
	latency := s.now().Sub(started).Milliseconds()
	usage := Usage{
		Provider: authorized.Config.Provider, Model: authorized.Config.Model,
		Episode: input.Candidate.EpisodeNumber, CandidateIndex: input.Candidate.CandidateIndex,
		CandidateID: input.RequestID, Result: "accepted", Attempts: attempts, Retries: attempts - 1,
		ImageBytes: len(image), LatencyMS: latency, DurationMS: latency,
		InputTokens: result.Usage.PromptTokens, OutputTokens: result.Usage.CompletionTokens,
	}
	if domain.IsAudioTextAnalysis(input.Candidate.AnalysisChain) {
		usage.AnalysisChain = string(input.Candidate.AnalysisChain)
		usage.AudioFeatureSchema = authorized.Config.AudioFeatureSchema
		usage.ImageBytes = 0
	}
	if scoreErr != nil {
		usage.Result = "failed"
		usage.InputTokens = 0
		usage.OutputTokens = 0
	}
	if err := s.authorizer.RecordHighlightUsage(request.Context(), authorizationRequest, usage); err != nil {
		s.writeAuthorizationError(response, err)
		return
	}
	if scoreErr != nil {
		s.writeError(response, normalizeScoringError(scoreErr))
		return
	}
	s.writeJSON(response, http.StatusOK, ScoreResponse{RequestID: input.RequestID, Events: result.Events, Usage: usage})
}

func defaultScorerFactory(config PublicConfig, key string) (ScoreService, error) {
	// Use the shared public scorer and parser; highlightapi deliberately has no
	// second prompt builder or response parser for audio_text_v1.
	return scoring.NewService(scoring.Config{
		Provider: config.Provider, BaseURL: config.BaseURL, APIKey: key,
		Model: config.Model, TimeoutSec: config.TimeoutSec, VisionEnabled: config.VisionEnabled,
	})
}

func validateAuthorization(authorized Authorization, requested *ConfigRef, score bool, now time.Time) error {
	if strings.TrimSpace(authorized.Principal) == "" || authorized.ConfigRef.Validate() != nil || authorized.Config.Validate() != nil || !authorized.ExpiresAt.After(now) {
		return errors.New("invalid authorization")
	}
	if requested != nil && *requested != authorized.ConfigRef {
		return errors.New("config reference mismatch")
	}
	if score && (strings.TrimSpace(authorized.SecretARN) == "" || strings.TrimSpace(authorized.SecretVersionID) == "") {
		return errors.New("secret execution snapshot is missing")
	}
	return nil
}

func decodeImage(image *scoring.ImageInput) ([]byte, error) {
	if image == nil {
		return nil, nil
	}
	if image.MIMEType != "image/jpeg" || len(image.DataBase64) > (MaxImageBytes*4/3)+8 {
		return nil, errors.New("invalid image")
	}
	decoded, err := base64.StdEncoding.DecodeString(image.DataBase64)
	if err != nil || len(decoded) == 0 || len(decoded) > MaxImageBytes || base64.StdEncoding.EncodeToString(decoded) != image.DataBase64 {
		return nil, errors.New("invalid image encoding")
	}
	if len(decoded) < 3 || decoded[0] != 0xff || decoded[1] != 0xd8 || decoded[2] != 0xff {
		return nil, errors.New("image is not JPEG")
	}
	return decoded, nil
}

func normalizeScoringError(err error) *Error {
	if errors.Is(err, context.Canceled) {
		return &Error{Code: CodeProviderUnavailable, Message: "highlight scoring was canceled", Status: http.StatusRequestTimeout}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Code: CodeProviderTimeout, Message: "highlight scoring timed out", Status: http.StatusGatewayTimeout, Retryable: true}
	}
	var classified *scoring.Error
	if errors.As(err, &classified) {
		switch classified.Kind {
		case scoring.ErrorKindCanceled:
			return &Error{Code: CodeProviderUnavailable, Message: "highlight scoring was canceled", Status: http.StatusRequestTimeout}
		case scoring.ErrorKindTimeout:
			return &Error{Code: CodeProviderTimeout, Message: "highlight provider timed out", Status: http.StatusGatewayTimeout, Retryable: true}
		case scoring.ErrorKindTransport:
			return &Error{Code: CodeProviderUnavailable, Message: "highlight provider is unavailable", Status: http.StatusServiceUnavailable, Retryable: true}
		case scoring.ErrorKindHTTP:
			if classified.StatusCode == http.StatusTooManyRequests {
				return &Error{Code: CodeRateLimited, Message: "highlight provider rate limit was reached", Status: http.StatusTooManyRequests, Retryable: true}
			}
			if classified.StatusCode >= 500 {
				return &Error{Code: CodeProviderUnavailable, Message: "highlight provider is unavailable", Status: http.StatusServiceUnavailable, Retryable: true}
			}
			return &Error{Code: CodeProviderFailure, Message: "highlight provider rejected the request", Status: http.StatusBadGateway}
		case scoring.ErrorKindConfig, scoring.ErrorKindRequest:
			return &Error{Code: CodeConfigInvalid, Message: "highlight scoring request is invalid", Status: http.StatusBadRequest}
		case scoring.ErrorKindAudioFeatures:
			return invalidAudioFeaturesError()
		case scoring.ErrorKindAnalysisChain:
			return invalidAnalysisChainError()
		default:
			return &Error{Code: CodeProviderResponse, Message: "highlight provider response is invalid", Status: http.StatusBadGateway}
		}
	}
	return &Error{Code: CodeProviderFailure, Message: "highlight scoring failed", Status: http.StatusBadGateway}
}

func (s *Server) writeScoreValidationError(response http.ResponseWriter, err error) {
	s.writeError(response, scoreValidationError(err))
}

func (s *Server) writeAuthorizationError(response http.ResponseWriter, err error) {
	var classified *Error
	if errors.As(err, &classified) {
		copy := *classified
		if copy.Status == 0 {
			copy.Status = http.StatusForbidden
		}
		copy.Message = safeErrorMessage(copy.Code)
		s.writeError(response, &copy)
		return
	}
	s.writeError(response, &Error{Code: CodeUnauthorized, Message: "highlight request was not authorized", Status: http.StatusForbidden})
}

func safeErrorMessage(code ErrorCode) string {
	switch code {
	case CodeExportPolicyMissing:
		return "highlight export policy is unavailable"
	case CodeExportPolicyChanged:
		return "highlight export policy changed or is inconsistent"
	case CodeQuotaExceeded:
		return "highlight quota exceeded"
	case CodeConfigNotFound:
		return "highlight config was not found"
	case CodeConfigChanged:
		return "highlight config changed"
	case CodeRateLimited:
		return "highlight request rate limit was reached"
	case CodeTemporarilyUnavailable:
		return "highlight authorization is temporarily unavailable"
	case CodeAudioFeaturesInvalid:
		return "highlight audio features are invalid"
	case CodeAnalysisChainInvalid:
		return "highlight analysis chain is invalid"
	default:
		return "highlight request was not authorized"
	}
}

func decodeOne(reader io.Reader, destination any) error {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func sourceIP(request *http.Request) string {
	if index := strings.LastIndex(request.RemoteAddr, ":"); index > 0 {
		return strings.Trim(request.RemoteAddr[:index], "[]")
	}
	return request.RemoteAddr
}

func sleepContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Server) writeError(response http.ResponseWriter, err *Error) {
	if err == nil {
		err = &Error{Code: CodeInternal, Message: "highlight internal error", Status: http.StatusInternalServerError}
	}
	status := err.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	copy := *err
	copy.Retryable = false
	copy.Unknown = false
	copy.Status = 0
	s.writeJSON(response, status, errorEnvelope{Error: &copy})
}

func (s *Server) writeJSON(response http.ResponseWriter, status int, value any) {
	response.WriteHeader(status)
	if err := json.NewEncoder(response).Encode(value); err != nil && s.logger != nil {
		s.logger.Printf("highlight response encode failed: %v", err)
	}
}

func (s *Server) String() string { return fmt.Sprintf("highlight API (%T)", s.authorizer) }
