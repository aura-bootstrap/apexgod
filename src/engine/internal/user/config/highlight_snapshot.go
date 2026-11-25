package config

import (
	"encoding/json"
	"fmt"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/user/store"
)

// MarshalTaskSnapshot 保持普通任务旧投影不变；高光任务额外固化模式、目标
// 以及本地高光媒体/转写配置。服务器公开配置只能在 resolve 后另行原子写入。
// highlight.model 是本机执行档,只落 config.json,绝不进任务快照——执行身份
// 由 highlight_execution / highlight_center_execution 另行冻结。
func MarshalTaskSnapshot(c *Config, mode store.TaskMode, target int) ([]byte, error) {
	snapshot := *c
	snapshot.HighlightModel = nil
	local, err := MarshalLocal(&snapshot)
	if err != nil {
		return nil, err
	}
	if mode != store.TaskModeHighlight {
		return local, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(local, &object); err != nil {
		return nil, err
	}
	object["task_mode"], _ = json.Marshal(store.TaskModeHighlight)
	object["task_target"], _ = json.Marshal(target)
	return json.Marshal(object)
}

// SnapshotTaskMode 读取快照模式；缺失和空值均保持普通旧语义。
func SnapshotTaskMode(data []byte) (store.TaskMode, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return "", err
	}
	var mode string
	if raw, exists := object["task_mode"]; exists {
		if err := json.Unmarshal(raw, &mode); err != nil {
			return "", err
		}
	}
	return store.ParseTaskMode(mode)
}

// WithCenterSnapshotHighlightExecution 在首次分析前固化中心公开模型与高光管理器的
// 本机媒体设置；秘密仅以不可变 revision 引用。
func WithCenterSnapshotHighlightExecution(paramsJSON string, public HighlightConfig) (string, error) {
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(public.AnalysisChain)) {
		return "", fmt.Errorf("旧视觉或未知本地配置不能直接用于新任务")
	}
	if public.ModelExecution != string(domain.ModelExecutionCenter) || public.ScoreRoute != string(domain.ScoreRouteCenter) {
		return "", fmt.Errorf("高光快照必须显式使用 center/center")
	}
	ref := public.Ref()
	return withHighlightExecution(paramsJSON, HighlightExecutionSnapshot{
		Local: public.Local, Media: public.Media, Analysis: public.HighlightAnalysisCfg,
		ConfigRef: ref, AnalysisChain: public.AnalysisChain,
		AudioFeatureSchema: public.AudioFeatureSchema, PromptVersion: public.PromptVersion,
		ModelExecution: public.ModelExecution, ScoreRoute: public.ScoreRoute,
	})
}

func withHighlightExecution(paramsJSON string, execution HighlightExecutionSnapshot) (string, error) {
	rawExecution, err := MarshalHighlightExecution(execution)
	if err != nil {
		return "", err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return "", err
	}
	if object == nil {
		return "", domain.ErrCenterExecutionInvalid
	}
	if _, exists := object["highlight_center_execution"]; exists {
		return "", domain.ErrCenterExecutionInvalid
	}
	// 只接受由已知公开类型生成的执行域，旧执行域被整体替换而非逐字段合并。
	object["highlight_execution"] = rawExecution
	encoded, err := json.Marshal(object)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// WithCenterHighlightExecution serializes only the contract. It does not admit
// a task, check runtime availability, or enable an execution adapter. The old
// recovery API deliberately refuses this separate key until integration exists.
func WithCenterHighlightExecution(paramsJSON string, execution FrozenCenterExecution) (string, error) {
	raw, err := MarshalFrozenCenterExecution(execution)
	if err != nil {
		return "", err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return "", err
	}
	if object == nil {
		return "", domain.ErrCenterExecutionInvalid
	}
	if _, exists := object["highlight_execution"]; exists {
		return "", domain.ErrCenterExecutionInvalid
	}
	if existing, exists := object["highlight_center_execution"]; exists {
		frozen, err := DecodeFrozenCenterExecution(existing)
		if err != nil {
			return "", err
		}
		canonical, err := MarshalFrozenCenterExecution(frozen)
		if err != nil {
			return "", err
		}
		if string(canonical) != string(raw) {
			return "", domain.ErrCenterExecutionInvalid
		}
		return paramsJSON, nil
	}
	object["highlight_center_execution"] = raw
	encoded, err := json.Marshal(object)
	return string(encoded), err
}

// CenterHighlightExecutionFromTask is the explicit schema2 reader, never an
// implicit upgrade of historical highlight_execution data.
func CenterHighlightExecutionFromTask(paramsJSON string) (*FrozenCenterExecution, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return nil, err
	}
	raw, exists := object["highlight_center_execution"]
	if !exists {
		return nil, nil
	}
	if _, mixed := object["highlight_execution"]; mixed {
		return nil, domain.ErrCenterExecutionInvalid
	}
	snapshot, err := DecodeFrozenCenterExecution(raw)
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func DecodeCenterTaskLocal(data []byte) (*Config, error) {
	snapshot, err := CenterHighlightExecutionFromTask(string(data))
	if err != nil {
		return nil, err
	}
	mode, err := SnapshotTaskMode(data)
	if err != nil || snapshot == nil || mode != store.TaskModeHighlight {
		return nil, domain.ErrCenterExecutionInvalid
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	if _, exists := object["env"]; exists {
		return nil, domain.ErrCenterExecutionInvalid
	}
	delete(object, "highlight_center_execution")
	local := HighlightLocalCfg{SubtitleEnabled: snapshot.Media.SubtitleEnabled, SceneThreshold: snapshot.Media.SceneThreshold}
	media := HighlightMediaCfg{SubtitleEnabled: snapshot.Media.SubtitleEnabled, SceneThreshold: snapshot.Media.SceneThreshold}
	// 本地覆盖层(analysis/export)随快照持久化,运行时「服务器全量+本地恒胜」
	// 叠加需要它;local 仅保留历史快照兼容,media 以冻结 Media 为准,块内已存在的
	// local/media 必须一致。旧快照无此块,覆盖层为零,由调用方回落当前 config.json。
	// model 等未知键一律拒绝。
	block := struct {
		Local   HighlightLocalCfg            `json:"local"`
		Media   HighlightMediaCfg            `json:"media"`
		Quality *HighlightQualityOverrideCfg `json:"quality,omitempty"`
		Window  *HighlightWindowOverrideCfg  `json:"window,omitempty"`
		Export  *HighlightExportCfg          `json:"export,omitempty"`
	}{Local: local, Media: media}
	if raw, exists := object["highlight"]; exists {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
			return nil, domain.ErrCenterExecutionInvalid
		}
		var persisted struct {
			Local   HighlightLocalCfg            `json:"local"`
			Media   HighlightMediaCfg            `json:"media"`
			Quality *HighlightQualityOverrideCfg `json:"quality,omitempty"`
			Window  *HighlightWindowOverrideCfg  `json:"window,omitempty"`
			Export  *HighlightExportCfg          `json:"export,omitempty"`
		}
		if err := DecodeStrict(raw, &persisted); err != nil {
			return nil, domain.ErrCenterExecutionInvalid
		}
		if persisted.Local != (HighlightLocalCfg{}) && persisted.Local != local || (persisted.Media != (HighlightMediaCfg{}) && persisted.Media != media) {
			return nil, domain.ErrCenterExecutionInvalid
		}
		block.Quality, block.Window, block.Export = persisted.Quality, persisted.Window, persisted.Export
	}
	object["highlight"], err = json.Marshal(block)
	if err != nil {
		return nil, err
	}
	object["env"], err = json.Marshal(EnvCfg{})
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return nil, err
	}
	cfg, err := DecodeLocal(raw)
	if err != nil {
		return nil, err
	}
	cfg.Highlight.Local = local
	cfg.Highlight.Media = media
	return cfg, nil
}

// HighlightExecutionFromTask 读取任务公开执行快照；不存在表示尚未 resolve。
func HighlightExecutionFromTask(paramsJSON string) (*HighlightExecutionSnapshot, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return nil, err
	}
	// Returning nil here would let old callers resolve and run the current model.
	if _, exists := object["highlight_center_execution"]; exists {
		return nil, domain.ErrCenterExecutionInvalid
	}
	raw, exists := object["highlight_execution"]
	if !exists {
		return nil, nil
	}
	snapshot, err := DecodeHighlightExecution(raw)
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}
