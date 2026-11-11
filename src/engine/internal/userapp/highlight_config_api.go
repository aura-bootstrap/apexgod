package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"fengshen-slicer/generation_server/highlight/secret"
	"fengshen-slicer/engine/internal/user/config"
)

type highlightConfigEnvelope struct {
	Config               config.HighlightConfig     `json:"config"`
	ConfigRef            *config.HighlightConfigRef `json:"config_ref,omitempty"`
	APIKey               string                     `json:"api_key"`
	APIKeySet            bool                       `json:"api_key_set"`
	LocalVisionAPIKey    string                     `json:"local_vision_api_key"`
	LocalVisionAPIKeySet bool                       `json:"local_vision_api_key_set"`
}

func (s *server) highlightManager() *config.HighlightConfigManager {
	if s.highlightConfig != nil {
		return s.highlightConfig
	}
	root := s.exeDir
	if root == "" {
		root = filepath.Dir(s.cfgPath)
	}
	if s.highlightSecrets == nil {
		s.highlightSecrets = secret.NewSecretStore(filepath.Join(root, "highlight-secrets"))
	}
	s.highlightConfig = config.NewHighlightConfigManager(root, s.highlightSecrets)
	return s.highlightConfig
}

func maskHighlightConfig(public config.HighlightConfig, set, localVisionSet bool) highlightConfigEnvelope {
	ref := public.Ref()
	return highlightConfigEnvelope{Config: public, ConfigRef: &ref, APIKeySet: set, LocalVisionAPIKeySet: localVisionSet}
}

// handleGetHighlightConfig exposes public settings and key status only; there is
// intentionally no endpoint that reveals a saved plaintext credential.
func (s *server) handleGetHighlightConfig(w http.ResponseWriter, r *http.Request) {
	public, set, localVisionSet, err := s.highlightManager().LoadStatus(r.Context())
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(public, set, localVisionSet))
}

func (s *server) resolveHighlightCloudProjection(ctx context.Context) (config.HighlightConfig, config.HighlightConfigRef, error) {
	if s.guard == nil {
		return config.HighlightConfig{}, config.HighlightConfigRef{}, errors.New("云端高光配置需要有效的设备授权")
	}
	client, err := newHighlightAPIClient()
	if err != nil {
		return config.HighlightConfig{}, config.HighlightConfigRef{}, err
	}
	const taskID = "highlight-config-preview"
	taskInfo, err := json.Marshal(map[string]any{
		"band": true, "target": 1, "task_mode": "highlight", "task_id": taskID, "ver": appVersion,
	})
	if err != nil {
		return config.HighlightConfig{}, config.HighlightConfigRef{}, err
	}
	resolved, err := client.Resolve(ctx, taskID, appVersion, nil, func(ctx context.Context) (json.RawMessage, error) {
		return s.guard.HighlightEnvelope(ctx, taskInfo)
	})
	if err != nil {
		return config.HighlightConfig{}, config.HighlightConfigRef{}, err
	}
	public, err := publicHighlightConfig(resolved.Config)
	if err != nil {
		return config.HighlightConfig{}, config.HighlightConfigRef{}, err
	}
	return public, config.HighlightConfigRef(resolved.ConfigRef), nil
}

func (s *server) handleResolveHighlightCloudConfig(w http.ResponseWriter, r *http.Request) {
	resolver := s.highlightCloudProjection
	if resolver == nil {
		resolver = s.resolveHighlightCloudProjection
	}
	public, ref, err := resolver(r.Context())
	if err != nil {
		writeErr(w, http.StatusBadGateway, "云端高光公开配置读取失败: "+highlightErrorMessage(err))
		return
	}
	writeJSON(w, http.StatusOK, highlightConfigEnvelope{Config: public, ConfigRef: &ref})
}

// handlePutHighlightConfig saves a new public version. Empty local api_key
// retains the previous revision; cloud configurations never accept a local key.
func (s *server) handlePutHighlightConfig(w http.ResponseWriter, r *http.Request) {
	manager := s.highlightManager()
	existing, err := manager.LoadPublic()
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	request := highlightConfigEnvelope{Config: existing}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeErr(w, http.StatusBadRequest, "高光配置解析失败: "+err.Error())
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "高光配置包含多个 JSON 值")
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

func writeHighlightConfigError(w http.ResponseWriter, err error) {
	var fieldErr config.FieldError
	switch {
	case errors.As(err, &fieldErr):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, secret.ErrSecretUnavailable):
		writeErr(w, http.StatusServiceUnavailable, "本机高光密钥存储不可用: "+err.Error())
	default:
		writeErr(w, http.StatusUnprocessableEntity, "高光配置保存或启动校验失败: "+err.Error())
	}
}
