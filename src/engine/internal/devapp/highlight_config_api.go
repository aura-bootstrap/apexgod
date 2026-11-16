package devapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/highlight"
)

type highlightConfigEnvelope struct {
	Config    highlight.Config     `json:"config"`
	ConfigRef *highlight.ConfigRef `json:"config_ref,omitempty"`
	APIKey    string               `json:"api_key"`
	APIKeySet bool                 `json:"api_key_set"`
}

func (s *server) highlightManager() *highlight.ConfigManager {
	if s.highlightConfig != nil {
		return s.highlightConfig
	}
	root := s.cfgRoot()
	if s.highlightSecrets == nil {
		s.highlightSecrets = highlight.NewSecretStore(filepath.Join(root, "highlight-secrets"))
	}
	s.highlightConfig = highlight.NewConfigManager(root, s.highlightSecrets)
	return s.highlightConfig
}

func maskHighlightConfig(config highlight.Config, set bool) highlightConfigEnvelope {
	ref := config.Ref()
	return highlightConfigEnvelope{Config: config, ConfigRef: &ref, APIKeySet: set}
}

// handleGetHighlightConfig returns public provider settings and key status only.
func (s *server) handleGetHighlightConfig(w http.ResponseWriter, r *http.Request) {
	config, set, err := s.highlightManager().LoadStatus(r.Context())
	if err != nil {
		writeHighlightConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskHighlightConfig(config, set))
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
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "高光配置解析失败: "+err.Error())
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

func (s *server) validateHighlightTaskStart(cfg *config.Config) error {
	if len(cfg.Highlight) == 0 {
		return fmt.Errorf("高光任务缺少固定的本地执行配置")
	}
	// 启动闸门只判执行身份:schema2 快照的严格解码留给中心运行入口,
	// 这里用宽松探针,避免空壳 center_execution 触发解码错误。
	var probe struct {
		ModelExecution  string          `json:"model_execution"`
		ScoreRoute      string          `json:"score_route"`
		CenterExecution json.RawMessage `json:"center_execution"`
	}
	if err := json.Unmarshal(cfg.Highlight, &probe); err != nil {
		return fmt.Errorf("高光执行快照无效: %w", err)
	}
	if len(probe.CenterExecution) > 0 {
		return nil
	}
	if probe.ModelExecution != "center" || probe.ScoreRoute != "center" {
		return fmt.Errorf("%w: %s", ErrHighlightLegacySnapshotUnsupported, highlightLegacySnapshotMessage)
	}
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
