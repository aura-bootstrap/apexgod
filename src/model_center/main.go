package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
)

//go:embed web/*
var assets embed.FS

func main() {
	listen := flag.String("listen", "127.0.0.1:18120", "仅限本机回环监听地址")
	root := flag.String("root", "", "项目根目录，缺省向上查找 sidecar 与 src")
	data := flag.String("data", "", "路径登记文件目录，缺省为用户配置目录")
	flag.Parse()
	projectRoot, err := resolveRoot(*root)
	if err != nil { log.Fatal(err) }
	if *data == "" {
		base, err := os.UserConfigDir()
		if err != nil { log.Fatal(err) }
		*data = filepath.Join(base, "FengshenSlicer", "model-center")
	}
	roots := []string{filepath.Join(projectRoot, "sidecar", "seed-vc", "checkpoints"), filepath.Join(projectRoot, "models")}
	if home, err := os.UserHomeDir(); err == nil { roots = append(roots, filepath.Join(home, ".cache", "torch", "hub", "checkpoints")) }
	manager, err := NewManager(projectRoot, filepath.Join(*data, "paths.json"), roots)
	if err != nil { log.Fatal(err) }
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() { log.Fatal("管理中心仅允许监听回环 IP 地址") }
	listener, err := net.Listen("tcp", *listen)
	if err != nil { log.Fatal(err) }
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil { log.Fatal(err) }
	address := listener.Addr().String()
	server := &http.Server{Handler: newHandler(manager, hex.EncodeToString(tokenBytes), address), ReadHeaderTimeout: 5*time.Second, IdleTimeout: 60*time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	log.Printf("本地模型管理中心 http://%s · 项目 %s", address, projectRoot)
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed { log.Fatal(err) }
}

func resolveRoot(path string) (string, error) {
	if path != "" {
		absolute, err := filepath.Abs(path)
		if err != nil { return "", err }
		info, err := os.Stat(absolute)
		if err != nil || !info.IsDir() { return "", fmt.Errorf("项目根目录不存在") }
		return absolute, nil
	}
	path, err := os.Getwd()
	if err != nil { return "", err }
	for {
		_, a := os.Stat(filepath.Join(path, "sidecar"))
		_, b := os.Stat(filepath.Join(path, "src", "generation_server"))
		if a == nil && b == nil { return path, nil }
		parent := filepath.Dir(path)
		if parent == path { return "", fmt.Errorf("请从项目目录启动，或使用 -root 指定项目根目录") }
		path = parent
	}
}

func newHandler(manager *Manager, token, host string) http.Handler {
	web, _ := fs.Sub(assets, "web")
	static := http.FileServer(http.FS(web))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if r.Host != host { writeError(w, http.StatusForbidden, "仅允许本机管理中心访问"); return }
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+host { writeError(w, http.StatusForbidden, "拒绝跨站请求"); return }
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" { writeError(w, http.StatusForbidden, "拒绝跨站请求"); return }
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Header.Get("X-Model-Center-Token") != token { writeError(w, http.StatusForbidden, "请从本机管理中心页面操作"); return }
			serveAPI(manager, w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead { writeError(w, http.StatusMethodNotAllowed, "请求方法不支持"); return }
		if r.URL.Path == "/" {
			body, _ := assets.ReadFile("web/index.html")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.Method == http.MethodGet { io.WriteString(w, strings.ReplaceAll(string(body), "__SESSION_TOKEN__", token)) }
			return
		}
		static.ServeHTTP(w, r)
	})
}

func serveAPI(manager *Manager, w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	switch {
	case r.URL.Path == "/api/models" && r.Method == http.MethodGet:
		inventory, err := manager.Scan(ctx)
		if err != nil { writeError(w, http.StatusInternalServerError, "扫描未完成: "+err.Error()); return }
		writeJSON(w, http.StatusOK, inventory)
	case r.URL.Path == "/api/paths" && r.Method == http.MethodPut:
		var input struct { ID string `json:"id"`; Path string `json:"path"` }
		if !decodeBody(w, r, &input) { return }
		if err := manager.Register(input.ID, input.Path); err != nil { writeError(w, http.StatusBadRequest, err.Error()); return }
		writeJSON(w, http.StatusOK, map[string]bool{"saved": true})
	case r.URL.Path == "/api/verify" && r.Method == http.MethodPost:
		var input struct { ID string `json:"id"` }
		if !decodeBody(w, r, &input) { return }
		files, err := manager.Verify(ctx, input.ID)
		if err != nil { writeError(w, http.StatusBadRequest, err.Error()); return }
		writeJSON(w, http.StatusOK, map[string]any{"files": files, "note": "已计算当前文件 SHA-256；未与发行方校验值比较，不代表模型可信或推理可用。"})
	default:
		writeError(w, http.StatusNotFound, "接口或请求方法不存在")
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, output any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(output); err != nil { writeError(w, http.StatusBadRequest, "请求内容无效"); return false }
	if err := decoder.Decode(new(any)); err != io.EOF { writeError(w, http.StatusBadRequest, "请求只能包含一个 JSON 对象"); return false }
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) { writeJSON(w, status, map[string]string{"error": message}) }
