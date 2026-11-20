package userapp

import (
	"encoding/json"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/store"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var forbiddenTopKeys = []string{"clip", "dedup", "encoding", "spec", "concurrency", "concat", "params", "colors", "texts", "encode"}

// PUT 写一条历史(payload=本地投影,无秘方键);history/{v} 回放保留可见值且秘方清零,
// 并为旧版本缺失的新显示字段补入出厂默认(对齐管理版当前值)。
func TestConfigHistoryPUTAndBackfill(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })

	req := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	// 出厂 GET:overlay 初始值对齐管理版当前默认(色带开),秘方清零
	get := req("GET", "/api/config", "")
	if get.Code != 200 {
		t.Fatalf("GET config: %d %s", get.Code, get.Body.String())
	}
	var cfg config.Config
	if err := json.Unmarshal(get.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Overlay.TopBand.Enabled || !cfg.CoreEmpty() {
		t.Fatalf("出厂 overlay 应开启色带(管理版当前默认)且秘方清零: %+v", cfg.Overlay)
	}

	// 关掉 overlay 上色带 → PUT(模拟自动保存)
	cfg.Overlay.TopBand.Enabled = false
	raw, _ := json.Marshal(&cfg)
	if put := req("PUT", "/api/config", string(raw)); put.Code != 200 {
		t.Fatalf("PUT config: %d %s", put.Code, put.Body.String())
	}

	// 历史恰出现一条
	list := req("GET", "/api/config/history", "")
	if list.Code != 200 {
		t.Fatalf("GET history: %d %s", list.Code, list.Body.String())
	}
	var entries []store.ConfigHistEntry
	if err := json.Unmarshal(list.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("PUT 后历史应恰有 1 条: %+v", entries)
	}
	v := entries[0].Version

	// 存储 payload 只含本地投影,绝不含秘方/旧顶层键
	payload, ok, err := s.taskDB.GetConfigHistory(v)
	if err != nil || !ok {
		t.Fatalf("GetConfigHistory(%d): ok=%v err=%v", v, ok, err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &top); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range forbiddenTopKeys {
		if _, has := top[forbidden]; has {
			t.Fatalf("历史 payload 不得含秘方/旧顶层键 %q: %s", forbidden, payload)
		}
	}
	if _, has := top["overlay"]; !has {
		t.Fatalf("历史 payload 应含 overlay: %s", payload)
	}

	// history/{v} 回放:上色带关闭,秘方域清零
	one := req("GET", "/api/config/history/"+strconv.FormatInt(v, 10), "")
	if one.Code != 200 {
		t.Fatalf("GET history/{v}: %d %s", one.Code, one.Body.String())
	}
	var back config.Config
	if err := json.Unmarshal(one.Body.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if back.Overlay.TopBand.Enabled {
		t.Fatal("历史回放应保留上色带关闭")
	}
	if !back.CoreEmpty() {
		t.Fatal("历史回放秘方域应清零")
	}

	// 非法版本号 → 400
	if rec := req("GET", "/api/config/history/0", ""); rec.Code != 400 {
		t.Fatalf("版本号 0 应 400: %d", rec.Code)
	}
	// 不存在的版本 → 404
	if rec := req("GET", "/api/config/history/9999", ""); rec.Code != 404 {
		t.Fatalf("缺失版本应 404: %d", rec.Code)
	}

	// 补默认:插入一条缺 overlay 的历史 payload,GET 后缺失字段回到出厂默认(管理版当前值)
	partialVer, err := s.taskDB.AddConfigHistory(`{"project":"旧版本","master":{"cropping":{"mode":"window"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	partial := req("GET", "/api/config/history/"+strconv.FormatInt(partialVer, 10), "")
	if partial.Code != 200 {
		t.Fatalf("GET partial history: %d %s", partial.Code, partial.Body.String())
	}
	var pc config.Config
	if err := json.Unmarshal(partial.Body.Bytes(), &pc); err != nil {
		t.Fatal(err)
	}
	if pc.Project != "旧版本" || pc.Master.Cropping.Mode != "window" {
		t.Fatalf("历史应直接读取 master: project=%q crop=%q", pc.Project, pc.Master.Cropping.Mode)
	}
	if stored, ok, err := s.taskDB.GetConfigHistory(partialVer); err != nil || !ok || !strings.Contains(stored, `"master"`) {
		t.Fatalf("历史读取不得改写存储: ok=%v err=%v payload=%s", ok, err, stored)
	}
	if !pc.Overlay.TopBand.Enabled || !pc.Overlay.BottomBand.Enabled ||
		!pc.Overlay.Title.TopEnabled || !pc.Overlay.ScrollingText.BottomEnabled ||
		pc.Overlay.ScrollingText.TopEnabled || pc.Overlay.Title.BottomEnabled ||
		pc.Overlay.TemplateFusion.Enabled {
		t.Fatalf("旧版本缺失的 overlay 字段应补为出厂默认(色带/上标题/下滚动开): %+v", pc.Overlay)
	}
}
