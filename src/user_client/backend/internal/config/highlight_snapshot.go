package config

import (
	"encoding/json"
	"fmt"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/internal/store"
)

// MarshalTaskSnapshot 保持普通任务旧投影不变；高光任务额外固化模式、目标
// 以及本地高光媒体/转写配置。服务器公开配置只能在 resolve 后另行原子写入。
func MarshalTaskSnapshot(c *Config, mode store.TaskMode, target int) ([]byte, error) {
	local, err := MarshalLocal(c)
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
	// 只接受由已知公开类型生成的执行域，旧执行域被整体替换而非逐字段合并。
	object["highlight_execution"] = rawExecution
	encoded, err := json.Marshal(object)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// HighlightExecutionFromTask 读取任务公开执行快照；不存在表示尚未 resolve。
func HighlightExecutionFromTask(paramsJSON string) (*HighlightExecutionSnapshot, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return nil, err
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
