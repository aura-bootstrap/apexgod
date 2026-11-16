package userapp

import (
	"strings"

	"fengshen-slicer/engine/internal/user/config"
)

func highlightURLSaveAllowed(old, next config.HighlightConfig, key string) bool {
	if strings.TrimSpace(key) != "" || old.SecretRevision != next.SecretRevision {
		return false
	}
	// 链/特征 schema/提示词版本是渠道代码常量,不接受请求改写。执行位置与路由
	// 由管理器强制为中心,历史 local/cloud 档在保存时收敛,不存在请求驱动的翻档。
	return next.AnalysisChain == old.AnalysisChain && next.AudioFeatureSchema == old.AudioFeatureSchema && next.PromptVersion == old.PromptVersion
}
