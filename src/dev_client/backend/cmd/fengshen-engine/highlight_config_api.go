package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/highlight"
)

type highlightConfigEnvelope struct {
	Config    highlight.Config `json:"config"`
	APIKey    string           `json:"api_key"`
	APIKeySet bool             `json:"api_key_set"`
}

func (s *server) highlightManager() *highlight.ConfigManager {
	if s.highlightConfig != nil {
		return s.highlightConfig
	}
	root := s.dataRoot
	if root == "" {
		root = filepath.Join(s.exeDir, "v3")
	}
	if s.highlightSecrets == nil {
		s.highlightSecrets = highlight.NewSecretStore(filepath.Join(root, "highlight-secrets"))
	}
	s.highlightConfig = highlight.NewConfigManager(root, s.highlightSecrets)
	return s.highlightConfig
}

func maskHighlightConfig(config highlight.Config, set bool) highlightConfigEnvelope {
	return highlightConfigEnvelope{Config: config, APIKey: "", APIKeySet: set}
}

// handleGetHighlightConfig returns public provider settings and key status only.
func (s *server) handleGetHighlightConfig(w http.ResponseWriter, r *http.Request) {
	config, set, err := s.highlightManager().Load(r.Context())
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(config, set))
}

// handlePutHighlightConfig saves a new public version. Empty api_key retains
// the old immutable revision; non-empty input creates a new encrypted revision.
func (s *server) handlePutHighlightConfig(w http.ResponseWriter, r *http.Request) {
	manager := s.highlightManager()
	existing, _, err := manager.Load(r.Context())
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	request := highlightConfigEnvelope{Config: existing}
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "高光配置解析失败: "+err.Error())
		return
	}
	config, set, err := manager.Save(r.Context(), request.Config, request.APIKey)
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(config, set))
}

func (s *server) validateHighlightTaskStart(cfg *config.Config) error {
	if cfg.Highlight == nil {
		return fmt.Errorf("高光任务缺少固定的本地执行配置")
	}
	plaintext, err := s.highlightManager().ResolveSecret(context.Background(), *cfg.Highlight)
	if err != nil {
		return err
	}
	clear(plaintext)
	return nil
}

func writeHighlightConfigError(w http.ResponseWriter, err error) {
	var fieldErr highlight.FieldError
	switch {
	case errors.As(err, &fieldErr):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, highlight.ErrSecretUnavailable):
		writeErr(w, http.StatusServiceUnavailable, "本机高光密钥存储不可用: "+err.Error())
	default:
		writeErr(w, http.StatusUnprocessableEntity, "高光配置保存或启动校验失败: "+err.Error())
	}
}
