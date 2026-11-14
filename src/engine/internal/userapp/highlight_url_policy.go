package userapp

import (
	"net/http"
	"strings"

	"fengshen-slicer/engine/internal/user/config"
)

const centerInventoryOnlyMessage = "当前版本暂停自定义 URL 模型接入，中心本期仅提供盘点，尚未接通模型推理；不会自动切换到云端。"

// ModelCapabilities is a fixed, public product boundary, not a feature flag.
type ModelCapabilities struct {
	CustomURLModelConfigurable bool   `json:"custom_url_model_configurable"`
	CenterInferenceAvailable   bool   `json:"center_inference_available"`
	Reason                     string `json:"reason"`
}

func CurrentModelCapabilities() ModelCapabilities {
	return ModelCapabilities{Reason: centerInventoryOnlyMessage}
}

func writeModelCapabilityError(w http.ResponseWriter, code string) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"code": code, "error": map[string]string{"code": code, "message": centerInventoryOnlyMessage}})
}

func customHighlightRoute(c config.HighlightConfig) bool {
	return strings.EqualFold(strings.TrimSpace(c.Scoring.Provider), "local") || c.ModelExecution == "local" || c.ScoreRoute == "loopback"
}

func highlightURLSaveAllowed(old, next config.HighlightConfig, key, visionKey string) bool {
	if old.LocalVision != next.LocalVision || strings.TrimSpace(visionKey) != "" || old.SecretRevision != next.SecretRevision {
		return false
	}
	if strings.TrimSpace(key) != "" {
		return false
	}
	// 执行身份是渠道代码常量。唯一允许的改写是历史档显式翻到完整内置常量,
	// 此时 scoring 与视觉开关由管理器重置为渠道默认,请求不得自带新值。
	if !config.HighlightIdentityRevisionAllowed(old, next) {
		return false
	}
	if config.HighlightIdentityRevised(old, next) {
		return true
	}
	return old.Scoring == next.Scoring && customHighlightRoute(old)
}

// handleModelCapabilities must be registered behind the engine's existing auth.
func (s *server) handleModelCapabilities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, CurrentModelCapabilities())
}
