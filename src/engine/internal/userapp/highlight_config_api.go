package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"

	"fengshen-slicer/engine/highlight/secret"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/config"
)

type highlightServerReader func(context.Context, json.RawMessage) (*config.CoreProfile, error)

type highlightConfigEnvelope struct {
	Config    config.HighlightConfig     `json:"config"`
	ConfigRef *config.HighlightConfigRef `json:"config_ref,omitempty"`
	APIKey    string                     `json:"api_key"`
	APIKeySet bool                       `json:"api_key_set"`
}

func (s *server) highlightManager() *config.HighlightConfigManager {
	if s.highlightConfig != nil {
		return s.highlightConfig
	}
	root := s.cfgRoot()
	if s.highlightSecrets == nil {
		s.highlightSecrets = secret.NewSecretStore(filepath.Join(root, "highlight-secrets"))
	}
	s.highlightConfig = config.NewHighlightConfigManager(root, s.highlightSecrets)
	return s.highlightConfig
}

func maskHighlightConfig(public config.HighlightConfig, set bool) highlightConfigEnvelope {
	ref := public.Ref()
	return highlightConfigEnvelope{Config: public, ConfigRef: &ref, APIKeySet: set}
}

// handleGetHighlightConfig exposes public settings and key status only; there is
// intentionally no endpoint that reveals a saved plaintext credential.
func (s *server) handleGetHighlightConfig(w http.ResponseWriter, r *http.Request) {
	public, set, err := s.highlightManager().LoadStatus(r.Context())
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(public, set))
}

// handleGetHighlightServerConfig 只回显授权服务器本次 verify-task 下发的原始
// highlight 域；不读取或改写本机高光模型配置，也不把服务器初始值落入 config.json。
func (s *server) handleGetHighlightServerConfig(w http.ResponseWriter, r *http.Request) {
	if s.highlightServerReader == nil && s.guard == nil {
		modelCenterError(w, http.StatusForbidden, "highlight_authorization_required", "设备授权缺失")
		return
	}
	info := withClientVer(map[string]any{"band": true, "target": 1, "task_mode": "highlight", "task_id": "highlight-server-config"})
	read := s.highlightServerReader
	if read == nil {
		read = func(ctx context.Context, info json.RawMessage) (*config.CoreProfile, error) {
			core, _, err := s.guard.FetchCore(ctx, info)
			return core, err
		}
	}
	core, err := read(r.Context(), info)
	if err != nil || core == nil {
		var coded *cardkey.CodedError
		if errors.As(err, &coded) {
			modelCenterError(w, http.StatusForbidden, coded.Code, "服务器高光配置授权失败")
			return
		}
		modelCenterError(w, http.StatusServiceUnavailable, "highlight_server_config_unavailable", "服务器高光配置暂不可用")
		return
	}
	defer cardkey.Zeroize(core)
	writeJSON(w, http.StatusOK, core.Highlight)
}

// handlePutHighlightConfig saves a new public version of the editable local
// subset. Execution identity is converged to channel code constants by the
// manager; cloud provider editing no longer exists and historical cloud
// archives stay read-only.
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
	if !highlightURLSaveAllowed(existing, request.Config, request.APIKey) {
		modelCenterError(w, http.StatusUnprocessableEntity, "custom_model_url_disabled", "模型推理一律经客户端模型中心，不接受自定义模型地址或直连配置")
		return
	}
	saved, err := manager.SaveIndependentSettings(request.Config)
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(saved, saved.SecretRevision != ""))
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
