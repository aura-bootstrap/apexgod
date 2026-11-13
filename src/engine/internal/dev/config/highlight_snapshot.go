package config

// 高光任务快照:执行策略仍来自 dataRoot 的 highlightManager(不进本地参数库),
// 但七域切片参数与普通任务一样取自参数库。键名沿用旧全量快照的 "highlight",
// 使新旧快照的高光读回路径一致。

import (
	"encoding/json"
	"fmt"

	"fengshen-slicer/engine/internal/dev/highlight"
)

// WithHighlightExecution 把高光执行快照挂到本地投影上。
func WithHighlightExecution(local []byte, exec *highlight.Config) ([]byte, error) {
	if exec == nil {
		return local, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(local, &object); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(exec)
	if err != nil {
		return nil, err
	}
	object["highlight"] = raw
	return json.Marshal(object)
}

// HighlightExecutionFromTask 从任务快照读回高光执行策略;不存在返回 nil(普通任务)。
func HighlightExecutionFromTask(paramsJSON string) (*highlight.Config, error) {
	if paramsJSON == "" {
		return nil, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return nil, err
	}
	raw, exists := object["highlight"]
	if !exists {
		return nil, nil
	}
	var exec highlight.Config
	if err := json.Unmarshal(raw, &exec); err != nil {
		return nil, fmt.Errorf("高光执行快照无效: %w", err)
	}
	return &exec, nil
}
