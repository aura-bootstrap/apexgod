package config

// 中心音色任务快照:键 center_timbre 只冻结模型执行开关与绑定身份,参考音频与
// DSP 业务参数仍留在本地投影。契约类型与严格校验在 dev/highlight
// (FrozenCenterTimbre),本文件只做键位装配与互斥,避免 dev/config→dev/highlight
// 循环依赖(与 highlight_snapshot.go 同一分工)。

import (
	"bytes"
	"encoding/json"

	"fengshen-slicer/engine/highlight/domain"
)

// WithCenterTimbre 把 canonical 中心音色契约挂到本地投影上。与两个高光执行域
// 互斥;task_mode 只允许空或 standard。已存在同键时逐字节比较,不修复不重写。
func WithCenterTimbre(local []byte, timbre json.RawMessage) ([]byte, error) {
	if len(timbre) == 0 {
		return nil, domain.ErrCenterExecutionInvalid
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(local, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, domain.ErrCenterExecutionInvalid
	}
	for _, key := range []string{"highlight", "highlight_center_execution"} {
		if _, exists := object[key]; exists {
			return nil, domain.ErrCenterExecutionInvalid
		}
	}
	if raw, exists := object["task_mode"]; exists {
		var mode string
		if err := json.Unmarshal(raw, &mode); err != nil {
			return nil, err
		}
		if mode != "" && mode != "standard" {
			return nil, domain.ErrCenterExecutionInvalid
		}
	}
	if existing, exists := object["center_timbre"]; exists {
		if !bytes.Equal(bytes.TrimSpace(existing), bytes.TrimSpace(timbre)) {
			return nil, domain.ErrCenterExecutionInvalid
		}
		return local, nil
	}
	object["center_timbre"] = timbre
	return json.Marshal(object)
}

// CenterTimbreFromTask 读回中心音色契约原始 JSON;不存在返回 nil(高光任务或
// 无需模型的传统任务)。与两个高光执行域互斥,不做隐式升级。
func CenterTimbreFromTask(paramsJSON string) (json.RawMessage, error) {
	if paramsJSON == "" {
		return nil, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return nil, err
	}
	raw, exists := object["center_timbre"]
	if !exists {
		return nil, nil
	}
	for _, key := range []string{"highlight", "highlight_center_execution"} {
		if _, mixed := object[key]; mixed {
			return nil, domain.ErrCenterExecutionInvalid
		}
	}
	return raw, nil
}
