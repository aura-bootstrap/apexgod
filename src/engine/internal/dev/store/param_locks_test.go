// 本地参数库锁定线(schema v6):只读快照/阈值唯一/版本序/不受历史裁剪影响/旧库补表。
package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestParamLockRoundTrip(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	v, err := db.AddConfigHistory(`{"master":{}}`)
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.CreateParamLock(v, "2.12.16", "local")
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != 1 || e.Version != v || e.MaxClientVersion != "2.12.16" || e.Actor != "local" || e.CreatedAt == 0 {
		t.Fatalf("锁定线条目不符: %+v", e)
	}
	got, payload, ok, err := db.GetParamLock(e.ID)
	if err != nil || !ok || payload != `{"master":{}}` || got.Version != v {
		t.Fatalf("取锁定快照应得原 payload: %q ok=%v err=%v", payload, ok, err)
	}
	if _, _, ok, _ := db.GetParamLock(99); ok {
		t.Fatal("不存在的锁定线应 ok=false")
	}
	if err := db.DeleteParamLock(e.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := db.GetParamLock(e.ID); ok {
		t.Fatal("解锁后应取不到")
	}
	if err := db.DeleteParamLock(e.ID); err == nil {
		t.Fatal("重复解锁应报错")
	}
	// 解锁只删线,不动不可变历史
	if _, ok, _ := db.GetConfigHistory(v); !ok {
		t.Fatal("解锁不应删除参数历史版本")
	}
}

func TestParamLockThresholdUniqueAfterNormalize(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v1, err := db.AddConfigHistory(`{}`)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := db.AddConfigHistory(`{"n":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateParamLock(v1, " 2.012.3 ", "local"); err != nil {
		t.Fatal(err)
	}
	// 用更新的源版本,确保触发的是阈值唯一性而不是版本单调规则
	_, err = db.CreateParamLock(v2, "2.12.3", "local")
	var conflict *ParamLockThresholdConflictError
	if !errors.As(err, &conflict) || conflict.Threshold != "2.12.3" {
		t.Fatalf("规范化后同阈值应报冲突: %v", err)
	}
	for _, bad := range []string{"", "   ", "abc", "2.12.x", "2.-1", "1.2.3.4.5"} {
		if _, err := db.CreateParamLock(v2, bad, "local"); err == nil {
			t.Fatalf("非法阈值 %q 应拒绝", bad)
		}
	}
	if _, err := db.CreateParamLock(999, "3.0.0", "local"); err == nil {
		t.Fatal("不存在的参数版本应拒绝")
	}
	if _, err := db.CreateParamLock(0, "3.0.0", "local"); err == nil {
		t.Fatal("版本号 0 应拒绝")
	}
}

// 被锁版本须严格大于所有已锁定版本:否则老客户端读到的参数比新客户端还新。
func TestParamLockVersionMustIncrease(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v1, err := db.AddConfigHistory(`{}`)
	if err != nil {
		t.Fatal(err)
	}
	v2, err := db.AddConfigHistory(`{"n":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateParamLock(v2, "2.0.0", "local"); err != nil {
		t.Fatal(err)
	}
	for _, older := range []int64{v1, v2} {
		_, err := db.CreateParamLock(older, "3.0.0", "local")
		if err == nil || !strings.Contains(err.Error(), "不得小于等于已锁定的版本:已有锁定线取自 v2") {
			t.Fatalf("源版本 %d 应被单调规则拒绝: %v", older, err)
		}
	}
	v3, err := db.AddConfigHistory(`{"n":3}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateParamLock(v3, "3.0.0", "local"); err != nil {
		t.Fatalf("更大的源版本应可锁定: %v", err)
	}
}

func TestParamLockListOrderedByThreshold(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// 故意乱序创建:列表须按阈值版本序升序(不是字典序,也不是创建序)。
	// 源版本逐条递增以满足单调规则。
	for _, threshold := range []string{"2.12.16", "2.9.0", "1.2.3"} {
		v, err := db.AddConfigHistory(`{"t":"` + threshold + `"}`)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.CreateParamLock(v, threshold, "local"); err != nil {
			t.Fatal(err)
		}
	}
	list, err := db.ListParamLocks()
	if err != nil || len(list) != 3 {
		t.Fatalf("应 3 条: %d err=%v", len(list), err)
	}
	want := []string{"1.2.3", "2.9.0", "2.12.16"}
	for i, e := range list {
		if e.MaxClientVersion != want[i] {
			t.Fatalf("第 %d 条应为 %s,得 %s", i, want[i], e.MaxClientVersion)
		}
	}
}

// 锁定快照独立存 payload:config_history 裁掉最旧 50 条之外的版本后,锁定线仍可读。
func TestParamLockSurvivesHistoryPrune(t *testing.T) {
	db, err := OpenTaskDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	v, err := db.AddConfigHistory(`{"locked":true}`)
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.CreateParamLock(v, "1.0.0", "local")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < configHistKeep+5; i++ {
		if _, err := db.AddConfigHistory(`{}`); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, _ := db.GetConfigHistory(v); ok {
		t.Fatal("源版本应已被裁剪")
	}
	_, payload, ok, err := db.GetParamLock(e.ID)
	if err != nil || !ok || payload != `{"locked":true}` {
		t.Fatalf("锁定快照应不受裁剪影响: %q ok=%v err=%v", payload, ok, err)
	}
}

// v5 旧库打开:幂等补 param_locks 表并 bump 到 v6,既有数据不变。
func TestMigrateV5OldDBAddsParamLocks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tasks.db")
	db, err := OpenTaskDB(p)
	if err != nil {
		t.Fatal(err)
	}
	v, err := db.AddConfigHistory(`{"old":1}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`DROP TABLE param_locks`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	db2, err := OpenTaskDB(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	var ver int
	if err := db2.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != 6 {
		t.Fatalf("v5 库应 bump 到 6: %d err=%v", ver, err)
	}
	if payload, ok, _ := db2.GetConfigHistory(v); !ok || payload != `{"old":1}` {
		t.Fatal("迁移不应改写既有历史")
	}
	if _, err := db2.CreateParamLock(v, "1.0.0", "local"); err != nil {
		t.Fatalf("补表后应可锁定: %v", err)
	}
}
