package userapp

// 启动对账回归:PUT 先落盘 config.json 后写历史(best-effort),进程在两者之间
// 被杀(孤儿守护 os.Exit)留下「磁盘领先历史」断口 → 「使用中」版本内容与当前
// 配置不符。对账须以磁盘为准补记新版本,且幂等。比较口径=本地投影(不含秘方域)。

import (
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/store"
)

func TestReconcileConfigHistoryHealsCrashWindow(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	db, err := store.OpenTaskDB(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// v1 正常保存(落盘 + 历史;历史 payload=本地投影)
	cfg := config.DefaultLocal()
	cfg.OutName = "v1-name"
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	pb1, err := config.MarshalLocal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := db.AddConfigHistory(string(pb1)); err != nil || v != 1 {
		t.Fatalf("首版应 v1: v=%d err=%v", v, err)
	}

	// 崩溃窗口:第二次保存只落盘,未写历史
	cfg2 := config.DefaultLocal()
	cfg2.OutName = "v2-name-crashed"
	if err := cfg2.Save(cfgPath); err != nil {
		t.Fatal(err)
	}

	v, err := reconcileConfigHistory(cfgPath, db)
	if err != nil || v != 2 {
		t.Fatalf("对账应补记 v2: v=%d err=%v", v, err)
	}
	latest, err := db.LatestConfigVersion()
	if err != nil || latest != 2 {
		t.Fatalf("最新版本应为 2: %d %v", latest, err)
	}
	payload, ok, err := db.GetConfigHistory(2)
	if err != nil || !ok {
		t.Fatalf("v2 应可读: ok=%v err=%v", ok, err)
	}
	pb2, _ := config.MarshalLocal(cfg2)
	if payload != string(pb2) {
		t.Fatal("补记版本内容须逐字节等于磁盘配置的本地投影")
	}

	// 幂等:再次对账不新增版本
	v, err = reconcileConfigHistory(cfgPath, db)
	if err != nil || v != 0 {
		t.Fatalf("一致时对账应空操作: v=%d err=%v", v, err)
	}
	if latest, _ := db.LatestConfigVersion(); latest != 2 {
		t.Fatalf("幂等被破坏: %d", latest)
	}
}

func TestReconcileConfigHistoryEmptyHistoryNoop(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	db, err := store.OpenTaskDB(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := config.DefaultLocal().Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	// 无历史不造假:首个版本仍由首次 PUT 产生
	v, err := reconcileConfigHistory(cfgPath, db)
	if err != nil || v != 0 {
		t.Fatalf("无历史应空操作: v=%d err=%v", v, err)
	}
	if latest, _ := db.LatestConfigVersion(); latest != 0 {
		t.Fatalf("不应产生版本: %d", latest)
	}
}

func TestReconcileConfigHistoryNilDB(t *testing.T) {
	v, err := reconcileConfigHistory(filepath.Join(t.TempDir(), "config.json"), nil)
	if v != 0 || err != nil {
		t.Fatalf("降级无任务库应静默: v=%d err=%v", v, err)
	}
}

func TestReconcileConfigHistoryUnreadableDiskNoop(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	db, err := store.OpenTaskDB(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pb, _ := config.MarshalLocal(config.DefaultLocal())
	if _, err := db.AddConfigHistory(string(pb)); err != nil {
		t.Fatal(err)
	}
	// 磁盘写入不符合当前 schema 的内容 → 引擎按出厂默认运行,历史不造假
	if err := os.WriteFile(cfgPath, []byte(`{"bogus":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := reconcileConfigHistory(cfgPath, db)
	if err != nil || v != 0 {
		t.Fatalf("磁盘不可读应空操作: v=%d err=%v", v, err)
	}
}
