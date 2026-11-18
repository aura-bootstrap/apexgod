package core

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

// params_defaults.json 为配置参数默认值全集(V2 八域 + highlight 域)。
// 内容自开发版引擎 config.DefaultCoreProfile() 导出(开发版是参数的调优母本,
// 见 src/dev_client/backend/internal/config/config.go),两处独立维护:
// 开发版默认值调整后须同步重导此文件,params_defaults_test.go 锁定关键档位值防漂移。
// generation/V3 域已下线,不再进入默认表。
//
//go:embed params_defaults.json
var paramsDefaultsJSON []byte

var (
	paramsDefaults     map[string]any
	paramsDefaultsErr  error
	paramsDefaultsOnce sync.Once
)

// loadParamsDefaults 解析内置默认值表(仅一次;失败为构建期资产错误)。
func loadParamsDefaults() (map[string]any, error) {
	paramsDefaultsOnce.Do(func() {
		paramsDefaults, paramsDefaultsErr = decodeParamsObject(paramsDefaultsJSON)
		if paramsDefaultsErr != nil {
			paramsDefaultsErr = fmt.Errorf("内置默认值表解析失败: %w", paramsDefaultsErr)
		}
	})
	return paramsDefaults, paramsDefaultsErr
}

// decodeParamsObject 解析 JSON 对象;空输入返回 (nil, nil)。
// UseNumber 保留数字字面量(整数不被转成 float64,回写不失真)。
func decodeParamsObject(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// completeParamsPayload 保存补全:把 payload 中缺失或为 null 的配置项补上,
// 保证入库 payload 键完整——下游客户端按域整取(MergeCore)时不因缺键拿到 Go 零值。
// 填补顺序:显式提交的 > 当前已存 payload 的 > 内置默认值;已有值(含 false/0/""/[] 等
// 显式值)一律不动,额外键(默认表中没有的)原样透传。
func completeParamsPayload(payload, current json.RawMessage) (json.RawMessage, error) {
	cur, err := decodeParamsObject(payload)
	if err != nil {
		return nil, err
	}
	prev, err := decodeParamsObject(current)
	if err != nil {
		return nil, err
	}
	def, err := loadParamsDefaults()
	if err != nil {
		return nil, err
	}
	// 已存历史当前线可能仍带模型直连字段,补全前先摘掉,否则 fillMissing 会把它们
	// 补进每一次新提交,让白名单拒绝所有写入。
	pruneLegacyModelFields(prev)
	// 旧扁平 analysis 当前线/提交(回滚、旧 UI)先统一升级为嵌套分组,
	// fillMissing 才能按键级合并、显式提交恒胜已存值。
	for _, side := range []map[string]any{prev, cur} {
		domain, present, err := highlightDomainOf(side)
		if err != nil {
			return nil, err
		}
		if present {
			if err := normalizeHighlightStructure(domain); err != nil {
				return nil, err
			}
		}
	}
	fillMissing(cur, prev)
	fillMissing(cur, def)
	if err := completeHighlightDomain(cur); err != nil {
		return nil, err
	}
	if err := rejectStemSeparationDevice(cur); err != nil {
		return nil, err
	}
	return json.Marshal(cur)
}

// fillMissing 递归补齐:src 中有而 dst 中缺键或为 null 的项拷入 dst,两侧同为对象时下钻。
// 对象值按引用拷入——默认值表与已存 payload 都是本函数的只读源,不回写,故无需深拷贝。
func fillMissing(dst, src map[string]any) {
	for k, sv := range src {
		dv, ok := dst[k]
		if !ok || dv == nil {
			dst[k] = sv
			continue
		}
		dm, dok := dv.(map[string]any)
		sm, sok := sv.(map[string]any)
		if dok && sok {
			fillMissing(dm, sm)
		}
	}
}
