package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"fengshen-slicer/generation_server/testsupport"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

const (
	sandboxDeepSeekKey = "sk-sandbox-deepseek"
	sandboxMiniMaxKey  = "sk-sandbox-minimax"
)

type sandboxFailure struct{ message string }

func (f sandboxFailure) Error() string { return f.message }

type sandboxLifecycle struct{ cleanups []func() }

func (l *sandboxLifecycle) Helper() {}
func (l *sandboxLifecycle) Fatal(args ...any) {
	panic(sandboxFailure{message: fmt.Sprint(args...)})
}
func (l *sandboxLifecycle) Fatalf(format string, args ...any) {
	panic(sandboxFailure{message: fmt.Sprintf(format, args...)})
}
func (l *sandboxLifecycle) Cleanup(cleanup func()) {
	l.cleanups = append(l.cleanups, cleanup)
}
func (l *sandboxLifecycle) Close() {
	for index := len(l.cleanups) - 1; index >= 0; index-- {
		l.cleanups[index]()
	}
}

type sandboxSecrets map[string]string

func (s sandboxSecrets) GetSecretValue(_ context.Context, input *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	if input == nil || input.SecretId == nil || s[*input.SecretId] == "" {
		return nil, fmt.Errorf("sandbox secret not found")
	}
	return &secretsmanager.GetSecretValueOutput{
		ARN: input.SecretId, SecretString: aws.String(s[*input.SecretId]),
	}, nil
}

type billingAuthorization struct {
	baseURL string
	client  *http.Client
}

func (a billingAuthorization) InvokeGenerationAuth(ctx context.Context, payload []byte) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/internal/generation-auth", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := a.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sandbox generation authorization returned HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 2<<20))
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (err error) {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("FENGSHEN_SLICER_RUNTIME")), "test") {
		return fmt.Errorf("generation devlocal 仅允许 FENGSHEN_SLICER_RUNTIME=test")
	}
	billingURL := strings.TrimRight(envOr("FENGSHEN_CARDKEY_URL", "http://127.0.0.1:18090"), "/")
	if !loopbackHTTPURL(billingURL) || !loopbackHTTPURL(os.Getenv("DDB_ENDPOINT")) {
		return fmt.Errorf("generation devlocal 的 billing 与 DDB 地址必须是回环 HTTP 地址")
	}
	rootPassword := strings.TrimSpace(os.Getenv("ADMIN_ROOT_PASSWORD"))
	if rootPassword == "" {
		return fmt.Errorf("generation devlocal 需要 ADMIN_ROOT_PASSWORD 初始化沙盒配置")
	}
	lifecycle := &sandboxLifecycle{}
	defer func() {
		lifecycle.Close()
		if recovered := recover(); recovered != nil {
			if failure, ok := recovered.(sandboxFailure); ok {
				err = failure
				return
			}
			panic(recovered)
		}
	}()
	upstreams := testsupport.NewUpstreams(lifecycle, sandboxDeepSeekKey, sandboxMiniMaxKey)
	upstreams.SetMiniMaxTaskStatus("succeeded")
	seedCtx, cancelSeed := context.WithTimeout(context.Background(), 20*time.Second)
	if err := seedBilling(seedCtx, billingURL, rootPassword, upstreams); err != nil {
		cancelSeed()
		return fmt.Errorf("初始化本地 billing 沙盒: %w", err)
	}
	cancelSeed()
	secrets := sandboxSecrets{
		envOr("DEEPSEEK_SECRET_ARN", "sandbox:deepseek"): sandboxDeepSeekKey,
		envOr("MINIMAX_SECRET_ARN", "sandbox:minimax"):   sandboxMiniMaxKey,
	}
	httpClient := &http.Client{Timeout: 10 * time.Second, CheckRedirect: noRedirect}
	harness := testsupport.NewHarness(lifecycle, billingAuthorization{baseURL: billingURL, client: httpClient}, secrets, upstreams)
	workerCtx, cancelWorker := context.WithCancel(context.Background())
	defer cancelWorker()
	go runWorker(workerCtx, harness)
	log.Printf("generation devlocal 监听 %s", harness.URL())
	log.Printf("客户端设置 FENGSHEN_GENERATION_URL=%s", harness.URL())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	<-signals
	return nil
}

func runWorker(ctx context.Context, harness *testsupport.Harness) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			harness.Advance(now.Sub(last))
			last = now
			due, err := harness.Repository.Due(ctx, harness.Now(), 32)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("generation devlocal 查询待处理任务失败: %v", err)
				}
				continue
			}
			for _, job := range due {
				if err := harness.Process(ctx, job.ID); err != nil && ctx.Err() == nil {
					log.Printf("generation devlocal 处理任务 %s 失败: %v", job.ID, err)
				}
			}
		}
	}
}

func noRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

func loopbackHTTPURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "http" {
		return false
	}
	host := parsed.Hostname()
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
