package config

// 高光任务快照:执行策略仍来自 dataRoot 的 highlightManager(不进本地参数库),
// 但七域切片参数与普通任务一样取自参数库。键名沿用旧全量快照的 "highlight",
// 使新旧快照的高光读回路径一致。执行档以原始 JSON 传递,严格解码在 dev/highlight。
// 中心高光任务改用独立键 highlight_center_execution(schema2 契约),与旧
// highlight 执行域互斥;契约类型与严格校验在 dev/highlight(FrozenCenterExecution),
// 本文件只做键位装配与本地投影还原,避免 dev/config→dev/highlight 循环依赖。

import (
	"bytes"
	"encoding/json"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/dev/store"
)

// WithHighlightExecution 把高光执行快照挂到本地投影上。
func WithHighlightExecution(local []byte, exec json.RawMessage) ([]byte, error) {
	if len(exec) == 0 {
		return local, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(local, &object); err != nil {
		return nil, err
	}
	object["highlight"] = exec
	return json.Marshal(object)
}

// WithTaskMode 在本地投影快照上固化任务模式,供启动期列/快照交叉校验。
func WithTaskMode(local []byte, mode string) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(local, &object); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(mode)
	if err != nil {
		return nil, err
	}
	object["task_mode"] = raw
	return json.Marshal(object)
}

// SnapshotTaskMode 读取快照模式;第二返回值表示键是否存在。
// dev 旧快照不含 task_mode,缺失时跳过交叉校验(user 缺省按 standard 的语义不适用)。
func SnapshotTaskMode(data []byte) (string, bool, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return "", false, err
	}
	raw, exists := object["task_mode"]
	if !exists {
		return "", false, nil
	}
	var mode string
	if err := json.Unmarshal(raw, &mode); err != nil {
		return "", false, err
	}
	return mode, true, nil
}

// HighlightExecutionFromTask 从任务快照读回高光执行策略原始 JSON;不存在返回 nil(普通任务)。
func HighlightExecutionFromTask(paramsJSON string) (json.RawMessage, error) {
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
	return raw, nil
}

// WithHighlightCenterExecution 把 schema2 中心执行契约挂到本地投影上(键
// highlight_center_execution,与旧 highlight 执行域互斥)。契约的严格校验由
// dev/highlight 的 Marshal/Decode 承担;调用方传入的已是 canonical 字节,故这里
// 只做键位互斥与幂等比较,与用户版 WithCenterHighlightExecution 同构。
func WithHighlightCenterExecution(local []byte, exec json.RawMessage) ([]byte, error) {
	if len(exec) == 0 {
		return nil, domain.ErrCenterExecutionInvalid
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(local, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, domain.ErrCenterExecutionInvalid
	}
	if _, exists := object["highlight"]; exists {
		return nil, domain.ErrCenterExecutionInvalid
	}
	if existing, exists := object["highlight_center_execution"]; exists {
		if !bytes.Equal(bytes.TrimSpace(existing), bytes.TrimSpace(exec)) {
			return nil, domain.ErrCenterExecutionInvalid
		}
		return local, nil
	}
	object["highlight_center_execution"] = exec
	return json.Marshal(object)
}

// CenterHighlightExecutionFromTask 读回 schema2 中心执行契约原始 JSON;不存在
// 返回 nil(普通/旧本地高光任务)。与旧 highlight 执行域互斥,不做隐式升级。
func CenterHighlightExecutionFromTask(paramsJSON string) (json.RawMessage, error) {
	if paramsJSON == "" {
		return nil, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return nil, err
	}
	raw, exists := object["highlight_center_execution"]
	if !exists {
		return nil, nil
	}
	if _, mixed := object["highlight"]; mixed {
		return nil, domain.ErrCenterExecutionInvalid
	}
	return raw, nil
}

// CenterMediaProjection 是 schema2 冻结媒体允许清单(字幕/场景阈值),与用户版
// HighlightLocalCfg 的媒体字段同构;开发版以原始 JSON 传递,不落本机路径。
type CenterMediaProjection struct {
	SubtitleEnabled bool    `json:"subtitle_enabled"`
	SceneThreshold  float64 `json:"scene_threshold"`
}

// DecodeCenterTaskLocal 从中心高光任务快照还原本地投影:剥除中心契约键,用冻结
// Media 允许清单注入 highlight.local,env 置空(与用户版同构)。七域参数仍由
// startTaskRun 运行时从本地参数库取回,快照绝不携带秘方域。
func DecodeCenterTaskLocal(data []byte) (*Config, error) {
	centerRaw, err := CenterHighlightExecutionFromTask(string(data))
	if err != nil {
		return nil, err
	}
	mode, present, err := SnapshotTaskMode(data)
	if err != nil || centerRaw == nil || !present || mode != string(store.TaskModeHighlight) {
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
	var frozen struct {
		Media CenterMediaProjection `json:"media"`
	}
	if err := json.Unmarshal(centerRaw, &frozen); err != nil {
		return nil, domain.ErrCenterExecutionInvalid
	}
	delete(object, "highlight_center_execution")
	object["highlight"], err = json.Marshal(struct {
		Local CenterMediaProjection `json:"local"`
	}{Local: frozen.Media})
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
	return DecodeLocal(raw)
}
