package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"fengshen-slicer/internal/ffmpeg"
)

// 任务 API(创建/列表/详情/最近/删除 + 参数校验),不涉及真跑(需 ffmpeg)。
func TestTaskAPI(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	os.MkdirAll(src, 0o755)
	// 旧批次库启动即清(先放好再初始化,一次 init 同时验证)
	os.WriteFile(filepath.Join(root, "batches.db"), []byte("x"), 0o644)
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json")}
	s.initTaskDB()
	if !s.taskMode {
		t.Fatal("taskMode should be on")
	}
	t.Cleanup(func() { s.taskDB.Close() })
	if _, err := os.Stat(filepath.Join(root, "batches.db")); !os.IsNotExist(err) {
		t.Fatal("batches.db should be removed on init")
	}

	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		s.routes().ServeHTTP(rec, req)
		return rec
	}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}

	// 参数校验:空目录 / 无剧集
	if rec := post("/api/tasks", `{"src_dir":""}`); rec.Code != 422 {
		t.Fatalf("empty src_dir should 422, got %d", rec.Code)
	}
	if rec := post("/api/tasks", `{"src_dir":`+jsonq(src)+`}`); rec.Code != 422 {
		t.Fatalf("no episodes should 422, got %d", rec.Code)
	}

	// 正常创建(正则模式,不立即运行)
	rec := post("/api/tasks", `{"name":"捕蟹王","src_dir":`+jsonq(src)+
		`,"episode_regex":"^第(\\d+)集\\.mp4$","out_dir":`+jsonq(filepath.Join(src, "切片"))+
		`,"out_name":"捕蟹王-{prefix}{seq:03d}.mp4"}`)
	if rec.Code != 201 {
		t.Fatalf("create code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	json.Unmarshal(rec.Body.Bytes(), &created)
	tk := created["task"].(map[string]any)
	if tk["id"].(float64) != 1 || tk["status"] != "created" {
		t.Fatalf("task=%v", tk)
	}
	if tk["target"].(float64) != 30 { // 默认配置 versions_per_process=30
		t.Fatalf("target=%v", tk["target"])
	}
	wd := tk["workdir"].(string)
	if _, err := os.Stat(wd); err != nil {
		t.Fatalf("workdir should exist: %v", err)
	}
	// 手动指定模式(显式文件列表)
	rec = post("/api/tasks", `{"src_dir":`+jsonq(src)+
		`,"episode_files":[`+jsonq(filepath.Join(src, "第1集.mp4"))+`],"run_now":false}`)
	if rec.Code != 201 {
		t.Fatalf("create files mode code=%d body=%s", rec.Code, rec.Body.String())
	}
	json.Unmarshal(rec.Body.Bytes(), &created)
	tk2 := created["task"].(map[string]any)
	if !strings.Contains(tk2["episode_files"].(string), "第1集.mp4") {
		t.Fatalf("episode_files=%v", tk2["episode_files"])
	}
	// name 为空时取目录 basename
	if tk2["name"] != "素材" {
		t.Fatalf("name fallback=%v", tk2["name"])
	}

	// 列表(id 倒序)
	rec = get("/api/tasks")
	var list map[string]any
	json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list["tasks"].([]any)) != 2 {
		t.Fatalf("list=%v", list["tasks"])
	}

	// 详情 + 最近(从未运行 → null)
	rec = get("/api/tasks/1")
	if rec.Code != 200 {
		t.Fatalf("detail code=%d", rec.Code)
	}
	rec = get("/api/tasks/latest")
	json.Unmarshal(rec.Body.Bytes(), &list)
	if list["task"] != nil {
		t.Fatalf("latest should be null, got %v", list["task"])
	}

	// 未在运行:stop 409
	if rec := post("/api/tasks/1/stop", ""); rec.Code != 409 {
		t.Fatalf("stop idle should 409, got %d", rec.Code)
	}

	// 删除:行与工作区都清掉
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("DELETE", "/api/tasks/1", nil)
	req.SetPathValue("id", "1")
	s.handleTaskDelete(rec, req)
	if rec.Code != 200 {
		t.Fatalf("delete code=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(wd); !os.IsNotExist(err) {
		t.Fatal("workdir should be removed")
	}
	rec = get("/api/tasks")
	json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list["tasks"].([]any)) != 1 {
		t.Fatalf("after delete list=%v", list["tasks"])
	}

	// 运行路径冒烟:无 ffmpeg 走 4xx/5xx 而不 panic
	s.runner = ffmpeg.NewRunner(filepath.Join(root, "bin"))
	rec = post("/api/tasks/"+strconv.Itoa(2)+"/run", "")
	if rec.Code == 200 {
		t.Fatal("run without ffmpeg should not 200")
	}
}
