package generationapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"fengshen-slicer/generation_server/contracts"
)

type ImageUploadParams struct {
	Size          int64
	SHA256        string
	ConfigRef     contracts.ConfigRef
	ClientVersion string
}

type ImageUpload struct {
	ImageID         string            `json:"image_id"`
	UploadURL       string            `json:"upload_url"`
	RequiredHeaders map[string]string `json:"required_headers"`
	ExpiresAt       time.Time         `json:"expires_at"`
}

type ImageValidation struct {
	ImageID   string                          `json:"image_id"`
	Status    contracts.ImageValidationStatus `json:"status"`
	SHA256    string                          `json:"sha256"`
	ExpiresAt time.Time                       `json:"expires_at"`
}

type createImageUploadRequest struct {
	SignedEnvelope json.RawMessage     `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef `json:"config_ref"`
	ClientVersion  string              `json:"client_version"`
	Size           int64               `json:"size"`
	SHA256         string              `json:"sha256"`
}

type completeImageUploadRequest struct {
	SignedEnvelope json.RawMessage     `json:"signed_envelope"`
	ConfigRef      contracts.ConfigRef `json:"config_ref"`
	ClientVersion  string              `json:"client_version"`
}

func validateImageUploadParams(params ImageUploadParams) error {
	if params.Size <= 0 {
		return errors.New("image size must be positive")
	}
	digest, err := hex.DecodeString(params.SHA256)
	if err != nil || len(digest) != sha256.Size || params.SHA256 != strings.ToLower(params.SHA256) {
		return errors.New("image SHA-256 is invalid")
	}
	if err := params.ConfigRef.Validate(); err != nil {
		return err
	}
	if params.ClientVersion == "" || len(params.ClientVersion) > 64 || !utf8.ValidString(params.ClientVersion) {
		return errors.New("invalid generation client version")
	}
	return nil
}

func imageEnvelope(factory EnvelopeFactory, ctx context.Context) (json.RawMessage, error) {
	if factory == nil {
		return nil, errors.New("signed generation envelope factory is required")
	}
	envelope, err := factory(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateEnvelope(envelope); err != nil {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: err.Error()}
	}
	return envelope, nil
}

func (c *Client) CreateImageUpload(ctx context.Context, params ImageUploadParams, factory EnvelopeFactory) (*ImageUpload, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if err := validateImageUploadParams(params); err != nil {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: err.Error()}
	}
	envelope, err := imageEnvelope(factory, ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(createImageUploadRequest{
		SignedEnvelope: envelope, ConfigRef: params.ConfigRef, ClientVersion: params.ClientVersion,
		Size: params.Size, SHA256: params.SHA256,
	})
	if err != nil {
		return nil, err
	}
	var upload ImageUpload
	if err := c.doJSON(ctx, http.MethodPost, "/v1/image-uploads", nil, body, &upload, http.StatusCreated); err != nil {
		return nil, err
	}
	if !contracts.ValidIdentifier(upload.ImageID) || upload.ExpiresAt.IsZero() {
		return nil, &Error{Code: contracts.CodeInternal, Message: "image upload response identity or expiry is invalid"}
	}
	if err := c.validateSignedURL(upload.UploadURL); err != nil {
		return nil, err
	}
	if _, err := validatedUploadHeaders(upload.RequiredHeaders, params.Size, params.SHA256); err != nil {
		return nil, err
	}
	return &upload, nil
}

func (c *Client) validateSignedURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return &Error{Code: contracts.CodeInvalidRequest, Message: "image upload URL is invalid"}
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && c.AllowInsecure) || parsed.Fragment != "" {
		return &Error{Code: contracts.CodeInvalidRequest, Message: "image upload URL is invalid"}
	}
	return nil
}

func validatedUploadHeaders(headers map[string]string, size int64, expectedSHA string) (map[string]string, error) {
	normalized := make(map[string]string, len(headers))
	for name, value := range headers {
		lower := strings.ToLower(name)
		if lower == "" || strings.ContainsAny(name, "\r\n") || strings.ContainsAny(value, "\r\n") {
			return nil, &Error{Code: contracts.CodeInvalidRequest, Message: "image upload headers are invalid"}
		}
		if _, exists := normalized[lower]; exists {
			return nil, &Error{Code: contracts.CodeInvalidRequest, Message: "image upload headers are duplicated"}
		}
		if lower != "content-length" && lower != "if-none-match" && !strings.HasPrefix(lower, "x-amz-") {
			return nil, &Error{Code: contracts.CodeInvalidRequest, Message: "image upload contains an unsupported signed header"}
		}
		normalized[lower] = value
	}
	length, err := strconv.ParseInt(normalized["content-length"], 10, 64)
	if err != nil || length != size || normalized["if-none-match"] != "*" {
		return nil, &Error{Code: contracts.CodeInvalidRequest, Message: "image upload length or precondition does not match the image"}
	}
	digest, _ := hex.DecodeString(expectedSHA)
	if normalized["x-amz-checksum-sha256"] != base64.StdEncoding.EncodeToString(digest) {
		return nil, &Error{Code: contracts.CodeInvalidRequest, Message: "image upload checksum header does not match the image"}
	}
	return normalized, nil
}

func (c *Client) UploadImage(ctx context.Context, upload ImageUpload, data []byte, expectedSHA string) error {
	if err := c.validate(); err != nil {
		return err
	}
	digest := sha256.Sum256(data)
	if len(data) == 0 || hex.EncodeToString(digest[:]) != expectedSHA || !contracts.ValidIdentifier(upload.ImageID) {
		return &Error{Code: contracts.CodeImageChecksumMismatch, Message: "local image does not match its upload metadata"}
	}
	if err := c.validateSignedURL(upload.UploadURL); err != nil {
		return err
	}
	headers, err := validatedUploadHeaders(upload.RequiredHeaders, int64(len(data)), expectedSHA)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, upload.UploadURL, bytes.NewReader(data))
	if err != nil {
		return &Error{Code: contracts.CodeInvalidRequest, Message: "cannot construct image upload"}
	}
	request.ContentLength = int64(len(data))
	for name, value := range headers {
		if name != "content-length" {
			request.Header.Set(name, value)
		}
	}
	client := *c.httpClient()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	response, err := client.Do(request)
	if err != nil {
		return &Error{Code: contracts.CodeTemporarilyUnavailable, Message: "image upload connection failed", Retryable: true, Unknown: true}
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxJSONBodyBytes))
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusPreconditionFailed {
		return nil
	}
	retryable := response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests
	return &Error{Status: response.StatusCode, Code: contracts.CodeTemporarilyUnavailable, Message: "image upload failed", Retryable: retryable, Unknown: response.StatusCode >= 500}
}

func (c *Client) CompleteImageUpload(ctx context.Context, imageID, expectedSHA string, ref contracts.ConfigRef, clientVersion string, factory EnvelopeFactory) (*ImageValidation, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	if err := validateImageUploadParams(ImageUploadParams{Size: 1, SHA256: expectedSHA, ConfigRef: ref, ClientVersion: clientVersion}); err != nil {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: err.Error()}
	}
	if !contracts.ValidIdentifier(imageID) {
		return nil, &Error{Status: http.StatusBadRequest, Code: contracts.CodeInvalidRequest, Message: "image identity is invalid"}
	}
	envelope, err := imageEnvelope(factory, ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(completeImageUploadRequest{SignedEnvelope: envelope, ConfigRef: ref, ClientVersion: clientVersion})
	if err != nil {
		return nil, err
	}
	var validation ImageValidation
	if err := c.doJSON(ctx, http.MethodPost, "/v1/image-uploads/"+imageID+"/complete", nil, body, &validation, http.StatusOK); err != nil {
		return nil, err
	}
	if validation.ImageID != imageID || validation.SHA256 != expectedSHA || validation.Status != contracts.ImageValidated || validation.ExpiresAt.IsZero() {
		return nil, &Error{Code: contracts.CodeImageValidationConflict, Message: "image validation response does not match the uploaded image"}
	}
	return &validation, nil
}
