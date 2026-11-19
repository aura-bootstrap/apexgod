// devlocal 本地 HTTP 入口:复用 HandleRequest,数据库由 FENGSHEN_SLICER_RUNTIME=test
// 选中的内嵌 profile 决定(沙盒换端口/表名用 FENGSHEN_SLICER_DDB_* 覆盖键),
// 监听 CARDKEY_ADDR(默认 127.0.0.1:18090)。
package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/runtime"
	"github.com/aws/aws-sdk-go-v2/aws"
)

func main() {
	runtimeName := strings.ToLower(strings.TrimSpace(os.Getenv(runtime.EnvironmentVariable)))
	if runtimeName != "test" {
		log.Fatalf("devlocal 仅允许 %s=test", runtime.EnvironmentVariable)
	}
	srv, err := core.NewServer(context.Background())
	if err != nil {
		log.Fatalf("init: %v", err)
	}
	if err := srv.EnsureRoot(context.Background()); err != nil {
		log.Printf("devlocal: 种入 root 跳过/失败: %v", err)
	}
	addr := envOr("CARDKEY_ADDR", "127.0.0.1:18090")
	server := &http.Server{
		Addr: addr, Handler: localHandler(srv), ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("devlocal 监听 %s (runtime=%s endpoint=%s table=%s)", addr,
		runtimeName, aws.ToString(srv.DB.Options().BaseEndpoint), srv.TableRedimo)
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
		if r.Method == http.MethodGet && r.URL.Path == "/health" {
			writeLocalHealth(w)
			return
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		path := r.URL.Path
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		w.Header().Set("content-type", "application/json; charset=utf-8")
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

// writeLocalHealth 仅供本地沙盒探活;Lambda 入口不经过此分支,线上协议不变。
func writeLocalHealth(w http.ResponseWriter) {
	w.Header().Set("content-type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "service": "devlocal"})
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
