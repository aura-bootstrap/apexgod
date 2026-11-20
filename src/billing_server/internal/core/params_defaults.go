package core

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

// params_defaults.json 为最新配置参数默认值全集(master 六域 + highlight 域)。
// 内容自开发版引擎 config.DefaultCoreProfile() 导出(开发版是参数的调优母本,
// 见 src/dev_client/backend/internal/config/config.go),两处独立维护:
// 开发版默认值调整后须同步重导此文件,params_defaults_test.go 锁定关键档位值防漂移。
// generation/V3 域已下线,不再进入默认表。
//
//go:embed params_defaults.json
var paramsDefaultsJSON []byte

// 旧 Schema 仅用于既有历史版本的缺键补全，不与最新 master 默认表互转。
const legacyClipDefaultsJSON = `{
  "master": {
    "assembly": {"target_duration_sec": 900, "minimum_overlap_sec": 1},
    "overlap_detection": {"window_sec": 120, "sample_fps": 2, "hash_size": 8, "max_hamming_distance": 10}
  },
  "clip": {
    "cropping": {
      "mode": "shuffle",
      "window_duration_sec": {"min": 600, "max": 720},
      "max_head_trim_sec": 1.5,
      "shuffle_segment_count": {"min": 6, "max": 12},
      "micro_segment_count": {"min": 1, "max": 1}
    },
    "transition": {"probability": 0.017452006980802817, "kind": "random", "frames": {"min": 3, "max": 9}},
    "shuffle_align_shot": true,
    "scene_threshold": 0.3,
    "avoid_bad_frames": true,
    "black_min_dur": 0.5,
    "black_pix_th": 0.1,
    "freeze_min_dur": 1,
    "seg_black_budget": 0,
    "bookends": {"intro_enabled": false, "intro_path": "", "outro_enabled": false, "outro_path": ""}
  }
}`

var (
	paramsDefaults       map[string]any
	legacyParamsDefaults map[string]any
	paramsDefaultsErr    error
	paramsDefaultsOnce   sync.Once
)

// loadParamsDefaults 解析内置默认值表(仅一次;失败为构建期资产错误)。
func loadParamsDefaults() (map[string]any, error) {
	paramsDefaultsOnce.Do(func() {
		paramsDefaults, paramsDefaultsErr = decodeParamsObject(paramsDefaultsJSON)
		if paramsDefaultsErr != nil {
			paramsDefaultsErr = fmt.Errorf("内置默认值表解析失败: %w", paramsDefaultsErr)
			return
		}
		legacyParamsDefaults, paramsDefaultsErr = decodeParamsObject(json.RawMessage(legacyClipDefaultsJSON))
		if paramsDefaultsErr != nil {
			paramsDefaultsErr = fmt.Errorf("旧配置默认值表解析失败: %w", paramsDefaultsErr)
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
	_, legacySchema := cur["clip"]
	if legacySchema {
		filterLegacyMasterFields(prev)
	} else {
		delete(prev, "clip")
	}
	fillMissing(cur, prev)
	if legacySchema {
		fillMissingExcept(cur, def, "master")
		fillMissing(cur, legacyParamsDefaults)
	} else {
		fillMissing(cur, def)
	}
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

func fillMissingExcept(dst, src map[string]any, skippedDomain string) {
	filtered := make(map[string]any, len(src))
	for key, value := range src {
		if key != skippedDomain {
			filtered[key] = value
		}
	}
	fillMissing(dst, filtered)
}

func filterLegacyMasterFields(doc map[string]any) {
	master := objectAt(doc, "master")
	for key := range master {
		if key != "assembly" && key != "overlap_detection" {
			delete(master, key)
		}
	}
}
