package store

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
)

// Add/List/Get 往返:version 自增、List 新→旧、Get 命中/缺失。
func TestConfigHistoryAddListGet(t *testing.T) {
	db := openTestDB(t)

	list, err := db.ListConfigHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("新库历史应为空: %+v", list)
	}

	var versions []int64
	for i := 1; i <= 3; i++ {
		v, err := db.AddConfigHistory(`{"a":` + strconv.Itoa(i) + `}`)
		if err != nil {
			t.Fatal(err)
		}
		if v <= 0 {
			t.Fatalf("version 应自增为正: %d", v)
		}
		versions = append(versions, v)
	}
	list, err = db.ListConfigHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("应有 3 条历史: %+v", list)
	}
	if list[0].Version != versions[2] || list[2].Version != versions[0] {
		t.Fatalf("历史应新→旧排序: %+v vs %+v", list, versions)
	}
	if list[0].SavedAt <= 0 {
		t.Fatalf("saved_at 应写入: %+v", list[0])
	}

	payload, ok, err := db.GetConfigHistory(versions[1])
	if err != nil || !ok || payload != `{"a":2}` {
		t.Fatalf("GetConfigHistory: payload=%q ok=%v err=%v", payload, ok, err)
	}
	if _, ok, err := db.GetConfigHistory(9999); err != nil || ok {
		t.Fatalf("缺失版本应 ok=false: ok=%v err=%v", ok, err)
	}
}

// 保留上限:写超过 configHistKeep 条时裁掉最旧,只留最近 configHistKeep 条。
func TestConfigHistoryRetentionCap(t *testing.T) {
	db := openTestDB(t)
	total := configHistKeep + 5
	var lastV int64
	for i := 0; i < total; i++ {
		v, err := db.AddConfigHistory(`{"i":` + strconv.Itoa(i) + `}`)
		if err != nil {
			t.Fatal(err)
		}
		lastV = v
	}
	list, err := db.ListConfigHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != configHistKeep {
		t.Fatalf("应只保留 %d 条: got %d", configHistKeep, len(list))
	}
	if list[0].Version != lastV {
		t.Fatalf("最新一条应保留: %+v vs %d", list[0], lastV)
	}
	oldest := list[len(list)-1].Version
	if _, ok, _ := db.GetConfigHistory(oldest - 1); ok {
		t.Fatal("超出上限的最旧记录应被裁掉")
	}
}

// v4 旧库(user_version=4、无 config_history 表)重开后应自动建表并升到 v5。
func TestConfigHistorySchemaMigration(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tasks.db")

	raw, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := OpenTaskDB(p)
	if err != nil {
		t.Fatalf("v4 旧库重开失败: %v", err)
	}
	defer db.Close()

	var ver int
	if err := db.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != SchemaVersion {
		t.Fatalf("user_version 应升到 %d: %d err=%v", SchemaVersion, ver, err)
	}
	// config_history 表已建:可写可读
	v, err := db.AddConfigHistory(`{"migrated":true}`)
	if err != nil {
		t.Fatalf("迁移后写历史失败: %v", err)
	}
	if payload, ok, _ := db.GetConfigHistory(v); !ok || payload != `{"migrated":true}` {
		t.Fatalf("迁移后读历史失败: %q ok=%v", payload, ok)
	}
}
