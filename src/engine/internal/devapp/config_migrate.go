package devapp

// 旧全量 config.json 的一次性启动迁移:完整七域 seeding 进本地参数库,磁盘只留本地投影。
// 顺序不可颠倒——先改写磁盘会丢掉秘方域,参数库再也拿不回来。
// 任一步失败都保留原文件、记非致命告警,引擎按默认态启动,不阻断。

import (
	"fmt"
	"os"

	"fengshen-slicer/engine/internal/dev/config"
)

func (s *server) migrateLocalConfigAtStartup() {
	data, err := os.ReadFile(s.cfgPath)
	if err != nil {
		return // 不存在/不可读:无可迁移内容(无法识别的文件由 loadConfig 负责备份)
	}
	if !config.LooksLikeLegacyFull(data) {
		return
	}
	local, params, err := config.SplitLegacyFull(data)
	if err != nil {
		s.logWarn("旧配置迁移失败,保留原文件并按默认本地配置运行: " + err.Error())
		return
	}
	cfg, err := config.DecodeLocal(local)
	if err != nil {
		s.logWarn("旧配置迁移失败(投影解码),保留原文件: " + err.Error())
		return
	}
	version, err := s.saveParams(params)
	if err != nil {
		s.logWarn("旧配置迁移失败(参数库不可写),保留原文件: " + err.Error())
		return
	}
	bak := config.BackupConfigFile(s.cfgPath, data)
	if bak == "" {
		s.logWarn("旧配置迁移失败(备份写入失败),保留原文件: " + s.cfgPath)
		return
	}
	if err := config.SaveLocal(s.cfgPath, cfg); err != nil {
		s.logWarn("旧配置迁移失败(投影落盘),原文件已备份到 " + bak + ": " + err.Error())
		return
	}
	s.logInfo(fmt.Sprintf("旧配置已迁移:完整参数 seeding 为版本 v%d,本地投影已落盘,原文件备份到 %s", version, bak))
}
