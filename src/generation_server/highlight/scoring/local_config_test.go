package scoring

import (
	"strings"
	"testing"
)

func TestDefaultLocalConfigUsesLoopbackAndRequiresExplicitModel(t *testing.T) {
	config := DefaultLocalConfig()
	if config.Provider != ProviderLocal || config.BaseURL != LocalBaseURL {
		t.Fatalf("unexpected local preset: %+v", config)
	}
	if config.Model != "" {
		t.Fatalf("local preset guessed a model: %q", config.Model)
	}
	if config.APIKey != "" || config.VisionEnabled {
		t.Fatalf("local preset must have an empty key and text-only defaults: %+v", config)
	}
	if err := config.Validate(); err == nil {
		t.Fatal("local preset must not validate until a model is explicitly configured")
	} else if classified, ok := err.(*Error); !ok || classified.Code != CodeLocalModelConfigInvalid {
		t.Fatalf("missing local model used the wrong stable error: %#v", err)
	}
	config.Model = "qwen2.5:3b"
	if err := config.Validate(); err != nil {
		t.Fatalf("explicit local model with empty key was rejected: %v", err)
	}
	if _, err := NewClient(config); err != nil {
		t.Fatalf("local client rejected empty key: %v", err)
	}

	legacy := DefaultConfig()
	if legacy.Provider != ProviderVolcano || legacy.BaseURL != VolcanoBaseURL || !legacy.VisionEnabled {
		t.Fatalf("legacy default changed: %+v", legacy)
	}
}

func TestLoadLocalConfigAllowsEmptyKeyAndDefaultsToText(t *testing.T) {
	clearConfigEnvironment(t)
	config, err := LoadConfig(writeConfigFile(t, `{"provider":"local","model":"qwen2.5:3b"}`))
	if err != nil {
		t.Fatal(err)
	}
	if config.Provider != ProviderLocal || config.BaseURL != LocalBaseURL || config.APIKey != "" || config.VisionEnabled {
		t.Fatalf("unexpected loaded local config: %+v", config)
	}
}

func TestLocalURLStaticValidation(t *testing.T) {
	valid := []string{
		"http://localhost:11434/v1",
		"http://127.0.0.1:11434/v1",
		"http://127.0.0.2:11434/v1",
		"http://[::1]:11434/v1",
		"https://localhost/v1",
	}
	for _, baseURL := range valid {
		t.Run("accept_"+baseURL, func(t *testing.T) {
			config := WithDefaults(Config{Provider: ProviderLocal, BaseURL: baseURL, Model: "explicit-model"})
			if err := config.Validate(); err != nil {
				t.Fatalf("loopback URL rejected: %v", err)
			}
		})
	}

	invalid := []string{
		"http://example.test/v1",
		"https://example.test/v1",
		"http://localhost.example.test/v1",
		"http://127.0.0.1.example.test/v1",
		"http://[::2]:11434/v1",
		"http://user:secret@127.0.0.1:11434/v1",
		"http://127.0.0.1:11434/v1?api_key=secret",
		"http://127.0.0.1:11434/v1?",
		"http://127.0.0.1:11434/v1#fragment",
		"http://127.0.0.1:11434/v1#",
		"ftp://127.0.0.1:11434/v1",
		"127.0.0.1:11434/v1",
		"http:///v1",
	}
	for _, baseURL := range invalid {
		t.Run("reject_"+baseURL, func(t *testing.T) {
			config := WithDefaults(Config{Provider: ProviderLocal, BaseURL: baseURL, Model: "explicit-model", APIKey: "secret"})
			err := config.Validate()
			if err == nil {
				t.Fatal("invalid local URL accepted")
			}
			if classified, ok := err.(*Error); !ok || classified.Code != CodeLocalModelConfigInvalid {
				t.Fatalf("invalid local URL used the wrong stable error: %#v", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("configuration error leaked a credential: %v", err)
			}
		})
	}
}
