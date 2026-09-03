package project

import (
	"encoding/json"
	"fmt"

	"fengshen-slicer/cardserver/internal/core"
)

// Fengshen 峰神切片器插件(design D 节峰神 task_info schema):
// task_info = { band: bool(必填), target: int 1..9999(必填,对齐向导门禁) }。
// band=false 时色带参数置零(bar_alpha/bar_height,需求 10.2)。
type Fengshen struct{}

func (Fengshen) Project() string { return "fengshen" }

// ValidateTaskInfo 校验任务必要信息;不通过即拒绝验证(需求 9.2)。
func (Fengshen) ValidateTaskInfo(ti map[string]any) error {
	if ti == nil {
		return fmt.Errorf("task_info 缺失")
	}
	band, ok := ti["band"].(bool)
	if !ok {
		return fmt.Errorf("task_info.band 必填且为 bool")
	}
	_ = band
	tv, ok := ti["target"]
	if !ok {
		return fmt.Errorf("task_info.target 必填")
	}
	f, ok := tv.(float64) // encoding/json 数字一律 float64
	if !ok || f != float64(int64(f)) || f < 1 || f > 9999 {
		return fmt.Errorf("task_info.target 须为 1..9999 的整数")
	}
	return nil
}

// GenerateParams 基于参数库 payload + task_info 产出下发对象(concat/clip/params 三段)。
// payload 形态:{"concat":{...},"clip":{...},"params":{...}}(与客户端 CoreProfile 对齐)。
func (Fengshen) GenerateParams(ti map[string]any, row *core.ParamsRow) (map[string]any, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(row.Payload, &doc); err != nil {
		return nil, fmt.Errorf("参数库 payload 非法: %v", err)
	}
	out := map[string]any{}
	for _, k := range []string{"concat", "clip", "params"} {
		raw, ok := doc[k]
		if !ok {
			return nil, fmt.Errorf("参数库缺 %s 段", k)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("参数库 %s 段非法: %v", k, err)
		}
		out[k] = m
	}
	if band, _ := ti["band"].(bool); !band {
		// 无色带:色带叠加层参数置零(需求 10.2);文字参数不动(文字独立于色带)
		pm := out["params"].(map[string]any)
		pm["bar_alpha"] = map[string]any{"min": 0, "max": 0}
		pm["bar_height"] = map[string]any{"min": 0, "max": 0}
	}
	return out, nil
}
