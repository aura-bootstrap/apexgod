package userapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/config"
	integration "fengshen-slicer/engine/modelclient"
)

type highlightExportPolicyResolver func(context.Context, string, json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error)
type centerCapabilitiesReader func(context.Context) (integration.RuntimeCapabilities, error)
type centerTimbreReader func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error)

func centerTimbreSelection(cfg config.DedupCfg) domain.CenterTimbreConfig {
	return domain.CenterTimbreConfig{Separate: cfg.NeedsSeparation(), Convert: cfg.AudioTimbre.Enabled && cfg.VoiceConversion.Enabled}
}

func (s *server) readCenterTimbre(ctx context.Context, info json.RawMessage) (domain.CenterTimbreConfig, error) {
	if s.centerTimbreReader != nil {
		return s.centerTimbreReader(ctx, info)
	}
	if s.guard == nil {
		return domain.CenterTimbreConfig{}, errors.New("highlight_authorization_required")
	}
	core, _, err := s.guard.FetchCore(ctx, info)
	if err != nil {
		return domain.CenterTimbreConfig{}, err
	}
	defer cardkey.Zeroize(core)
	return centerTimbreSelection(core.Dedup), nil
}

type taskCreateRequest struct {
	TaskMode          string                  `json:"task_mode"`
	Name              string                  `json:"name"`
	SrcDir            string                  `json:"src_dir"`
	EpisodeRegex      string                  `json:"episode_regex"`
	EpisodeFiles      []string                `json:"episode_files"`
	MasterFile        string                  `json:"master_file"`
	OutDir            string                  `json:"out_dir"`
	OutName           string                  `json:"out_name"`
	Target            int                     `json:"target"`
	RunNow            bool                    `json:"run_now"`
	ModelExecution    string                  `json:"model_execution"`
	ExportDurationSec json.RawMessage         `json:"export_duration_sec"`
	ExportPolicyRef   *domain.ExportPolicyRef `json:"export_policy_ref"`
	Subtitle          *config.SubtitleOverlay `json:"subtitle"`
}

func decodeTaskCreate(w http.ResponseWriter, r *http.Request, req *taskCreateRequest) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		modelCenterError(w, 413, "request_invalid", "请求体过大或无法读取")
		return false
	}
	if json.NewDecoder(bytes.NewReader(raw)).Decode(req) != nil {
		writeErr(w, 400, "请求解析失败")
		return false
	}
	// Inspect the first object without changing historical trailing/unknown-field decoding.
	d := json.NewDecoder(bytes.NewReader(raw))
	token, _ := d.Token()
	center := req.ModelExecution == "center"
	hasExecution, hasExport, hasSubtitle := false, false, false
	if token == json.Delim('{') {
		for d.More() {
			key, e := d.Token()
			if e != nil {
				break
			}
			keyName, _ := key.(string)
			var value json.RawMessage
			if d.Decode(&value) != nil {
				break
			}
			switch keyName {
			case "model_execution":
				hasExecution = true
				var v string
				_ = json.Unmarshal(value, &v)
				center = center || v == "center"
			case "export_duration_sec", "export_policy_ref":
				hasExport = true
			case "subtitle":
				hasSubtitle = true
			}
		}
	}
	if center {
		if len(req.ExportDurationSec) > 0 {
			var seconds int
			if bytes.Equal(bytes.TrimSpace(req.ExportDurationSec), []byte("null")) || json.Unmarshal(req.ExportDurationSec, &seconds) != nil || seconds < 1 || seconds > 900 {
				modelCenterError(w, 422, "highlight_export_duration_invalid", "导出时长须为策略范围内的整数秒")
				return false
			}
		}
	}
	hasSubtitle = hasSubtitle || req.Subtitle != nil
	if center || hasSubtitle {
		if domain.DecodeCenterJSON(raw, req) != nil {
			modelCenterError(w, 400, "request_invalid", "字幕或中心请求包含重复、空值、未知字段或多余 JSON")
			return false
		}
	}
	if (hasExecution && req.ModelExecution != "center") || (hasExport && (!center || req.TaskMode != "highlight")) || (center && (req.ModelExecution != "center" || (req.TaskMode != "" && req.TaskMode != "standard" && req.TaskMode != "highlight"))) {
		modelCenterError(w, 422, "request_invalid", "中心执行仅支持普通或高光任务，导出策略仅适用于显式中心高光任务")
		return false
	}
	return true
}

func (s *server) resolveCenterExportPolicy(ctx context.Context, taskID string, taskInfo json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
	if s.highlightExportPolicyResolver != nil {
		return s.highlightExportPolicyResolver(ctx, taskID, taskInfo)
	}
	policy := domain.DraftExportPolicy()
	// 与高光配置页同源:服务器 highlight.export 作为 base,本地显式覆盖恒胜。
	// 离线或服务器未下发该域时保留原有 3..60 草稿,不改变离线创建语义。
	if s.highlightServerReader != nil || s.guard != nil {
		read := s.highlightServerReader
		if read == nil {
			read = func(ctx context.Context, info json.RawMessage) (*config.CoreProfile, error) {
				core, _, err := s.guard.FetchCore(ctx, info)
				return core, err
			}
		}
		core, readErr := read(ctx, taskInfo)
		if core != nil {
			if readErr == nil && core.Highlight.Export != nil {
				policy.ExportDurationSeconds = core.Highlight.Export.ExportDurationSeconds
			}
			cardkey.Zeroize(core)
		}
	}
	if local, err := s.loadConfig(); err == nil && local.HighlightExportOverride != nil {
		policy.ExportDurationSeconds = local.HighlightExportOverride.ExportDurationSeconds
	}
	_, hash, err := domain.CanonicalExportPolicy(policy)
	if err != nil {
		return highlightapi.ExportPolicyResolveResponse{}, err
	}
	return highlightapi.ExportPolicyResolveResponse{
		Policy:    policy,
		PolicyRef: domain.ExportPolicyRef{Kind: "highlight_export", Version: 1, SHA256: hash},
	}, nil
}

func writeCenterPolicyError(w http.ResponseWriter, err error) {
	var coded *cardkey.CodedError
	if errors.As(err, &coded) {
		modelCenterError(w, http.StatusForbidden, coded.Code, "高光设备授权失败")
		return
	}
	var apiErr *highlightapi.Error
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden {
		modelCenterError(w, 403, string(apiErr.Code), "高光授权失败")
		return
	}
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
		modelCenterError(w, 401, string(apiErr.Code), "高光授权失败")
		return
	}
	modelCenterError(w, 503, "highlight_export_policy_missing", "高光导出策略不可用或授权未完成")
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
func freezeCenterHighlight(public config.HighlightConfig, policy highlightapi.ExportPolicyResolveResponse, seconds int, caps integration.RuntimeCapabilities, timbre domain.CenterTimbreConfig) (config.FrozenCenterExecution, string) {
	// 独立本地视觉直连已整域删除;音频文本链恒不启用视觉复核(服务端亦拒绝
	// vision_enabled),中心 highlight.vision 绑定与 pipeline 复核路径保留不变。
	frozen := config.FrozenCenterExecution{Schema: 2, AnalysisChain: public.AnalysisChain, AudioFeatureSchema: public.AudioFeatureSchema, PromptVersion: public.PromptVersion, ModelExecution: "center", ScoreRoute: "center", Analysis: public.HighlightAnalysisCfg, Media: config.CenterMediaConfig{SubtitleEnabled: public.Media.SubtitleEnabled, SceneThreshold: public.Media.SceneThreshold}, VisionEnabled: false, Export: domain.FrozenExport{DurationSec: seconds, Policy: policy.Policy, PolicyRef: policy.PolicyRef}}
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
		frozen.Bindings = append(frozen.Bindings, config.CenterExecutionBinding{Binding: *found.Binding, Component: *found.Component})
	}
	if frozen.Validate() != nil {
		return frozen, "highlight_center_execution_invalid"
	}
	return frozen, ""
}

// applyLocalHighlightOverlay 把用户版本地高光覆盖层(config.json,剪辑页同款层级
// 叠加)叠加到公开高光配置:本地非零字段恒胜服务器/base 同名字段,成片时长上下限
// 本地覆盖。创建时用于冻结记录;运行时由 applyRuntimeHighlightOverrides 按每次
// 运行的服务器全量下发重新叠加,执行不以创建时冻结值为准。
func (s *server) applyLocalHighlightOverlay(public config.HighlightConfig) config.HighlightConfig {
	local, err := s.loadConfig()
	if err != nil {
		return public
	}
	public.HighlightAnalysisCfg = config.ApplyHighlightLocalOverride(public.HighlightAnalysisCfg, local.HighlightOverride)
	if local.HighlightExportOverride != nil {
		export := *local.HighlightExportOverride
		public.Export = &export
	}
	return public
}

func (s *server) prepareCenterHighlight(w http.ResponseWriter, r *http.Request, req taskCreateRequest) (*config.FrozenCenterExecution, bool) {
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
	// 调参与媒体 base 取服务器下发/代码默认,档案只供身份与凭据;再叠 config.json 覆盖。
	public.HighlightAnalysisCfg, public.Media = s.highlightServerBase(r.Context(), id, info)
	public = s.applyLocalHighlightOverlay(public)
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
					frozen.Bindings = append(frozen.Bindings, config.CenterExecutionBinding{Binding: remove.Binding, Component: remove.Component})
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
