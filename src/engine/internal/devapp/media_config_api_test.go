package devapp

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
)

func TestLegacyClipHistoryReadAndCopyUseLatestSchema(t *testing.T) {
	s := newParamsTestServer(t)
	legacy := legacyClipParamsPayload(t, 900)
	version, err := s.taskDB.AddConfigHistory(legacy)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/config/history/"+strconv.FormatInt(version, 10), nil))
	if rec.Code != 200 {
		t.Fatalf("旧历史详情: %d %s", rec.Code, rec.Body)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &object); err != nil {
		t.Fatal(err)
	}
	if _, exists := object["clip"]; exists {
		t.Fatal("历史详情响应不得包含 clip")
	}
	var historical config.Config
	if err := config.DecodeStrict(rec.Body.Bytes(), &historical); err != nil || historical.Master.Cropping.Mode != "shuffle" {
		t.Fatalf("旧历史应返回等价 master: %+v err=%v", historical.Master.Cropping, err)
	}
	stored, ok, err := s.taskDB.GetConfigHistory(version)
	if err != nil || !ok || stored != legacy {
		t.Fatal("历史详情读取不得改写物理存储")
	}
	historyResponse := rec.Body.String()
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(historyResponse)))
	if rec.Code != 200 {
		t.Fatalf("复制旧历史为最新版本: %d %s", rec.Code, rec.Body)
	}
	latest, err := s.taskDB.LatestConfigVersion()
	if err != nil || latest != version {
		t.Fatalf("等值复制应复用原版本且不改写旧存储: %d err=%v", latest, err)
	}
	current, currentVersion, err := s.currentParams()
	if err != nil || currentVersion != version || current.Master.Cropping.Mode != "shuffle" {
		t.Fatalf("复制后的当前读取副本应为最新 Schema: v=%d mode=%q err=%v", currentVersion, current.Master.Cropping.Mode, err)
	}
}

func TestOldSnapshotRestoreDisablesNewMediaFeatures(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	cfg := configfixture.FullConfig()
	cfg.Dedup.DisplayMatrix.ZeroKeyValues = true
	cfg.Master.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: "intro.mp4", OutroEnabled: true, OutroPath: "outro.mp4"}
	cfg.Overlay.TemplateFusion = config.TemplateFusionCfg{Enabled: true, Mode: "mode2", SkipSeconds: 2, Opacity: .8}

	raw, err := json.Marshal(configfixture.FullConfig())
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]any
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	delete(old["dedup"].(map[string]any), "display_matrix")
	delete(old["master"].(map[string]any), "bookends")
	delete(old["overlay"].(map[string]any), "template_fusion")
	raw, err = json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	version, err := s.taskDB.AddConfigHistory(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	// 双落点夹具:完整配置 seeding 为当前参数版本(旧快照留在历史里供 GET 取用),
	// 本机可见字段落 config.json。顺序不可颠倒——当前参数必须是完整配置。
	payload, err := config.MarshalParams(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveParams(payload); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveLocal(s.cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/config/history/"+strconv.FormatInt(version, 10), nil))
	if rec.Code != 200 {
		t.Fatalf("history: %d %s", rec.Code, rec.Body)
	}
	var historical config.Config
	if err := config.DecodeStrict(rec.Body.Bytes(), &historical); err != nil {
		t.Fatal(err)
	}
	if historical.Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatal("old history enabled matrix")
	}
	if historical.Master.Bookends != (config.BookendsCfg{}) || historical.Overlay.TemplateFusion.Enabled || historical.Overlay.TemplateFusion.SkipSeconds != 5 || historical.Overlay.TemplateFusion.Opacity != .5 {
		t.Fatalf("old history did not receive disabled defaults: %+v %+v", historical.Master.Bookends, historical.Overlay.TemplateFusion)
	}

	// A partial edit must preserve already enabled media features.
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(`{"master":{"cropping":{"mode":"full"}}}`)))
	if rec.Code != 200 {
		t.Fatalf("partial update: %d %s", rec.Code, rec.Body)
	}
	got, err := s.composedConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatal("partial edit reset matrix toggle")
	}
	if !got.Master.Bookends.IntroEnabled || !got.Overlay.TemplateFusion.Enabled {
		t.Fatal("partial edit reset media features")
	}

	// A complete old snapshot is a restore, so omitted new groups reset safely.
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(string(raw))))
	if rec.Code != 200 {
		t.Fatalf("snapshot restore: %d %s", rec.Code, rec.Body)
	}
	got, err = s.composedConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.Dedup.DisplayMatrix.ZeroKeyValues {
		t.Fatal("old restore retained enabled matrix")
	}
	if got.Master.Bookends != (config.BookendsCfg{}) || got.Overlay.TemplateFusion.Enabled || got.Overlay.TemplateFusion.SkipSeconds != 5 || got.Overlay.TemplateFusion.Opacity != .5 {
		t.Fatalf("restore retained enabled media features: %+v %+v", got.Master.Bookends, got.Overlay.TemplateFusion)
	}
}

func TestMediaConfigUpdateRejectsUnknownFields(t *testing.T) {
	root := t.TempDir()
	s := &server{cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(`{"master":{"bookends":{"intro_enabeld":true}}}`)))
	if rec.Code != 400 {
		t.Fatalf("unknown field accepted: %d %s", rec.Code, rec.Body)
	}
}

// The UI enables media features before the user can choose their paths.
// Each edit must survive autosave, while the runnable config stays strict.
func TestMediaConfigAutosaveBeforeSelectingPaths(t *testing.T) {
	tests := []struct{ name, enable, field, selectPath string }{
		{"intro", `{"master":{"bookends":{"intro_enabled":true}}}`, "master.bookends.intro_path", `{"master":{"bookends":{"intro_path":"intro.mp4"}}}`},
		{"outro", `{"master":{"bookends":{"outro_enabled":true}}}`, "master.bookends.outro_path", `{"master":{"bookends":{"outro_path":"outro.mov"}}}`},
	}
	for _, tc := range tests {
		for _, full := range []bool{false, true} {
			t.Run(tc.name+"/full="+strconv.FormatBool(full), func(t *testing.T) {
				root := t.TempDir()
				s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
				s.initTaskDB()
				t.Cleanup(func() { s.taskDB.Close() })
				put := func(body string) {
					t.Helper()
					if full {
						cfg, err := s.composedConfig()
						if err != nil {
							cfg = configfixture.FullConfig()
						}
						if err := json.Unmarshal([]byte(body), cfg); err != nil {
							t.Fatal(err)
						}
						raw, err := json.Marshal(cfg)
						if err != nil {
							t.Fatal(err)
						}
						body = string(raw)
					}
					rec := httptest.NewRecorder()
					s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(body)))
					if rec.Code != 200 {
						t.Fatalf("autosave: %d %s", rec.Code, rec.Body)
					}
				}
				put(tc.enable)
				put(`{"overlay":{"template_fusion":{"skip_seconds":2,"opacity":0.8}}}`)
				cfg, err := s.composedConfig()
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, e := range cfg.Validate() {
					if e.Field == tc.field {
						found = true
					}
				}
				if !found {
					t.Fatalf("run validation lost required %s", tc.field)
				}
				if cfg.Overlay.TemplateFusion.SkipSeconds != 2 || cfg.Overlay.TemplateFusion.Opacity != .8 {
					t.Fatal("subsequent edits did not persist")
				}
				put(tc.selectPath)
				cfg, err = s.composedConfig()
				if err != nil {
					t.Fatal(err)
				}
				if errs := cfg.Validate(); len(errs) != 0 {
					t.Fatalf("completed configuration invalid: %+v", errs)
				}
			})
		}
	}
}

func TestMediaConfigAutosaveStillRejectsInvalidValues(t *testing.T) {
	for _, body := range []string{
		`{"overlay":{"template_fusion":{"enabled":true,"skip_seconds":-1}}}`,
		`{"overlay":{"template_fusion":{"enabled":true,"opacity":0}}}`,
		`{"overlay":{"template_fusion":{"opacity":1.1}}}`,
		`{"master":{"cropping":{"mode":"invalid"}}}`,
	} {
		t.Run(body, func(t *testing.T) {
			s := &server{cfgPath: filepath.Join(t.TempDir(), "config.json"), hub: newEventHub()}
			rec := httptest.NewRecorder()
			s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(body)))
			if rec.Code != 422 {
				t.Fatalf("invalid value accepted: %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestBundledModeConfigAutosave(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	for _, patch := range []string{
		`{"overlay":{"template_fusion":{"enabled":true}}}`,
		`{"overlay":{"template_fusion":{"mode":"mode2"}}}`,
		`{"overlay":{"template_fusion":{"skip_seconds":2}}}`,
	} {
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(patch)))
		if rec.Code != 200 {
			t.Fatalf("autosave: %d %s", rec.Code, rec.Body)
		}
	}
	cfg, err := s.composedConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Overlay.TemplateFusion.Mode != "mode2" || !cfg.Overlay.TemplateFusion.Enabled {
		t.Fatalf("lost mode: %+v", cfg.Overlay.TemplateFusion)
	}
	raw, _ := json.Marshal(cfg)
	if strings.Contains(string(raw), `"directory"`) {
		t.Fatal("new config still references external directory")
	}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(`{"overlay":{"template_fusion":{"mode":"invalid"}}}`)))
	if rec.Code != 422 {
		t.Fatalf("invalid mode accepted: %d", rec.Code)
	}
}

func TestDisplayMatrixAutosave(t *testing.T) {
	root := t.TempDir()
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json"), hub: newEventHub()}
	s.initTaskDB()
	t.Cleanup(func() { s.taskDB.Close() })
	if _, err := s.saveParams([]byte(paramsPayload(t, 900))); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		body := `{"dedup":{"display_matrix":{"zero_key_values":` + strconv.FormatBool(enabled) + `}}}`
		rec := httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("PUT", "/api/config", strings.NewReader(body)))
		if rec.Code != 200 {
			t.Fatalf("save: %d %s", rec.Code, rec.Body)
		}
		got, err := s.composedConfig()
		if err != nil || got.Dedup.DisplayMatrix.ZeroKeyValues != enabled {
			t.Fatalf("saved toggle: %v %v", got, err)
		}
		rec = httptest.NewRecorder()
		s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/config", nil))
		var readback config.Config
		if rec.Code != 200 {
			t.Fatalf("reload: %d %s", rec.Code, rec.Body)
		}
		if err := config.DecodeStrict(rec.Body.Bytes(), &readback); err != nil {
			t.Fatal(err)
		}
		if readback.Dedup.DisplayMatrix.ZeroKeyValues != enabled {
			t.Fatal("reload lost toggle")
		}
	}
}
