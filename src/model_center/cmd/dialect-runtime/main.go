// Command dialect-runtime is the native model-center supervisor for dialect Python workers.
// It owns one Python child in a supervised Job Object, proxies loopback HTTP to it,
// and emits metadata-only --component-info without loading models or spawning Python.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aura-bootstrap/apexgod_model_center/internal/runtimeprocess"
)

type componentProfile struct {
	id       string
	version  string
	protocol string
	engine   string
}

var profiles = map[string]componentProfile{
	"dialect-s2s-runner":        {id: "dialect-s2s-runner", version: "1.0.0-dialect-s2s-cuda", protocol: "dialect_s2s/v1", engine: "seedvc-v2"},
	"dialect-cosy3-runner":      {id: "dialect-cosy3-runner", version: "1.0.0-dialect-cosy3-cuda", protocol: "dialect_tts_clone/v1", engine: "cosyvoice3"},
	"dialect-qwen3-runner":      {id: "dialect-qwen3-runner", version: "1.0.0-dialect-qwen3-cuda", protocol: "dialect_tts_native/v1", engine: "qwen3-tts"},
	"dialect-scseed-src-runner": {id: "dialect-scseed-src-runner", version: "1.0.0-scseed-src-cuda", protocol: "dialect_scseed_src/v1", engine: "qwen3-tts"},
	"dialect-scseed-vc-runner":  {id: "dialect-scseed-vc-runner", version: "1.0.0-scseed-vc-cuda", protocol: "dialect_scseed_vc/v1", engine: "seedvc-v2"},
	"dialect-sccosy-src-runner": {id: "dialect-sccosy-src-runner", version: "1.0.0-sccosy-src-cuda", protocol: "dialect_sccosy_src/v1", engine: "qwen3-tts"},
	"dialect-sccosy-vc-runner":  {id: "dialect-sccosy-vc-runner", version: "1.0.0-sccosy-vc-cuda", protocol: "dialect_sccosy_vc/v1", engine: "cosyvoice3"},
	// dialect-hook:ming3-supervisor-profile
	"dialect-ming3-runner": {id: "dialect-ming3-runner", version: "1.0.0-dialect-ming3-cuda", protocol: "dialect_tts_ming3/v1", engine: "ming3-tts"},
	// dialect-hook:end:ming3-supervisor-profile
	// dialect-hook:soulx-supervisor-profile
	"dialect-soulx-runner": {id: "dialect-soulx-runner", version: "1.0.0-dialect-soulx-cuda", protocol: "dialect_tts_soulx/v1", engine: "soulx-podcast"},
	// dialect-hook:end:soulx-supervisor-profile
	// dialect-hook:voxcpm-supervisor-profile
	"dialect-voxcpm-runner": {id: "dialect-voxcpm-runner", version: "1.0.0-dialect-voxcpm-cuda", protocol: "dialect_tts_voxcpm/v1", engine: "voxcpm2"},
	// dialect-hook:end:voxcpm-supervisor-profile
	// dialect-hook:vevo2-supervisor-profile
	"dialect-vevo2-runner": {id: "dialect-vevo2-runner", version: "1.0.0-dialect-vevo2-cuda", protocol: "dialect_tts_vevo2/v1", engine: "vevo2"},
	// dialect-hook:end:vevo2-supervisor-profile
}

type extraFlags []string

func (e *extraFlags) String() string     { return strings.Join(*e, ",") }
func (e *extraFlags) Set(v string) error { *e = append(*e, v); return nil }

type cappedTee struct {
	mu       sync.Mutex
	file     *os.File
	written  int64
	capBytes int64
	echo     *os.File
	teed     int64
	echoCap  int64
}

func (w *cappedTee) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil && w.written < w.capBytes {
		rem := w.capBytes - w.written
		chunk := p
		if int64(len(chunk)) > rem {
			chunk = chunk[:rem]
		}
		n, _ := w.file.Write(chunk)
		w.written += int64(n)
	}
	if w.echo != nil && w.teed < w.echoCap {
		rem := w.echoCap - w.teed
		chunk := p
		if int64(len(chunk)) > rem {
			chunk = chunk[:rem]
		}
		n, _ := w.echo.Write(chunk)
		w.teed += int64(n)
	}
	return len(p), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port, nil
}

func isAbsRegular(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular() && st.Size() > 0
}

func isAbsDir(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func main() {
	exePath, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	exePath, _ = filepath.Abs(exePath)
	stem := strings.TrimSuffix(filepath.Base(exePath), filepath.Ext(exePath))
	prof, known := profiles[stem]
	if !known {
		log.Fatalf("unknown dialect supervisor identity: %s", stem)
	}

	fs := flag.NewFlagSet(stem, flag.ContinueOnError)
	infoOnly := fs.Bool("component-info", false, "print metadata and exit")
	host := fs.String("host", "", "loopback listen host")
	port := fs.Int("port", 0, "loopback listen port")
	interpreter := fs.String("interpreter", "", "bound python interpreter")
	engine := fs.String("engine", "", "expected engine")
	device := fs.String("device", "", "cuda or cpu")
	modelDir := fs.String("model-dir", "", "staged bound model directory")
	configPath := fs.String("config", "", "optional bound config file")
	workDir := fs.String("work-dir", "", "scratch directory for worker logs")
	var extras extraFlags
	fs.Var(&extras, "extra", "key=dir extra bound directory")
	if err := fs.Parse(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
	if *infoOnly {
		b, _ := json.Marshal(map[string]any{
			"schema": 1, "component_id": prof.id, "version": prof.version,
			"os": "windows", "arch": "amd64", "packaging": "native",
			"protocols": []string{prof.protocol}, "inference": "not_tested",
		})
		fmt.Println(string(b))
		return
	}

	if *host != "127.0.0.1" || *port < 1 || *port > 65535 {
		log.Fatal("host must be 127.0.0.1 and port must be valid")
	}
	if *engine != prof.engine || (*device != "cuda" && *device != "cpu") {
		log.Fatal("engine/device mismatch")
	}
	if !isAbsRegular(*interpreter) || !strings.EqualFold(filepath.Base(*interpreter), "python.exe") || !isAbsDir(*modelDir) || !isAbsDir(*workDir) {
		log.Fatal("invalid bound paths")
	}
	if *configPath != "" && !isAbsRegular(*configPath) {
		log.Fatal("invalid config path")
	}
	workerScript := filepath.Join(filepath.Dir(exePath), "worker.py")
	if !isAbsRegular(workerScript) {
		log.Fatalf("worker script missing: %s", workerScript)
	}

	innerPort, err := freeLoopbackPort()
	if err != nil {
		log.Fatal(err)
	}
	pyArgs := []string{
		"-I", "-u", workerScript,
		"--port", strconv.Itoa(innerPort), "--engine", *engine, "--device", *device,
		"--model-dir", *modelDir, "--work-dir", *workDir,
	}
	if *configPath != "" {
		pyArgs = append(pyArgs, "--config", *configPath)
	}
	sortedExtras := append([]string(nil), extras...)
	sort.Strings(sortedExtras)
	for _, kv := range sortedExtras {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) != 2 || parts[0] == "" || !isAbsDir(parts[1]) {
			log.Fatalf("invalid extra binding")
		}
		pyArgs = append(pyArgs, "--extra", kv)
	}

	digest, err := fileSHA256(*interpreter)
	if err != nil {
		log.Fatal(err)
	}
	vb, err := runtimeprocess.VerifyBinary(*interpreter, digest, prof.id+"/"+prof.version, "dialect-worker")
	if err != nil {
		log.Fatalf("interpreter verify failed: %v", err)
	}
	life, cancelLife := context.WithCancel(context.Background())
	defer cancelLife()
	sup := &runtimeprocess.Supervisor{}
	defer sup.Close()
	proc, err := sup.Start(life, vb, runtimeprocess.Options{
		Args: pyArgs, MaxStdinBytes: 1024, MaxStdoutBytes: 32 << 20, MaxStderrBytes: 64 << 20, BufferBytes: 64 << 10,
	})
	if err != nil {
		log.Fatalf("python start failed: %v", err)
	}
	logFile, err := os.OpenFile(filepath.Join(*workDir, "python-stderr.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		_ = proc.Close()
		sup.Close()
		log.Fatal(err)
	}
	tee := &cappedTee{file: logFile, capBytes: 48 << 20, echo: os.Stderr, echoCap: 48 << 10}
	stderrDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(tee, proc.Stderr())
		_ = logFile.Close()
		close(stderrDone)
	}()
	go func() { _, _ = io.Copy(io.Discard, proc.Stdout()) }()

	targetURL := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(innerPort))}
	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"loading"}`))
	}
	proxy.Transport = &http.Transport{
		Proxy:              nil,
		DialContext:        (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:       4,
		IdleConnTimeout:    90 * time.Second,
		DisableCompression: true,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		}
		proxy.ServeHTTP(w, r)
	})
	listenAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
	ln, err := net.Listen("tcp4", listenAddr)
	if err != nil {
		_ = proc.Close()
		sup.Close()
		<-stderrDone
		log.Fatal(err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 16 << 10}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	exitCh := make(chan int, 2)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			exitCh <- 1
		}
	}()
	go func() {
		_ = proc.Wait()
		exitCh <- 2
	}()

	code := 0
	select {
	case code = <-exitCh:
	case <-sigCh:
	}
	cancelLife()
	_ = proc.Close()
	sup.Close()
	shCtx, cancelSh := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shCtx)
	cancelSh()
	<-stderrDone
	if code != 0 {
		os.Exit(code)
	}
}
