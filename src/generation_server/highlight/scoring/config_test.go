package scoring

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearConfigEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"MYCLIP_AI_PROVIDER",
		"MYCLIP_AI_BASE_URL",
		"MYCLIP_AI_API_KEY",
		"MYCLIP_AI_MODEL",
		"MYCLIP_AI_VISION_ENABLED",
	} {
		t.Setenv(name, "")
	}
}

func writeConfigFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scoring.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExplicitDisableRetriesPreservesLegacyDefaults(t *testing.T) {
	base := Config{Provider: ProviderLocal, Model: "bound-model", TimeoutSec: MaxTimeoutSec}
	legacy := WithDefaults(base)
	if legacy.MaxRetries != DefaultMaxRetries {
		t.Fatal("changed legacy retry defaults")
	}
	base.DisableRetries = true
	base.MaxRetries = 5
	configured := WithDefaults(base)
	if configured.MaxRetries != 0 || configured.TimeoutSec != MaxTimeoutSec {
		t.Fatal("explicit single-attempt configuration ignored")
	}
	vision := LocalVisionConfig{BaseURL: LocalBaseURL, Model: "bound-model", TimeoutSec: MaxTimeoutSec, DisableRetries: true}
	if normalized := WithDefaults(vision.clientConfig()); normalized.MaxRetries != 0 {
		t.Fatal("vision client ignored single-attempt policy")
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	base.BaseURL = server.URL
	client, err := NewClient(base)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ScoreEvents(t.Context(), textProtocolCandidate())
	var classified *Error
	if !errors.As(err, &classified) || classified.Attempts != 1 || requests != 1 {
		t.Fatalf("requests=%d error=%v", requests, err)
	}
	encoded, err := json.Marshal(base)
	if err != nil || strings.Contains(string(encoded), "DisableRetries") || strings.Contains(string(encoded), "disable_retries") {
		t.Fatal("internal retry policy entered configuration wire")
	}
}

func TestLoadConfigVolcanoDefaults(t *testing.T) {
	clearConfigEnvironment(t)
	path := writeConfigFile(t, `{"api_key":"file-key","model":"ep-test"}`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != ProviderVolcano || cfg.BaseURL != VolcanoBaseURL {
		t.Fatalf("unexpected volcano preset: %+v", cfg)
	}
	if cfg.TimeoutSec != DefaultTimeoutSec || !cfg.VisionEnabled {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if got := cfg.Endpoint(); got != VolcanoBaseURL+"/chat/completions" {
		t.Fatalf("unexpected endpoint %q", got)
	}
}

func TestLoadConfigDeepSeekDefaults(t *testing.T) {
	clearConfigEnvironment(t)
	path := writeConfigFile(t, `{"provider":"deepseek","api_key":"file-key"}`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != DeepSeekBaseURL || cfg.Model != DeepSeekModel {
		t.Fatalf("unexpected DeepSeek preset: %+v", cfg)
	}
}

func TestEnvironmentOverridesJSON(t *testing.T) {
	clearConfigEnvironment(t)
	path := writeConfigFile(t, `{
		"provider":"volcano",
		"api_key":"file-key",
		"model":"ep-file",
		"timeout_sec":30,
		"vision_enabled":true
	}`)
	t.Setenv("MYCLIP_AI_PROVIDER", "deepseek")
	t.Setenv("MYCLIP_AI_BASE_URL", "http://127.0.0.1:8080/v1///")
	t.Setenv("MYCLIP_AI_API_KEY", "environment-key")
	t.Setenv("MYCLIP_AI_MODEL", "deepseek-flash")
	t.Setenv("MYCLIP_AI_VISION_ENABLED", "false")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != ProviderDeepSeek || cfg.APIKey != "environment-key" || cfg.Model != DeepSeekModel {
		t.Fatalf("environment did not take priority: %+v", cfg)
	}
	if cfg.BaseURL != "http://127.0.0.1:8080/v1" || cfg.VisionEnabled || cfg.TimeoutSec != 30 {
		t.Fatalf("unexpected normalized configuration: %+v", cfg)
	}
	if got := cfg.Endpoint(); got != "http://127.0.0.1:8080/v1/chat/completions" {
		t.Fatalf("unexpected endpoint %q", got)
	}
}

func TestEnvironmentProviderSelectsNewPreset(t *testing.T) {
	clearConfigEnvironment(t)
	path := writeConfigFile(t, `{"api_key":"file-key","model":"ep-file"}`)
	t.Setenv("MYCLIP_AI_PROVIDER", "deepseek")
	t.Setenv("MYCLIP_AI_MODEL", "")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != DeepSeekBaseURL || cfg.Model != "ep-file" {
		t.Fatalf("unexpected provider override result: %+v", cfg)
	}
}

func TestConfigValidation(t *testing.T) {
	tests := []struct {
		name    string
		json    string
		envBool string
	}{
		{name: "missing key", json: `{"model":"ep-test"}`},
		{name: "missing volcano model", json: `{"api_key":"secret"}`},
		{name: "negative timeout", json: `{"api_key":"secret","model":"ep-test","timeout_sec":-1}`},
		{name: "unknown provider", json: `{"provider":"other","api_key":"secret","model":"model"}`},
		{name: "text model with vision", json: `{"provider":"deepseek","api_key":"secret","model":"deepseek-chat","vision_enabled":true}`},
		{name: "reasoner with vision", json: `{"provider":"deepseek","api_key":"secret","model":"deepseek-reasoner","vision_enabled":true}`},
		{name: "query in base URL", json: `{"api_key":"secret","model":"ep-test","base_url":"https://example.test/v1?api_key=secret"}`},
		{name: "credentials in base URL", json: `{"api_key":"secret","model":"ep-test","base_url":"https://user:secret@example.test/v1"}`},
		{name: "invalid boolean environment", json: `{"api_key":"secret","model":"ep-test"}`, envBool: "sometimes"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clearConfigEnvironment(t)
			if test.envBool != "" {
				t.Setenv("MYCLIP_AI_VISION_ENABLED", test.envBool)
			}
			_, err := LoadConfig(writeConfigFile(t, test.json))
			if err == nil {
				t.Fatal("expected configuration error")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("credential leaked in error: %v", err)
			}
		})
	}
}

func TestDeepSeekTextModelAllowedWithoutVision(t *testing.T) {
	clearConfigEnvironment(t)
	cfg, err := LoadConfig(writeConfigFile(t, `{
		"provider":"deepseek",
		"api_key":"secret",
		"model":"deepseek-chat",
		"vision_enabled":false
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.VisionEnabled {
		t.Fatal("vision unexpectedly enabled")
	}
}

func TestCredentialRedaction(t *testing.T) {
	const key = "secret key/xyzzy"
	cfg := Config{Provider: ProviderVolcano, APIKey: key, Model: "ep-test"}
	for _, text := range []string{fmt.Sprint(cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg)} {
		if strings.Contains(text, key) {
			t.Fatalf("key leaked through formatting: %s", text)
		}
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), key) {
		t.Fatalf("key leaked through JSON: %s", encoded)
	}

	original := errors.New("failed for " + key + " and " + url.QueryEscape(key))
	sanitized := SanitizeError(original, key)
	if strings.Contains(sanitized.Error(), key) || strings.Contains(sanitized.Error(), url.QueryEscape(key)) {
		t.Fatalf("key leaked through sanitizer: %v", sanitized)
	}
	if !strings.Contains(sanitized.Error(), "[REDACTED]") {
		t.Fatalf("sanitizer did not redact: %v", sanitized)
	}
}
