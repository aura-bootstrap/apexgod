package generationapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

func testImageBytes() []byte {
	return []byte{0x00, 0xff, 0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x42}
}

func testImageSHA(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func testImageHeaders(size int64, expectedSHA string) map[string]string {
	digest, _ := hex.DecodeString(expectedSHA)
	return map[string]string{
		"content-length":        strconv.FormatInt(size, 10),
		"if-none-match":         "*",
		"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(digest),
		"x-amz-content-sha256":  "UNSIGNED-PAYLOAD",
	}
}

func testImageUploadParams(data []byte) ImageUploadParams {
	return ImageUploadParams{
		Size: int64(len(data)), SHA256: testImageSHA(data), ConfigRef: testRef(), ClientVersion: "3.1.0",
	}
}

func testImageEnvelope(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"nonce":1}`), nil
}

func requireImageAPIError(t *testing.T, err error, code contracts.ErrorCode) *Error {
	t.Helper()
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != code {
		t.Fatalf("error=%v, want public code %s", err, code)
	}
	return apiErr
}

func TestCreateImageUploadCreatedContract(t *testing.T) {
	data := testImageBytes()
	params := testImageUploadParams(data)
	expiresAt := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	headers := testImageHeaders(params.Size, params.SHA256)
	var server *httptest.Server
	requests := 0
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/image-uploads" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("create image upload must use its signed envelope, not a bearer token")
		}
		var request createImageUploadRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode create image upload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Size != params.Size || request.SHA256 != params.SHA256 ||
			request.ConfigRef != testRef() || request.ClientVersion != "3.1.0" ||
			string(request.SignedEnvelope) != `{"nonce":1}` {
			t.Errorf("create image upload request=%+v", request)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(ImageUpload{
			ImageID: "image-1", UploadURL: server.URL + "/signed-upload?X-Amz-Signature=create-canary",
			RequiredHeaders: headers, ExpiresAt: expiresAt,
		})
	}))
	defer server.Close()
	client := newTestClient(t, server)

	upload, err := client.CreateImageUpload(context.Background(), params, testImageEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || upload.ImageID != "image-1" ||
		upload.UploadURL != server.URL+"/signed-upload?X-Amz-Signature=create-canary" ||
		!upload.ExpiresAt.Equal(expiresAt) || !reflect.DeepEqual(upload.RequiredHeaders, headers) {
		t.Fatalf("create image upload response=%+v requests=%d", upload, requests)
	}
}

func TestCreateImageUploadRejectsInvalidSignedURLsWithoutLeakingThem(t *testing.T) {
	data := testImageBytes()
	params := testImageUploadParams(data)
	tests := []struct {
		name   string
		rawURL func(string) string
	}{
		{"relative URL", func(string) string { return "/upload?signature=url-canary" }},
		{"unsupported scheme", func(string) string { return "ftp://example.invalid/upload?signature=url-canary" }},
		{"embedded credentials", func(string) string { return "https://user:pass@example.invalid/upload?signature=url-canary" }},
		{"fragment", func(base string) string { return base + "/upload?signature=url-canary#fragment" }},
		{"malformed URL", func(string) string { return "://example.invalid/upload?signature=url-canary" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var rawURL string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rawURL = test.rawURL(serverURL(r))
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(ImageUpload{
					ImageID: "image-1", UploadURL: rawURL,
					RequiredHeaders: testImageHeaders(params.Size, params.SHA256), ExpiresAt: time.Now().UTC().Add(time.Hour),
				})
			}))
			defer server.Close()
			client := newTestClient(t, server)
			upload, err := client.CreateImageUpload(context.Background(), params, testImageEnvelope)
			requireImageAPIError(t, err, contracts.CodeInvalidRequest)
			if upload != nil || strings.Contains(err.Error(), rawURL) || strings.Contains(err.Error(), "url-canary") {
				t.Fatalf("signed URL leaked or invalid upload returned: upload=%+v error=%v", upload, err)
			}
		})
	}
}

func TestCreateImageUploadValidatesRequiredHeaders(t *testing.T) {
	data := testImageBytes()
	params := testImageUploadParams(data)
	tests := []struct {
		name   string
		mutate func(map[string]string)
	}{
		{"missing content length", func(headers map[string]string) { delete(headers, "content-length") }},
		{"wrong content length", func(headers map[string]string) { headers["content-length"] = strconv.FormatInt(params.Size+1, 10) }},
		{"malformed content length", func(headers map[string]string) { headers["content-length"] = "many" }},
		{"missing precondition", func(headers map[string]string) { delete(headers, "if-none-match") }},
		{"wrong precondition", func(headers map[string]string) { headers["if-none-match"] = "etag" }},
		{"missing checksum", func(headers map[string]string) { delete(headers, "x-amz-checksum-sha256") }},
		{"wrong checksum", func(headers map[string]string) { headers["x-amz-checksum-sha256"] = strings.Repeat("A", 44) }},
		{"authorization header", func(headers map[string]string) { headers["Authorization"] = "Bearer header-canary" }},
		{"unsupported header", func(headers map[string]string) { headers["X-Api-Key"] = "header-canary" }},
		{"header newline", func(headers map[string]string) { headers["x-amz-meta-test"] = "bad\r\nvalue" }},
		{"duplicate canonical name", func(headers map[string]string) { headers["Content-Length"] = headers["content-length"] }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			headers := testImageHeaders(params.Size, params.SHA256)
			test.mutate(headers)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(ImageUpload{
					ImageID: "image-1", UploadURL: serverURL(r) + "/upload?signature=header-url-canary",
					RequiredHeaders: headers, ExpiresAt: time.Now().UTC().Add(time.Hour),
				})
			}))
			defer server.Close()
			client := newTestClient(t, server)
			upload, err := client.CreateImageUpload(context.Background(), params, testImageEnvelope)
			requireImageAPIError(t, err, contracts.CodeInvalidRequest)
			if upload != nil || strings.Contains(err.Error(), "header-url-canary") || strings.Contains(err.Error(), "header-canary") {
				t.Fatalf("invalid headers leaked data or returned an upload: upload=%+v error=%v", upload, err)
			}
		})
	}
}

func TestCreateImageUploadBindsDeclaredSizeAndSHA(t *testing.T) {
	data := testImageBytes()
	valid := testImageUploadParams(data)
	tests := []struct {
		name   string
		mutate func(*ImageUploadParams)
	}{
		{"zero size", func(params *ImageUploadParams) { params.Size = 0 }},
		{"negative size", func(params *ImageUploadParams) { params.Size = -1 }},
		{"short SHA", func(params *ImageUploadParams) { params.SHA256 = strings.Repeat("a", 63) }},
		{"uppercase SHA", func(params *ImageUploadParams) { params.SHA256 = strings.ToUpper(params.SHA256) }},
		{"non hexadecimal SHA", func(params *ImageUploadParams) { params.SHA256 = strings.Repeat("z", 64) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			envelopes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			client := newTestClient(t, server)
			params := valid
			test.mutate(&params)
			upload, err := client.CreateImageUpload(context.Background(), params, func(context.Context) (json.RawMessage, error) {
				envelopes++
				return json.RawMessage(`{"nonce":1}`), nil
			})
			apiErr := requireImageAPIError(t, err, contracts.CodeInvalidRequest)
			if upload != nil || apiErr.Status != http.StatusBadRequest || requests != 0 || envelopes != 0 {
				t.Fatalf("invalid size/SHA performed remote work: upload=%+v error=%v requests=%d envelopes=%d", upload, err, requests, envelopes)
			}
		})
	}
}

func TestUploadImageOriginalBytesAndCompleteAfterOKOrPreconditionFailed(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusPreconditionFailed} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			data := testImageBytes()
			expectedSHA := testImageSHA(data)
			headers := testImageHeaders(int64(len(data)), expectedSHA)
			expiresAt := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
			validation := ImageValidation{ImageID: "image-1", Status: contracts.ImageValidated, SHA256: expectedSHA, ExpiresAt: expiresAt}
			var server *httptest.Server
			uploads := 0
			completions := 0
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/signed-upload":
					uploads++
					if r.Method != http.MethodPut || r.URL.Query().Get("X-Amz-Signature") != "put-canary" {
						t.Errorf("unexpected signed upload request %s %s", r.Method, r.URL.String())
					}
					if r.Header.Get("Authorization") != "" || r.Header.Get("X-Card-Key") != "" || r.Header.Get("X-Signed-Envelope") != "" {
						t.Error("signed image URL received authorization or billing credentials")
					}
					if r.ContentLength != int64(len(data)) {
						t.Errorf("signed content length=%d, want %d", r.ContentLength, len(data))
					}
					for name, value := range headers {
						if strings.EqualFold(name, "content-length") {
							continue
						}
						if got := r.Header.Get(name); got != value {
							t.Errorf("signed header %s=%q, want %q", name, got, value)
						}
					}
					body, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(body, data) {
						t.Errorf("PUT body=%v err=%v, want original bytes %v", body, err, data)
					}
					w.WriteHeader(status)
				case "/v1/image-uploads/image-1/complete":
					completions++
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "" {
						t.Errorf("unexpected complete authorization or method: %s %q", r.Method, r.Header.Get("Authorization"))
					}
					var request completeImageUploadRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Errorf("decode complete request: %v", err)
					}
					if request.ConfigRef != testRef() || request.ClientVersion != "3.1.0" || string(request.SignedEnvelope) != `{"nonce":1}` {
						t.Errorf("complete request=%+v", request)
					}
					_ = json.NewEncoder(w).Encode(validation)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := newTestClient(t, server)
			upload := ImageUpload{
				ImageID: "image-1", UploadURL: server.URL + "/signed-upload?X-Amz-Signature=put-canary",
				RequiredHeaders: headers, ExpiresAt: expiresAt,
			}
			if err := client.UploadImage(context.Background(), upload, data, expectedSHA); err != nil {
				t.Fatalf("upload after fixture status %d: %v", status, err)
			}
			completed, err := client.CompleteImageUpload(context.Background(), "image-1", expectedSHA, testRef(), "3.1.0", testImageEnvelope)
			if err != nil {
				t.Fatalf("complete after upload status %d: %v", status, err)
			}
			if uploads != 1 || completions != 1 || !reflect.DeepEqual(*completed, validation) {
				t.Fatalf("uploads=%d completions=%d validation=%+v", uploads, completions, completed)
			}
		})
	}
}

func TestUploadImageBindsBytesToSHAAndSignedSize(t *testing.T) {
	data := testImageBytes()
	expectedSHA := testImageSHA(data)
	tests := []struct {
		name        string
		expectedSHA string
		mutate      func(map[string]string)
		code        contracts.ErrorCode
	}{
		{"wrong image SHA", testImageSHA([]byte("different")), func(map[string]string) {}, contracts.CodeImageChecksumMismatch},
		{"signed size differs from bytes", expectedSHA, func(headers map[string]string) {
			headers["content-length"] = strconv.Itoa(len(data) + 1)
		}, contracts.CodeInvalidRequest},
		{"signed checksum differs from bytes", expectedSHA, func(headers map[string]string) {
			headers["x-amz-checksum-sha256"] = strings.Repeat("A", 44)
		}, contracts.CodeInvalidRequest},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()
			client := newTestClient(t, server)
			headers := testImageHeaders(int64(len(data)), expectedSHA)
			test.mutate(headers)
			err := client.UploadImage(context.Background(), ImageUpload{
				ImageID: "image-1", UploadURL: server.URL + "/upload?signature=local-binding-canary", RequiredHeaders: headers,
			}, data, test.expectedSHA)
			requireImageAPIError(t, err, test.code)
			if requests != 0 || strings.Contains(err.Error(), "local-binding-canary") {
				t.Fatalf("mismatched local image was uploaded or leaked its URL: requests=%d error=%v", requests, err)
			}
		})
	}
}

func TestCompleteImageUploadIsRepeatableWithFreshEnvelopes(t *testing.T) {
	data := testImageBytes()
	expectedSHA := testImageSHA(data)
	validation := ImageValidation{
		ImageID: "image-1", Status: contracts.ImageValidated, SHA256: expectedSHA,
		ExpiresAt: time.Now().UTC().Add(time.Hour).Truncate(time.Second),
	}
	var envelopes []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/image-uploads/image-1/complete" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected duplicate completion %s %s authorization=%q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		var request completeImageUploadRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode duplicate completion: %v", err)
		}
		if request.ConfigRef != testRef() || request.ClientVersion != "3.1.0" {
			t.Errorf("duplicate completion request=%+v", request)
		}
		envelopes = append(envelopes, string(request.SignedEnvelope))
		_ = json.NewEncoder(w).Encode(validation)
	}))
	defer server.Close()
	client := newTestClient(t, server)
	nonce := 0
	factory := func(context.Context) (json.RawMessage, error) {
		nonce++
		return json.RawMessage(fmt.Sprintf(`{"nonce":%d}`, nonce)), nil
	}
	first, err := client.CompleteImageUpload(context.Background(), "image-1", expectedSHA, testRef(), "3.1.0", factory)
	if err != nil {
		t.Fatal(err)
	}
	second, err := client.CompleteImageUpload(context.Background(), "image-1", expectedSHA, testRef(), "3.1.0", factory)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) || len(envelopes) != 2 || envelopes[0] == envelopes[1] {
		t.Fatalf("duplicate completion changed its contract: first=%+v second=%+v envelopes=%v", first, second, envelopes)
	}
}

func TestCompleteImageUploadRejectsMismatchedValidation(t *testing.T) {
	data := testImageBytes()
	expectedSHA := testImageSHA(data)
	valid := ImageValidation{
		ImageID: "image-1", Status: contracts.ImageValidated, SHA256: expectedSHA,
		ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
	tests := []struct {
		name   string
		mutate func(*ImageValidation)
	}{
		{"not validated", func(validation *ImageValidation) { validation.Status = contracts.ImageUploaded }},
		{"wrong image", func(validation *ImageValidation) { validation.ImageID = "image-2" }},
		{"wrong SHA", func(validation *ImageValidation) { validation.SHA256 = testImageSHA([]byte("other")) }},
		{"missing expiry", func(validation *ImageValidation) { validation.ExpiresAt = time.Time{} }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			validation := valid
			test.mutate(&validation)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(validation)
			}))
			defer server.Close()
			client := newTestClient(t, server)
			completed, err := client.CompleteImageUpload(context.Background(), "image-1", expectedSHA, testRef(), "3.1.0", testImageEnvelope)
			requireImageAPIError(t, err, contracts.CodeImageValidationConflict)
			if completed != nil {
				t.Fatalf("mismatched validation returned success: %+v", completed)
			}
		})
	}
}

func TestCompleteImageUploadNormalizesPublicFaceErrors(t *testing.T) {
	data := testImageBytes()
	expectedSHA := testImageSHA(data)
	tests := []struct {
		name      string
		code      contracts.ErrorCode
		status    int
		retryable bool
	}{
		{"no face", contracts.CodeImageNoFace, http.StatusUnprocessableEntity, false},
		{"not frontal", contracts.CodeImageNotFrontal, http.StatusUnprocessableEntity, false},
		{"face detection unavailable", contracts.CodeImageFaceDetection, http.StatusServiceUnavailable, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			const remoteCanary = "face-provider-canary"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				_ = json.NewEncoder(w).Encode(errorEnvelope{Error: &contracts.Error{
					Code: test.code, Message: remoteCanary + " https://example.invalid/upload?signature=face-url-canary",
				}})
			}))
			defer server.Close()
			client := newTestClient(t, server)
			completed, err := client.CompleteImageUpload(context.Background(), "image-1", expectedSHA, testRef(), "3.1.0", testImageEnvelope)
			apiErr := requireImageAPIError(t, err, test.code)
			_, localMessage := NormalizePublicError(string(test.code), contracts.CodeInternal)
			if completed != nil || apiErr.Message != localMessage || apiErr.Retryable != test.retryable ||
				strings.Contains(err.Error(), remoteCanary) || strings.Contains(err.Error(), "face-url-canary") {
				t.Fatalf("face error was not normalized: completed=%+v error=%+v", completed, apiErr)
			}
		})
	}
}

func TestUploadImageErrorDoesNotLeakSignedURL(t *testing.T) {
	data := testImageBytes()
	expectedSHA := testImageSHA(data)
	var signedURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, signedURL+" provider-response-canary")
	}))
	defer server.Close()
	signedURL = server.URL + "/upload?signature=upload-error-canary"
	client := newTestClient(t, server)
	err := client.UploadImage(context.Background(), ImageUpload{
		ImageID: "image-1", UploadURL: signedURL,
		RequiredHeaders: testImageHeaders(int64(len(data)), expectedSHA),
	}, data, expectedSHA)
	apiErr := requireImageAPIError(t, err, contracts.CodeTemporarilyUnavailable)
	if apiErr.Status != http.StatusForbidden || apiErr.Retryable || apiErr.Unknown ||
		strings.Contains(err.Error(), signedURL) || strings.Contains(err.Error(), "upload-error-canary") || strings.Contains(err.Error(), "provider-response-canary") {
		t.Fatalf("signed URL or provider response leaked: %+v", apiErr)
	}
}

func TestUploadImageDoesNotFollowRedirects(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusTemporaryRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			data := testImageBytes()
			expectedSHA := testImageSHA(data)
			targetRequests := 0
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetRequests++
				w.WriteHeader(http.StatusOK)
			}))
			defer target.Close()
			signedURL := ""
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target.URL+"/receiver?from="+url.QueryEscape(signedURL))
				w.WriteHeader(status)
			}))
			defer source.Close()
			signedURL = source.URL + "/upload?signature=redirect-canary"
			client := newTestClient(t, source)
			err := client.UploadImage(context.Background(), ImageUpload{
				ImageID: "image-1", UploadURL: signedURL,
				RequiredHeaders: testImageHeaders(int64(len(data)), expectedSHA),
			}, data, expectedSHA)
			apiErr := requireImageAPIError(t, err, contracts.CodeTemporarilyUnavailable)
			if apiErr.Status != status || apiErr.Retryable || apiErr.Unknown || targetRequests != 0 ||
				strings.Contains(err.Error(), "redirect-canary") || strings.Contains(err.Error(), target.URL) {
				t.Fatalf("redirect was followed or leaked: error=%+v target requests=%d", apiErr, targetRequests)
			}
		})
	}
}
