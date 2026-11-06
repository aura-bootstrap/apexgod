package config

import (
	"encoding/json"
	"fmt"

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

// WithHighlightExecution 构造一次性、完整的公开执行快照。它不修改数据库；
// 调用方将返回值交给 store.UpdateParamsJSON，以单条 UPDATE 原子提交。
func WithHighlightExecution(paramsJSON string, public HighlightCfg, ref HighlightConfigRef) (string, error) {
	local, err := DecodeLocal([]byte(paramsJSON))
	if err != nil {
		return "", fmt.Errorf("高光任务本地快照无效: %w", err)
	}
	execution := HighlightExecutionSnapshot{
		Local: local.Highlight.Local, Analysis: public.Analysis,
		Scoring: public.Scoring, ConfigRef: ref,
	}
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
