package devapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/highlight"
)

type highlightConfigEnvelope struct {
	Config               highlight.Config     `json:"config"`
	ConfigRef            *highlight.ConfigRef `json:"config_ref,omitempty"`
	APIKey               string               `json:"api_key"`
	APIKeySet            bool                 `json:"api_key_set"`
	LocalVisionAPIKey    string               `json:"local_vision_api_key"`
	LocalVisionAPIKeySet bool                 `json:"local_vision_api_key_set"`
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

func maskHighlightConfig(config highlight.Config, set, localVisionSet bool) highlightConfigEnvelope {
	ref := config.Ref()
	return highlightConfigEnvelope{Config: config, ConfigRef: &ref, APIKeySet: set, LocalVisionAPIKeySet: localVisionSet}
}

// handleGetHighlightConfig returns public provider settings and key status only.
func (s *server) handleGetHighlightConfig(w http.ResponseWriter, r *http.Request) {
	config, set, localVisionSet, err := s.highlightManager().LoadStatus(r.Context())
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(config, set, localVisionSet))
}

// handlePutHighlightConfig saves a new public version. Empty api_key retains
// the same provider's immutable revision; a provider switch requires a new key.
// Non-empty input creates a new encrypted revision chosen only by the server.
func (s *server) handlePutHighlightConfig(w http.ResponseWriter, r *http.Request) {
	manager := s.highlightManager()
	existing, err := manager.LoadPublic()
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	request := highlightConfigEnvelope{Config: existing}
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "高光配置解析失败: "+err.Error())
		return
	}
	if !highlightURLSaveAllowed(existing, request.Config, request.APIKey, request.LocalVisionAPIKey) {
		writeModelCapabilityError(w, "custom_model_url_disabled")
		return
	}
	if customHighlightRoute(request.Config) || (existing.Scoring == request.Config.Scoring && request.APIKey == "") {
		saved, err := manager.SaveIndependentSettings(request.Config)
		if err != nil {
			writeHighlightConfigError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, maskHighlightConfig(saved, saved.SecretRevision != "", saved.LocalVision.SecretRevision != ""))
		return
	}
	saved, err := manager.SaveCloudSettings(request.Config, request.APIKey)
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(saved, saved.SecretRevision != "", saved.LocalVision.SecretRevision != ""))
}

func (s *server) validateHighlightTaskStart(cfg *config.Config) error {
	if cfg.Highlight == nil {
		return fmt.Errorf("高光任务缺少固定的本地执行配置")
	}
	if cfg.Highlight.CenterExecution != nil || cfg.Highlight.ModelExecution == "center" || cfg.Highlight.ScoreRoute == "center" {
		return highlight.ErrCenterExecutionNotIntegrated
	}
	plaintext, err := s.highlightManager().ResolveSecret(context.Background(), *cfg.Highlight)
	if err != nil {
		return err
	}
	clear(plaintext)
	visionPlaintext, err := s.highlightManager().ResolveLocalVisionSecret(context.Background(), *cfg.Highlight)
	if err != nil {
		return err
	}
	clear(visionPlaintext)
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
