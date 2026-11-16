package devapp

import "errors"

// ErrHighlightLegacySnapshotUnsupported 是旧执行快照的稳定拒绝码,与用户版同码。
// 历史直连/云端档不再可运行,但快照字节保持原样:拒绝发生在严格解码之前。
var ErrHighlightLegacySnapshotUnsupported = errors.New("highlight_legacy_snapshot_unsupported")

const highlightLegacySnapshotMessage = "该任务冻结的是已下线的直连或云端模型执行档，无法继续运行；请用当前版本重新创建高光任务"
