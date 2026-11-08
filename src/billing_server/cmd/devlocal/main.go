// devlocal 本地 HTTP 入口:复用 HandleRequest,环境变量 DDB_ENDPOINT 指向
// DynamoDB Local,监听 CARDKEY_ADDR(默认 127.0.0.1:18090)。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

const (
	generationAuthPath = "/internal/generation-auth"
	highlightAuthPath  = "/highlightauth"
)

type memoryProviderSecrets struct {
	mu       sync.Mutex
	versions map[string]int
}

func (s *memoryProviderSecrets) PutSecretValue(_ context.Context, input *secretsmanager.PutSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error) {
	if input == nil || input.SecretId == nil || input.SecretString == nil {
		return nil, fmt.Errorf("secret id and value are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.versions == nil {
		s.versions = make(map[string]int)
	}
	s.versions[*input.SecretId]++
	version := fmt.Sprintf("sandbox-%d", s.versions[*input.SecretId])
	return &secretsmanager.PutSecretValueOutput{ARN: input.SecretId, VersionId: aws.String(version)}, nil
}

func main() {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("FENGSHEN_SLICER_RUNTIME")), "test") {
		log.Fatal("devlocal 仅允许 FENGSHEN_SLICER_RUNTIME=test")
	}
	srv, err := core.NewServerFromEnv(context.Background())
	if err != nil {
		log.Fatalf("init: %v", err)
	}
	secrets := &memoryProviderSecrets{}
	srv.ConfigureProviderSecrets(secrets,
		envOr("DEEPSEEK_SECRET_ARN", "sandbox:deepseek"),
		envOr("MINIMAX_SECRET_ARN", "sandbox:minimax"),
	)
	srv.ConfigureHighlightSecrets(secrets,
		envOr("VOLCANO_HIGHLIGHT_SECRET_ARN", "sandbox:highlight-volcano"),
		envOr("DEEPSEEK_HIGHLIGHT_SECRET_ARN", "sandbox:highlight-deepseek"),
	)
	if err := srv.EnsureRoot(context.Background()); err != nil {
		log.Printf("devlocal: 种入 root 跳过/失败: %v", err)
	}
	addr := envOr("CARDKEY_ADDR", "127.0.0.1:18090")
	server := &http.Server{
		Addr: addr, Handler: localHandler(srv), ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("devlocal 监听 %s (DDB_ENDPOINT=%s)", addr, aws.ToString(srv.DB.Options().BaseEndpoint))
	log.Fatal(server.ListenAndServe())
}

func localHandler(srv *core.Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("access-control-allow-origin", "*")
		w.Header().Set("access-control-allow-methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("access-control-allow-headers", "authorization, content-type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		path := r.URL.Path
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		w.Header().Set("content-type", "application/json; charset=utf-8")
		if r.URL.Path == highlightAuthPath {
			if r.Method != http.MethodPost || !net.ParseIP(ip).IsLoopback() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var request core.HighlightAuthRequest
			decoder := json.NewDecoder(strings.NewReader(string(body)))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&request); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			response := srv.AuthorizeHighlight(r.Context(), request)
			if !response.OK {
				w.WriteHeader(statusOfLocal(response.Code))
			}
			_ = json.NewEncoder(w).Encode(response)
			return
		}
		if r.URL.Path == generationAuthPath {
			if r.Method != http.MethodPost || !net.ParseIP(ip).IsLoopback() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var request core.GenerationAuthRequest
			decoder := json.NewDecoder(strings.NewReader(string(body)))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&request); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(srv.AuthorizeGeneration(r.Context(), request))
			return
		}
		resp := srv.HandleRequest(r.Context(), core.Request{
			Method: r.Method, Path: path, Body: body, SourceIP: ip, AuthHeader: r.Header.Get("Authorization"),
		})
		if !resp.OK {
			w.WriteHeader(statusOfLocal(resp.Code))
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func statusOfLocal(code string) int {
	switch code {
	case core.CodeUnauthorized:
		return 401
	case core.CodeForbidden:
		return 403
	case core.CodeConflict:
		return 409
	case core.CodeRateLimited:
		return 429
	case core.CodeServerBusy:
		return 503
	case core.CodeBadRequest, core.CodeTaskInfoInvalid, core.CodeReplay, core.CodeTSSkew:
		return 400
	default:
		return 403
	}
}
