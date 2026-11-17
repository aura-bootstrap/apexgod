// 配置历史(schema v3):写入/列表/取单条/裁剪/旧库补表。
package store

import (
	"path/filepath"
	"testing"
)

func TestConfigHistoryRoundTrip(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for i, p := range []string{`{"a":1}`, `{"a":2}`, `{"a":3}`} {
		if v, err := db.AddConfigHistory(p); err != nil || v != int64(i+1) {
			t.Fatalf("第 %d 次写入应得版本 %d: %d err=%v", i+1, i+1, v, err)
		}
	}
	list, err := db.ListConfigHistory()
	if err != nil || len(list) != 3 {
		t.Fatalf("列表应 3 条: %d err=%v", len(list), err)
	}
	if list[0].Version != 3 || list[2].Version != 1 || list[0].SavedAt == 0 {
		t.Fatalf("列表应新→旧且带时间戳: %+v", list)
	}
	payload, ok, err := db.GetConfigHistory(2)
	if err != nil || !ok || payload != `{"a":2}` {
		t.Fatalf("取 v2 应得原 payload: %q ok=%v err=%v", payload, ok, err)
	}
	if _, ok, _ := db.GetConfigHistory(99); ok {
		t.Fatal("不存在的版本应 ok=false")
	}
}

func TestConfigHistoryPrune(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < configHistKeep+5; i++ {
		if _, err := db.AddConfigHistory(`{}`); err != nil {
			t.Fatal(err)
		}
	}
	list, err := db.ListConfigHistory()
	if err != nil || len(list) != configHistKeep {
		t.Fatalf("应裁剪保留 %d 条,得 %d err=%v", configHistKeep, len(list), err)
	}
	if list[len(list)-1].Version != 6 {
		t.Fatalf("最旧应裁到 v6,得 v%d", list[len(list)-1].Version)
	}
	if _, ok, _ := db.GetConfigHistory(5); ok {
		t.Fatal("v5 应已被裁剪")
	}
}

// v2 旧库打开:幂等补 config_history/param_locks 表、master_file 与 task_mode 列,bump 到头版本 v6。
func TestMigrateV2OldDBBumpsToHead(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tasks.db")
	db, err := OpenTaskDB(p)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 v2 库:回退 user_version(表已含 config_history 也无妨,迁移只看版本号)
	if _, err := db.db.Exec(`PRAGMA user_version = 2`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db2, err := OpenTaskDB(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var ver int
	if err := db2.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != 7 {
		t.Fatalf("v2 库应 bump 到 7: %d err=%v", ver, err)
	}
	if _, err := db2.AddConfigHistory(`{"x":1}`); err != nil {
		t.Fatalf("补表后应可写历史: %v", err)
	}
	if _, err := db2.CreateTask(&Task{Name: "母版任务", MasterFile: `W:\母版.mp4`}); err != nil {
		t.Fatalf("补列后应可写 master_file: %v", err)
	}
}
