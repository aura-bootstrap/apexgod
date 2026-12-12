package userapp

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
)

func TestSubtitleTaskUsesConfigWithoutRequestOverlay(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })

	put := httptest.NewRecorder()
	s.routes().ServeHTTP(put, httptest.NewRequest("PUT", "/api/config", strings.NewReader(
		`{"subtitle":{"processing":{"mode":"remove"},"detection":{"inpaint_mode":"lama","ocr_model":"PP_OCRv5_MOBILE"},"text":{"conversion":"t2s","rewrite":false},"style":{"override_font":false,"font_file":"GlobalFont.otf"}}}`)))
	if put.Code != 200 {
		t.Fatalf("保存全局字幕配置失败: %d %s", put.Code, put.Body)
	}
	loaded, err := s.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Subtitle.Processing.Mode != "remove" || loaded.Subtitle.Detection.InpaintMode != "lama" || loaded.Subtitle.Detection.OCRModel != "PP_OCRv5_MOBILE" || loaded.Subtitle.Text.Conversion != "t2s" || loaded.Subtitle.Text.Rewrite || loaded.Subtitle.Style.OverrideFont || loaded.Subtitle.Style.FontFile != "GlobalFont.otf" {
		t.Fatalf("全局字幕配置回读错误: %+v", loaded.Subtitle)
	}

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(
		`{"name":"全局字幕任务","src_dir":`+jsonq(src)+`,"episode_regex":"^第(\\d+)集\\.mp4$"}`)))
	if rec.Code != 201 {
		t.Fatalf("无任务字幕字段创建失败: %d %s", rec.Code, rec.Body)
	}
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	taskInfo := created["task"].(map[string]any)
	task, err := s.taskDB.GetTask(int64(taskInfo["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if frozen.Subtitle.Processing.Mode != "remove" || frozen.Subtitle.Detection.InpaintMode != "lama" || frozen.Subtitle.Detection.OCRModel != "PP_OCRv5_MOBILE" || frozen.Subtitle.Text.Conversion != "t2s" || frozen.Subtitle.Text.Rewrite || frozen.Subtitle.Style.OverrideFont || frozen.Subtitle.Style.FontFile != "GlobalFont.otf" {
		t.Fatalf("任务未冻结全局字幕配置: %+v", frozen.Subtitle)
	}

	put = httptest.NewRecorder()
	s.routes().ServeHTTP(put, httptest.NewRequest("PUT", "/api/config", strings.NewReader(
		`{"subtitle":{"detection":{"inpaint_mode":"propainter","ocr_model":"PP_OCRv5_SERVER"}}}`)))
	if put.Code != 200 {
		t.Fatalf("修改后续全局字幕配置失败: %d %s", put.Code, put.Body)
	}
	resumed, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Subtitle.Detection.InpaintMode != "lama" || resumed.Subtitle.Detection.OCRModel != "PP_OCRv5_MOBILE" {
		t.Fatalf("续跑不应跟随后续全局模型配置: %+v", resumed.Subtitle.Detection)
	}
}

func TestSubtitleTaskSnapshotAndResumeOverlay(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "素材")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("POST", "/api/tasks", strings.NewReader(body)))
		return rec
	}
	body := `{"name":"字幕任务","src_dir":` + jsonq(src) + `,"episode_regex":"^第(\\d+)集\\.mp4$","subtitle":{"processing":{"mode":"remove"},"text":{"conversion":"t2s","rewrite":false},"style":{"override_font":false,"font_file":"TaskFont.otf"}}}`
	rec := post(body)
	if rec.Code != 201 {
		t.Fatalf("创建字幕任务失败: %d %s", rec.Code, rec.Body)
	}
	var created map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	taskInfo := created["task"].(map[string]any)
	params := taskInfo["params_json"].(string)
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal([]byte(params), &snapshot); err != nil {
		t.Fatal(err)
	}
	var subtitle map[string]json.RawMessage
	if err := json.Unmarshal(snapshot["subtitle"], &subtitle); err != nil {
		t.Fatal(err)
	}
	if len(subtitle) != 4 || subtitle["processing"] == nil || subtitle["detection"] == nil || subtitle["mode"] != nil {
		t.Fatalf("快照只能保存 processing/detection/text/style 七叶: %s", snapshot["subtitle"])
	}
	var detection struct {
		InpaintMode string `json:"inpaint_mode"`
		OCRModel    string `json:"ocr_model"`
	}
	if err := json.Unmarshal(subtitle["detection"], &detection); err != nil || detection.InpaintMode != "sttn-auto" || detection.OCRModel != "PP_OCRv5_SERVER" {
		t.Fatalf("快照未冻结修复与检测模型: %+v, err=%v", detection, err)
	}
	if _, exists := subtitle["output"]; exists {
		t.Fatal("快照不得冻结 output")
	}
	task, err := s.taskDB.GetTask(int64(taskInfo["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Subtitle.Processing.Mode != "remove" || resumed.Subtitle.Text.Conversion != "t2s" || resumed.Subtitle.Text.Rewrite || resumed.Subtitle.Style.OverrideFont || resumed.Subtitle.Style.FontFile != "TaskFont.otf" {
		t.Fatalf("续跑字幕选择恢复错误: %+v", resumed.Subtitle)
	}
	core := config.DefaultCoreProfile()
	core.Subtitle.Detection.BandStart = 0.71
	core.Subtitle.Output.CRF = 29
	merged := config.MergeCore(resumed, core)
	if merged.Subtitle.Processing.Mode != "remove" || merged.Subtitle.Text.Conversion != "t2s" || merged.Subtitle.Detection.BandStart != 0.71 || merged.Subtitle.Output.CRF != 29 {
		t.Fatalf("续跑应以当次服务器 Core 叠加高级参数: %+v", merged.Subtitle)
	}

	// 老任务没有 subtitle 键，仅内存恢复 off，原 ParamsJSON 不变。
	oldParams := strings.Replace(params, `"subtitle":`+string(snapshot["subtitle"])+`,`, "", 1)
	oldParams = strings.Replace(oldParams, `,"subtitle":`+string(snapshot["subtitle"]), "", 1)
	if oldParams == params {
		t.Fatal("测试应能移除快照 subtitle 键")
	}
	task.ParamsJSON = oldParams
	legacy, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Subtitle.Processing.Mode != "off" || legacy.Subtitle.Text.Conversion != "none" || task.ParamsJSON != oldParams {
		t.Fatal("旧任务应恢复 off 且不得改写存储字节")
	}

	delete(subtitle, "processing")
	subtitle["mode"] = json.RawMessage(`"remove"`)
	snapshot["subtitle"], err = json.Marshal(subtitle)
	if err != nil {
		t.Fatal(err)
	}
	legacyRootParams, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	task.ParamsJSON = string(legacyRootParams)
	if _, err = cfgFromTask(task); err == nil {
		t.Fatal("旧根 mode 任务快照必须拒绝续跑")
	}
	if task.ParamsJSON != string(legacyRootParams) {
		t.Fatal("拒绝旧根 mode 不得改写任务存储字节")
	}

	legacyBody := strings.Replace(body, `"processing":{"mode":"remove"}`, `"mode":"remove"`, 1)
	if rec := post(legacyBody); rec.Code != 400 {
		t.Fatalf("旧请求根 mode 应严格拒绝: %d %s", rec.Code, rec.Body)
	}

	if rec := post(`{"src_dir":` + jsonq(src) + `,"episode_regex":"^(.*)$","subtitle":{"processing":{"mode":"off"},"unknown":true}}`); rec.Code != 400 {
		t.Fatalf("字幕未知字段应严格拒绝: %d %s", rec.Code, rec.Body)
	}
	if rec := post(`{"src_dir":` + jsonq(src) + `,"episode_regex":"^(.*)$","subtitle":{"processing":{"mode":"invalid"}}}`); rec.Code != 422 {
		t.Fatalf("非法字幕模式应拒绝: %d %s", rec.Code, rec.Body)
	}
}
