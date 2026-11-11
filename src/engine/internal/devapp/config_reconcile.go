// 配置历史启动对账:PUT /api/config 先落盘 config.json、后写历史(best-effort),
// 进程若在两者之间退出(主程序关闭触发孤儿守护 os.Exit)会留下「磁盘领先历史」的
// 断口——「使用中」徽章取最新历史版本号,其内容与当前运行配置不符,拷贝配置
// 也与该版本对不上。启动时以磁盘为准追平:内容不一致则把磁盘配置补记为新版本。
package devapp

import (
	"encoding/json"
	"fmt"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/store"
)

// configHistoryPayload 历史版本的规范 payload(与 PUT 写历史同一编码口径,字节可比)。
func configHistoryPayload(cfg *config.Config) (string, error) {
	pb, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(pb), nil
}

// reconcileConfigHistory 磁盘 config.json 与最新历史版本内容不一致时,把磁盘配置
// 补记为新版本,返回新版本号;一致/无历史/磁盘不可读(引擎按默认运行,不造假)返回 0。
func reconcileConfigHistory(cfgPath string, db *store.TaskDB) (int64, error) {
	if db == nil {
		return 0, nil
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return 0, nil
	}
	disk, err := configHistoryPayload(cfg)
	if err != nil {
		return 0, err
	}
	latest, err := db.LatestConfigVersion()
	if err != nil {
		return 0, err
	}
	if latest == 0 {
		return 0, nil // 尚无历史:首个版本仍由首次 PUT 产生
	}
	payload, ok, err := db.GetConfigHistory(latest)
	if err != nil {
		return 0, err
	}
	if ok && payload == disk {
		return 0, nil
	}
	return db.AddConfigHistory(disk)
}

// reconcileConfigHistoryAtStartup 启动对账入口:补记/失败仅记日志,不影响启动。
func (s *server) reconcileConfigHistoryAtStartup() {
	v, err := reconcileConfigHistory(s.cfgPath, s.taskDB)
	if err != nil {
		s.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelWarn,
			Msg: "启动对账失败: " + err.Error()})
		return
	}
	if v > 0 {
		s.hub.publish(engine.Event{Type: engine.EvLog, Level: engine.LevelWarn,
			Msg: fmt.Sprintf("启动对账:磁盘配置领先历史,已补记为新版本 v%d", v)})
	}
}
