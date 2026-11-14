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

// WithHighlightExecution 保留旧完整快照的原始构造格式，仅供 legacy 续跑
// 与兼容测试。新云端任务必须使用 WithCloudHighlightExecution。
// 调用方将返回值交给 store.UpdateParamsJSON，以单条 UPDATE 原子提交。
func WithHighlightExecution(paramsJSON string, public HighlightCfg, ref HighlightConfigRef) (string, error) {
	local, err := DecodeLocal([]byte(paramsJSON))
	if err != nil {
		return "", fmt.Errorf("高光任务本地快照无效: %w", err)
	}
	return withHighlightExecution(paramsJSON, HighlightExecutionSnapshot{
		Local: local.Highlight.Local, Analysis: public.Analysis,
		Scoring: public.Scoring, ConfigRef: ref,
	})
}

// WithLocalHighlightExecution 在首次分析前固化本地公开模型与高光管理器的
// 本机媒体/转写设置；本机路径不参与 canonical 哈希，秘密仅以不可变 revision 引用。
func WithLocalHighlightExecution(paramsJSON string, public HighlightConfig) (string, error) {
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(public.AnalysisChain)) {
		return "", fmt.Errorf("旧视觉或未知本地配置不能直接用于新任务")
	}
	if public.ModelExecution != string(domain.ModelExecutionLocal) || public.ScoreRoute != string(domain.ScoreRouteLoopback) {
		return "", fmt.Errorf("本地高光快照必须显式使用 local/loopback")
	}
	ref := public.Ref()
	return withHighlightExecution(paramsJSON, HighlightExecutionSnapshot{
		Local: public.Local, Analysis: public.Analysis, Scoring: public.Scoring,
		ConfigRef: ref, AnalysisChain: public.AnalysisChain,
		AudioFeatureSchema: public.AudioFeatureSchema, PromptVersion: public.PromptVersion,
		ModelExecution: public.ModelExecution, ScoreRoute: public.ScoreRoute,
		LocalConfigVersion: public.Version, LocalConfigSHA256: ref.SHA256,
		LocalVision: public.LocalVision,
	})
}

// WithCloudHighlightExecution 固化 Highlight API resolve 返回的音频文本公开
// 配置和服务器 ConfigRef。服务器秘密 revision 不会被当成本机 DPAPI revision。
func WithCloudHighlightExecution(paramsJSON string, public HighlightConfig, local HighlightLocalCfg, ref HighlightConfigRef) (string, error) {
	if !domain.IsAudioTextAnalysis(domain.AnalysisChain(public.AnalysisChain)) {
		return "", fmt.Errorf("旧视觉或未知云端配置不能直接用于新任务")
	}
	public.Local = local
	public.Version = ref.Version
	public.SecretRevision = ""
	public.LocalVision = HighlightLocalVisionCfg{}
	if public.ModelExecution != string(domain.ModelExecutionCloud) || public.ScoreRoute != string(domain.ScoreRouteHighlightAPI) {
		return "", fmt.Errorf("云端高光快照必须显式使用 cloud/highlight_api")
	}
	return withHighlightExecution(paramsJSON, HighlightExecutionSnapshot{
		Local: public.Local, Analysis: public.Analysis, Scoring: public.Scoring,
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
		return "", ErrHighlightCenterExecutionNotIntegrated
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
	for _, field := range []string{"highlight", "env"} {
		if _, exists := object[field]; exists {
			return nil, domain.ErrCenterExecutionInvalid
		}
	}
	delete(object, "highlight_center_execution")
	local := HighlightLocalCfg{SubtitleEnabled: snapshot.Media.SubtitleEnabled, SceneThreshold: snapshot.Media.SceneThreshold}
	object["highlight"], err = json.Marshal(struct {
		Local HighlightLocalCfg `json:"local"`
	}{Local: local})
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
		return nil, ErrHighlightCenterExecutionNotIntegrated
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
