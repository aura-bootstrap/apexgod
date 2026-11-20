package userapp

import (
	"encoding/json"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/store"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalMediaSaveTaskAndResumeSnapshot(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	request := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}
	cfg := config.Default()
	cfg.Master.Cropping.Mode = "shuffle"
	cfg.Master.Bookends.IntroEnabled = true
	cfg.Overlay.TemplateFusion = config.TemplateFusionCfg{Enabled: true, Mode: "mode2", SkipSeconds: 1.25, Opacity: .3}
	raw, _ := json.Marshal(cfg)
	rec := request("PUT", "/api/config", string(raw))
	if rec.Code != 200 {
		t.Fatalf("enabled without file must save: %d %s", rec.Code, rec.Body.String())
	}
	cfg, err := config.Load(s.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Master.Cropping.Mode != "shuffle" || !cfg.Master.Bookends.IntroEnabled || cfg.Master.Bookends.IntroPath != "" {
		t.Fatal("save lost bookend")
	}
	disk, _ := os.ReadFile(s.cfgPath)
	if strings.Contains(string(disk), "display_matrix") {
		t.Fatal("server matrix written to local config")
	}
	cfg.Master.Bookends.IntroPath = filepath.Join(root, "intro.mp4")
	if err = cfg.Save(s.cfgPath); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"name": "media snapshot", "src_dir": root, "episode_regex": "(.)"})
	rec = request("POST", "/api/tasks", string(body))
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var response struct {
		Task store.Task `json:"task"`
	}
	if err = json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	snap := response.Task.ParamsJSON
	if strings.Contains(snap, "display_matrix") {
		t.Fatal("server matrix leaked into task")
	}
	cfg.Master.Cropping.Mode = "full"
	cfg.Master.Bookends = config.BookendsCfg{}
	cfg.Overlay.TemplateFusion = config.TemplateFusionCfg{Mode: "mode1", SkipSeconds: 5, Opacity: .5}
	if err = cfg.Save(s.cfgPath); err != nil {
		t.Fatal(err)
	}
	resumed, err := cfgFromTask(&response.Task)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Master.Cropping.Mode != "shuffle" || !resumed.Master.Bookends.IntroEnabled || resumed.Master.Bookends.IntroPath != filepath.Join(root, "intro.mp4") ||
		!resumed.Overlay.TemplateFusion.Enabled || resumed.Overlay.TemplateFusion.Mode != "mode2" ||
		resumed.Overlay.TemplateFusion.SkipSeconds != 1.25 || resumed.Overlay.TemplateFusion.Opacity != .3 {
		t.Fatalf("snapshot lost local media: %+v %+v", resumed.Master.Bookends, resumed.Overlay.TemplateFusion)
	}
}

func TestFreshInstallCropModeSaveWithoutReload(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	request := func(method, path string, value any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(value)
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(string(raw))))
		return rec
	}
	initial := request("GET", "/api/config", nil)
	if initial.Code != 200 {
		t.Fatal(initial.Body.String())
	}
	var view map[string]any
	if err := json.Unmarshal(initial.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	// Retain the exact first GET response, as the UI does when saving without reload.
	for _, mode := range []string{"full", "window", "shuffle", "full"} {
		view["master"].(map[string]any)["cropping"].(map[string]any)["mode"] = mode
		saved := request("PUT", "/api/config", view)
		if saved.Code != 200 {
			t.Fatalf("save mode=%q: %d %s", mode, saved.Code, saved.Body.String())
		}
		local, err := config.Load(s.cfgPath)
		if err != nil || local.Master.Cropping.Mode != mode || !local.CoreEmpty() {
			t.Fatalf("load mode=%q: %+v %v", mode, local, err)
		}
		created := request("POST", "/api/tasks", map[string]any{"src_dir": root, "episode_regex": "(.)"})
		if created.Code != 201 {
			t.Fatalf("create mode=%q: %s", mode, created.Body.String())
		}
		var response struct{ Task store.Task }
		if err = json.Unmarshal(created.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		resumed, err := cfgFromTask(&response.Task)
		if err != nil || resumed.Master.Cropping.Mode != mode {
			t.Fatalf("resume mode=%q: %+v %v", mode, resumed, err)
		}
	}
	view["master"].(map[string]any)["cropping"].(map[string]any)["window_duration_sec"] = map[string]any{"min": 10, "max": 5}
	if response := request("PUT", "/api/config", view); response.Code != 422 {
		t.Fatalf("inverted local duration accepted: %s", response.Body.String())
	}
	view["master"].(map[string]any)["cropping"].(map[string]any)["window_duration_sec"] = map[string]any{"min": 3, "max": 5}
	view["master"].(map[string]any)["cropping"].(map[string]any)["mode"] = "bad"
	if response := request("PUT", "/api/config", view); response.Code != 422 {
		t.Fatalf("invalid mode accepted: %s", response.Body.String())
	}
}
