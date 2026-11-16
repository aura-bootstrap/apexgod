package userapp

import (
	"encoding/json"
	"errors"
	"fmt"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/user/config"
)

// ErrHighlightLegacySnapshotUnsupported 是旧执行快照的稳定拒绝码。历史直连/云端
// 档不再可运行,但快照字节保持原样:拒绝发生在严格解码之前,不重写也不清理旧档。
var ErrHighlightLegacySnapshotUnsupported = errors.New("highlight_legacy_snapshot_unsupported")

const highlightLegacySnapshotMessage = "该任务冻结的是已下线的直连或云端模型执行档，无法继续运行；请用当前版本重新创建高光任务"

// validateHighlightTaskStart 在 DecodeHighlightExecution 严格解码前探测快照身份。
// 中心 schema2 快照直接放行;其余一律 fail-closed,不做隐式升级。
func validateHighlightTaskStart(paramsJSON string) error {
	center, err := config.CenterHighlightExecutionFromTask(paramsJSON)
	if err != nil {
		return fmt.Errorf("高光执行快照损坏: %w", err)
	}
	if center != nil {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(paramsJSON), &object); err != nil {
		return fmt.Errorf("高光任务快照无效: %w", err)
	}
	raw, exists := object["highlight_execution"]
	if !exists {
		return fmt.Errorf("%w: %s", ErrHighlightLegacySnapshotUnsupported, highlightLegacySnapshotMessage)
	}
	var identity struct {
		ModelExecution string `json:"model_execution"`
		ScoreRoute     string `json:"score_route"`
	}
	if err := json.Unmarshal(raw, &identity); err != nil {
		return fmt.Errorf("高光执行快照损坏: %w", err)
	}
	if identity.ModelExecution != string(domain.ModelExecutionCenter) || identity.ScoreRoute != string(domain.ScoreRouteCenter) {
		return fmt.Errorf("%w: %s", ErrHighlightLegacySnapshotUnsupported, highlightLegacySnapshotMessage)
	}
	return nil
}
