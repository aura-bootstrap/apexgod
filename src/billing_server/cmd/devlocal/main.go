// devlocal 本地 HTTP 入口:复用 HandleRequest,环境变量 DDB_ENDPOINT 指向
// DynamoDB Local(默认 http://127.0.0.1:8000),监听 CARDKEY_ADDR(默认 :18090)。
package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"

	"fengshen-slicer/billingserver/internal/core"
)

func main() {
	srv, err := core.NewServerFromEnv(context.Background())
	if err != nil {
		log.Fatalf("init: %v", err)
	}
	// 幂等种入 root(读 ADMIN_ROOT_PASSWORD);best-effort,失败仅日志。
	if err := srv.EnsureRoot(context.Background()); err != nil {
		log.Printf("devlocal: 种入 root 跳过/失败: %v", err)
	}
	addr := os.Getenv("CARDKEY_ADDR")
	if addr == "" {
		addr = ":18090"
	}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 管理端 Web 跨域直调:线上由 Function URL 配 CORS,本地由 devlocal 自答预检。
		w.Header().Set("access-control-allow-origin", "*")
		w.Header().Set("access-control-allow-methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("access-control-allow-headers", "authorization, content-type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body, _ := io.ReadAll(r.Body)
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		path := r.URL.Path
		if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		resp := srv.HandleRequest(r.Context(), core.Request{
			Method:     r.Method,
			Path:       path,
			Body:       body,
			SourceIP:   ip,
			AuthHeader: r.Header.Get("Authorization"),
		})
		w.Header().Set("content-type", "application/json; charset=utf-8")
		if !resp.OK {
			w.WriteHeader(statusOfLocal(resp.Code))
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	log.Printf("devlocal 监听 %s (DDB_ENDPOINT=%s)", addr, os.Getenv("DDB_ENDPOINT"))
	log.Fatal(http.ListenAndServe(addr, nil))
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
