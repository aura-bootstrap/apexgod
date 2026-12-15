package devapp

// 中心高光创建链(移植自用户版 userapp/highlight_center_create.go)。
// 运行逻辑与用户版一致:schema2 冻结契约、能力/绑定逐项门禁、导出策略引用校验。
// 配置逻辑与管理版一致:导出策略与高光分析参数全部取自本机 config.json highlight
// 域(highlightManager),音色选择取自本地参数库;全程零远端,不回落旧模型路径。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/paramlock"
	integration "fengshen-slicer/engine/modelclient"
)

type centerCapabilitiesReader func(context.Context) (integration.RuntimeCapabilities, error)
type centerTimbreReader func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error)

func centerTimbreSelection(cfg config.DedupCfg) domain.CenterTimbreConfig {
	return domain.CenterTimbreConfig{Separate: cfg.NeedsSeparation(), Convert: cfg.AudioTimbre.Enabled && cfg.VoiceConversion.Enabled}
}

// readCenterTimbre 与用户版同语义,只是参数来源换成本地参数库(用户版经
// guard.FetchCore 取服务端下发参数)。读取后立即清零秘方域,绝不落盘。
func (s *server) readCenterTimbre(ctx context.Context, info json.RawMessage) (domain.CenterTimbreConfig, error) {
	if s.centerTimbreReader != nil {
		return s.centerTimbreReader(ctx, info)
	}
	if err := s.localAuthReady(ctx); err != nil {
		return domain.CenterTimbreConfig{}, err
	}
	var ti map[string]any
	if err := json.Unmarshal(info, &ti); err != nil {
		return domain.CenterTimbreConfig{}, err
	}
	core, _, err := s.paramsForClient(paramlock.ClientVersionFrom(ti))
	if err != nil {
		return domain.CenterTimbreConfig{}, err
	}
	defer func() { *core = config.CoreProfile{} }()
	return centerTimbreSelection(core.Dedup), nil
}

// resolveCenterExportPolicy 就地签发导出策略:开发版没有远端策略签发方,
// config.json highlight.export 是唯一策略来源。创建向导读取时自动落版现有配置;
// 直接创建请求仍不产生配置写副作用。
func (s *server) resolveCenterExportPolicy(ctx context.Context, taskID string, taskInfo json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		return highlightapi.ExportPolicyResolveResponse{}, err
	}
	if public.Version < 1 {
		if taskID != "highlight-export-policy-preview" {
			return highlightapi.ExportPolicyResolveResponse{}, errors.New("highlight_export_policy_missing")
		}
		public, _, err = s.highlightManager().Save(ctx, public, "")
		if err != nil {
			return highlightapi.ExportPolicyResolveResponse{}, err
		}
	}
	policy := domain.DraftExportPolicy()
	if public.Export != nil {
		policy = domain.ExportPolicy{Schema: 1, ExportDurationSeconds: public.Export.ExportDurationSeconds}
	}
	_, hash, err := domain.CanonicalExportPolicy(policy)
	if err != nil {
		return highlightapi.ExportPolicyResolveResponse{}, err
	}
	return highlightapi.ExportPolicyResolveResponse{
		Policy:    policy,
		PolicyRef: domain.ExportPolicyRef{Kind: "highlight_export", Version: public.Version, SHA256: hash},
	}, nil
}

// writeCenterPolicyError 本地语境错误映射:本地授权失败→403(文案同用户版
// 设备授权分支),其余一律 503 highlight_export_policy_missing,不泄露内部细节。
func writeCenterPolicyError(w http.ResponseWriter, err error) {
	if errors.Is(err, cardkey.ErrLocalAuthNoKey) || errors.Is(err, cardkey.ErrLocalAuthNotActivated) || errors.Is(err, cardkey.ErrLocalAuthDeviceMismatch) {
		modelCenterError(w, http.StatusForbidden, "highlight_authorization_required", "高光设备授权失败")
		return
	}
	modelCenterError(w, 503, "highlight_export_policy_missing", "高光导出策略不可用或授权未完成")
}

// withClientVer 序列化本地 task_info 并补客户端版本字段(与用户版同口径);
// 开发版只用于本地参数库锁定线路由,绝不上报远端。
func withClientVer(ti map[string]any) json.RawMessage {
	if appVersion != "" {
		ti["ver"] = appVersion
	}
	raw, _ := json.Marshal(ti)
	return raw
}

func (s *server) handleHighlightExportPolicy(w http.ResponseWriter, r *http.Request) {
	if !modelCenterRequest(w, r, http.MethodGet) {
		return
	}
	const id = "highlight-export-policy-preview"
	info := withClientVer(map[string]any{"band": true, "target": 1, "task_mode": "highlight", "task_id": id})
	policy, err := s.resolveCenterExportPolicy(r.Context(), id, info)
	if err != nil {
		writeCenterPolicyError(w, err)
		return
	}
	if policy.Validate() != nil {
		writeCenterPolicyError(w, errors.New("invalid policy"))
		return
	}
	writeJSON(w, 200, policy)
}

func (s *server) readCenterCapabilities(ctx context.Context) (integration.RuntimeCapabilities, error) {
	if s.centerCapabilitiesReader != nil {
		return s.centerCapabilitiesReader(ctx)
	}
	client, err := s.modelCenter()
	if err != nil {
		return integration.RuntimeCapabilities{}, err
	}
	return client.RuntimeCapabilities(ctx)
}

// freezeCenterHighlight copies only the schema2 allowlist, never historical model paths.
// 与用户版逐字同构;public 源是本机 ConfigManager(配置逻辑=管理版),不含服务器基。
func freezeCenterHighlight(public highlight.Config, policy highlightapi.ExportPolicyResolveResponse, seconds int, caps integration.RuntimeCapabilities, timbre domain.CenterTimbreConfig) (highlight.FrozenCenterExecution, string) {
	// 独立本地视觉直连已整域删除;音频文本链恒不启用视觉复核(服务端亦拒绝
	// vision_enabled),中心 highlight.vision 绑定与 pipeline 复核路径保留不变。
	frozen := highlight.FrozenCenterExecution{Schema: 2, AnalysisChain: public.AnalysisChain, AudioFeatureSchema: public.AudioFeatureSchema, PromptVersion: public.PromptVersion, ModelExecution: "center", ScoreRoute: "center", Analysis: public.HighlightAnalysisCfg, Media: highlight.CenterMediaConfig{SubtitleEnabled: public.Media.SubtitleEnabled, SceneThreshold: public.Media.SceneThreshold}, VisionEnabled: false, Export: domain.FrozenExport{DurationSec: seconds, Policy: policy.Policy, PolicyRef: policy.PolicyRef}}
	frozen.Timbre = timbre
	if public.Export != nil {
		override := public.Export.ExportDurationSeconds
		frozen.ExportOverride = &override
	}
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(public.AnalysisChain)) || domain.ValidateAnalysisVersions(domain.AnalysisChain(public.AnalysisChain), public.AudioFeatureSchema, public.PromptVersion) != nil {
		return frozen, "center_protocol_unsupported"
	}
	if caps.Schema != 1 {
		return frozen, "center_identity_unconfirmed"
	}
	scenes := []string{"highlight.transcribe", "highlight.score"}
	if timbre.Separate {
		scenes = append(scenes, "timbre.separate")
	}
	if timbre.Convert {
		scenes = append(scenes, "timbre.convert")
	}
	for _, scene := range scenes {
		var found *integration.RuntimeCapability
		for i := range caps.Capabilities {
			if caps.Capabilities[i].Scene == scene {
				if found != nil {
					return frozen, "center_binding_stale"
				}
				found = &caps.Capabilities[i]
			}
		}
		if found == nil || found.State == integration.CapabilityMissingBinding || found.Binding == nil {
			return frozen, "center_binding_missing"
		}
		if found.Binding.Scene != scene || found.Binding.Validate() != nil {
			return frozen, "center_binding_stale"
		}
		if found.State == integration.CapabilityMissingComponent || found.Component == nil {
			return frozen, "center_component_missing"
		}
		if found.State == integration.CapabilityIncompatible {
			return frozen, "center_model_incompatible"
		}
		if found.State != integration.CapabilityAvailable && found.State != integration.CapabilityBusy {
			return frozen, "center_runtime_unavailable"
		}
		expected, protocol := "llama-runtime", domain.CenterLlamaProtocol
		if scene == "highlight.transcribe" {
			expected, protocol = "whisper-batch", domain.CenterWhisperBatchProtocol
			if public.AnalysisChain == string(domain.AnalysisChainAudioTextStreamV1) {
				expected, protocol = "whisper-stream", domain.CenterWhisperStreamProtocol
			}
		}
		if scene == "timbre.separate" {
			expected, protocol = "demucs-runner", domain.CenterDemucsCLIProtocol
		}
		if scene == "timbre.convert" {
			expected, protocol = "seedvc-runner", domain.CenterSeedVCCLIProtocol
		}
		if found.Component.ID != expected || found.Component.Validate(scene) != nil {
			return frozen, "center_component_missing"
		}
		if found.Component.Protocol != protocol {
			return frozen, "center_protocol_unsupported"
		}
		if scene == "highlight.transcribe" {
			if found.VADEnabled == nil {
				return frozen, "center_protocol_unsupported"
			}
			if *found.VADEnabled && !integration.WhisperVADSupported(*found.Component) {
				return frozen, "center_whisper_vad_unsupported"
			}
			frozen.VADEnabled = *found.VADEnabled
		}
		frozen.Bindings = append(frozen.Bindings, highlight.CenterExecutionBinding{Binding: *found.Binding, Component: *found.Component})
	}
	if frozen.Validate() != nil {
		return frozen, "highlight_center_execution_invalid"
	}
	return frozen, ""
}

// prepareCenterHighlight 与用户版逐字同构,仅两处本地化接缝:
//  1. 策略来自 resolveCenterExportPolicy(本机 config.json highlight.export);
//  2. public 直接取 ConfigManager.LoadPublic()——本地配置即唯一真值,没有
//     「服务器基 + 本地覆盖」双层(用户版 highlightServerBase/applyLocalHighlightOverlay
//     的服务器基语义在开发版不存在)。
func (s *server) prepareCenterHighlight(w http.ResponseWriter, r *http.Request, req devTaskCreateRequest) (*highlight.FrozenCenterExecution, bool) {
	if req.ExportPolicyRef == nil || req.ExportPolicyRef.Validate() != nil {
		modelCenterError(w, 422, "highlight_export_policy_changed", "中心高光任务需要有效的策略引用")
		return nil, false
	}
	const id = "highlight-center-create"
	info := withClientVer(map[string]any{"band": true, "target": req.Target, "task_mode": "highlight", "task_id": id, "model_execution": "center"})
	policy, err := s.resolveCenterExportPolicy(r.Context(), id, info)
	if err != nil {
		writeCenterPolicyError(w, err)
		return nil, false
	}
	if policy.Validate() != nil {
		writeCenterPolicyError(w, errors.New("invalid policy"))
		return nil, false
	}
	if *req.ExportPolicyRef != policy.PolicyRef {
		writeJSON(w, 409, map[string]any{"error": map[string]string{"code": "highlight_export_policy_changed", "message": "导出策略已变化，请保留输入并明确重试"}, "policy": policy.Policy, "policy_ref": policy.PolicyRef})
		return nil, false
	}
	seconds := policy.Policy.ExportDurationSeconds.Default
	if len(req.ExportDurationSec) > 0 {
		if json.Unmarshal(req.ExportDurationSec, &seconds) != nil {
			modelCenterError(w, 422, "highlight_export_duration_invalid", "导出时长须为整数秒")
			return nil, false
		}
	}
	limits := policy.Policy.ExportDurationSeconds
	if seconds < limits.Min || seconds > limits.Max {
		modelCenterError(w, 422, "highlight_export_duration_invalid", "导出时长不在当前策略范围内")
		return nil, false
	}
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		writeHighlightConfigError(w, err)
		return nil, false
	}
	if err := s.ensureCenter(r.Context()); err != nil {
		code, message := modelCenterDiagnostic(err)
		modelCenterError(w, 503, code, message)
		return nil, false
	}
	caps, err := s.readCenterCapabilities(r.Context())
	if err != nil {
		code, message := modelCenterDiagnostic(err)
		modelCenterError(w, 503, code, message)
		return nil, false
	}
	timbre, err := s.readCenterTimbre(r.Context(), info)
	if err != nil {
		writeCenterPolicyError(w, err)
		return nil, false
	}
	frozen, code := freezeCenterHighlight(public, policy, seconds, caps, timbre)
	if code == "" {
		if local, loadErr := s.loadConfig(); loadErr == nil {
			if mode := local.Subtitle.ProcessorConfig().Mode; mode == "remove" || mode == "remaster" {
				remove, removeErr := requiredSubtitleCapability(caps, integration.SceneSubtitleRemove, "vsr-runner", integration.SubtitleRemoveProtocol)
				if removeErr != nil {
					code = "center_binding_missing"
				} else {
					frozen.Bindings = append(frozen.Bindings, highlight.CenterExecutionBinding{Binding: remove.Binding, Component: remove.Component})
					if frozen.Validate() != nil {
						code = "highlight_center_execution_invalid"
					}
				}
			}
		}
	}
	if code != "" {
		modelCenterError(w, 503, code, "中心执行契约或所需能力不可用，尚未执行推理")
		return nil, false
	}
	return &frozen, true
}
