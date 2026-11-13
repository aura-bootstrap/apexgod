package devapp

import (
	"net/http"
	"strings"

	"fengshen-slicer/engine/internal/dev/highlight"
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

func customHighlightRoute(c highlight.Config) bool {
	return strings.EqualFold(strings.TrimSpace(c.Scoring.Provider), "local") || c.ModelExecution == "local" || c.ScoreRoute == "loopback"
}

func highlightURLSaveAllowed(old, next highlight.Config, key, visionKey string) bool {
	if old.LocalVision != next.LocalVision || strings.TrimSpace(visionKey) != "" {
		return false
	}
	// Older UI payloads clear this server-owned reference on a cloud provider
	// switch. Accept only that empty value, never a caller-selected revision.
	// SaveCloudSettings requires a new key before changing providers.
	cloudProviderSwitch := !customHighlightRoute(old) && !customHighlightRoute(next) &&
		(old.Scoring.Provider == "volcano" || old.Scoring.Provider == "deepseek") &&
		(next.Scoring.Provider == "volcano" || next.Scoring.Provider == "deepseek") &&
		old.Scoring.Provider != next.Scoring.Provider
	if old.SecretRevision != next.SecretRevision && !(cloudProviderSwitch && next.SecretRevision == "") {
		return false
	}
	leavingLocal := customHighlightRoute(old) && !customHighlightRoute(next) && next.ModelExecution == "cloud" && old.SecretRevision == "" && !old.LocalVision.Enabled && old.LocalVision.SecretRevision == ""
	if !leavingLocal && (old.ModelExecution != next.ModelExecution || old.ScoreRoute != next.ScoreRoute) {
		return false
	}
	// 链/特征 schema/提示词版本是本地分析设定：本地→本地允许编辑（管理版同
	// 语义）；云端配置仍冻结这些受保护字段，防止静默切换执行链。
	bothLocal := customHighlightRoute(old) && customHighlightRoute(next)
	if !leavingLocal && !bothLocal && (old.AnalysisChain != next.AnalysisChain || old.AudioFeatureSchema != next.AudioFeatureSchema || old.PromptVersion != next.PromptVersion) {
		return false
	}
	if !leavingLocal && (customHighlightRoute(old) || customHighlightRoute(next)) {
		return customHighlightRoute(old) && old.Scoring == next.Scoring && strings.TrimSpace(key) == ""
	}
	if next.Scoring.Provider != "volcano" && next.Scoring.Provider != "deepseek" {
		return false
	}
	// An unchanged historical endpoint is retained byte-for-byte. Only an explicit
	// provider change to its built-in endpoint may introduce a different address.
	if next.Scoring.BaseURL != old.Scoring.BaseURL {
		canonical := map[string]string{"volcano": highlight.VolcanoBaseURL, "deepseek": highlight.DeepSeekBaseURL}
		return old.Scoring.Provider != next.Scoring.Provider && next.Scoring.BaseURL == canonical[next.Scoring.Provider]
	}
	return true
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
