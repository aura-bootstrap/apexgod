package devapp

import (
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/cardkey"
)

// FENGSHEN_GENERATION_URL 是沙盒注入通道,不是绕过回环红线的后门:注入值与本地
// generation-config.json 的 provider.endpoint 走同一个 newGenerationClient 门禁。
func TestGenerationURLEnvInjectionEnforcesLoopback(t *testing.T) {
	remote := []string{
		"http://example.com", "https://example.com",
		"http://192.168.1.20:18093", "https://10.0.0.8:18093",
	}
	loopback := []string{"http://127.0.0.1:18093", "http://localhost:18093", "http://[::1]:18093"}

	t.Run("非回环注入被拒", func(t *testing.T) {
		for _, endpoint := range remote {
			srv := &server{dataRoot: t.TempDir()}
			t.Setenv(generationURLEnv, endpoint)
			if got := srv.resolveGenerationEndpoint(); got != endpoint {
				t.Fatalf("无本地配置时注入值应直接生效: got=%q want=%q", got, endpoint)
			}
			if _, err := newGenerationClient(srv.resolveGenerationEndpoint()); err == nil ||
				!strings.Contains(err.Error(), "本地生成端点") {
				t.Fatalf("非回环注入必须被拒: endpoint=%q err=%v", endpoint, err)
			}
		}
	})

	t.Run("回环注入放行", func(t *testing.T) {
		for _, endpoint := range loopback {
			srv := &server{dataRoot: t.TempDir()}
			t.Setenv(generationURLEnv, endpoint)
			client, err := newGenerationClient(srv.resolveGenerationEndpoint())
			if err != nil || client == nil {
				t.Fatalf("回环注入被误拒: endpoint=%q err=%v", endpoint, err)
			}
			if !client.AllowInsecure {
				t.Fatalf("回环 HTTP 被禁用: endpoint=%q", endpoint)
			}
		}
	})

	t.Run("本地端点优先且不被注入绕过", func(t *testing.T) {
		root := t.TempDir()
		srv := &server{dataRoot: root}
		config := cardkey.DefaultLocalGenerationConfig()
		config.Provider.Endpoint = "http://127.0.0.1:18094"
		if err := cardkey.SaveLocalGenerationConfig(root, config); err != nil {
			t.Fatal(err)
		}
		for _, endpoint := range remote {
			t.Setenv(generationURLEnv, endpoint)
			if got := srv.resolveGenerationEndpoint(); got != "http://127.0.0.1:18094" {
				t.Fatalf("非回环注入覆盖了本地端点: got=%q", got)
			}
			if _, err := newGenerationClient(srv.resolveGenerationEndpoint()); err != nil {
				t.Fatalf("本地回环端点被注入污染: %v", err)
			}
		}
	})

	t.Run("非回环本地端点不得被回环注入救回", func(t *testing.T) {
		for _, endpoint := range remote {
			root := t.TempDir()
			srv := &server{dataRoot: root}
			config := cardkey.DefaultLocalGenerationConfig()
			config.Provider.Endpoint = endpoint
			if err := cardkey.SaveLocalGenerationConfig(root, config); err != nil {
				t.Fatal(err)
			}
			t.Setenv(generationURLEnv, "http://127.0.0.1:18093")
			if got := srv.resolveGenerationEndpoint(); got != endpoint {
				t.Fatalf("本地端点应优先于注入: got=%q want=%q", got, endpoint)
			}
			if _, err := newGenerationClient(srv.resolveGenerationEndpoint()); err == nil ||
				!strings.Contains(err.Error(), "本地生成端点") {
				t.Fatalf("非回环本地端点必须被拒且无注入回落: endpoint=%q err=%v", endpoint, err)
			}
		}
	})
}
