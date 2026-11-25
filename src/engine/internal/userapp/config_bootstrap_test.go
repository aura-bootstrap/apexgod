package userapp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/user/config"
)

func bootstrapTestCore() *config.CoreProfile {
	core := config.DefaultCoreProfile()
	core.Master.Cropping.Mode = "full"
	core.Master.Cropping.WindowDurationSec = config.RangeF{Min: 100, Max: 200}
	core.Master.Bookends.IntroEnabled = true
	core.Master.Bookends.IntroPath = `D:\intro.mp4`
	core.Overlay.TemplateFusion.Opacity = 0.77
	core.Highlight.Quality.MinHighlightsPerEpisode = 2
	core.Highlight.Quality.MaxHighlightsPerEpisode = 7
	core.Highlight.Quality.ScoringSelectionDisabled = true
	core.Highlight.Export = &config.HighlightExportCfg{Schema: 1, ExportDurationSeconds: domain.ExportDurationSeconds{Min: 5, Max: 15, Default: 15}}
	return core
}

func TestBootstrapConfigFileOnlineLatestAndEditProtection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.DefaultLocal().Save(path); err != nil {
		t.Fatal(err)
	}
	core := bootstrapTestCore()
	updated, err := bootstrapConfigFile(path, core)
	if err != nil || !updated {
		t.Fatalf("首次在线初始化失败: updated=%v err=%v", updated, err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Master.Cropping.Mode != "full" || cfg.Master.Cropping.WindowDurationSec != (config.RangeF{Min: 100, Max: 200}) || cfg.Master.Bookends.IntroPath != `D:\intro.mp4` {
		t.Fatalf("前段未取线上最新值: %+v", cfg.Master)
	}
	if cfg.Overlay.TemplateFusion.Opacity != 0.77 {
		t.Fatalf("蒙版未取线上最新值: %+v", cfg.Overlay.TemplateFusion)
	}
	if cfg.HighlightOverride.Quality.MinHighlightsPerEpisode == nil || *cfg.HighlightOverride.Quality.MinHighlightsPerEpisode != 2 || cfg.HighlightOverride.Quality.MaxHighlightsPerEpisode != 7 || cfg.HighlightExportOverride == nil || cfg.HighlightExportOverride.ExportDurationSeconds.Max != 15 {
		t.Fatalf("高光未取线上最新值: %+v %+v", cfg.HighlightOverride, cfg.HighlightExportOverride)
	}
	if cfg.HighlightOverride.Quality.ScoringSelectionDisabled == nil || *cfg.HighlightOverride.Quality.ScoringSelectionDisabled {
		t.Fatal("快速模式仍须本地默认关闭")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	_ = json.Unmarshal(raw, &object)
	if _, ok := object["env"]; ok {
		t.Fatal("内部 env 不应进入在线初始化")
	}
	if _, ok := object["out_name"]; ok {
		t.Fatal("内部 out_name 不应进入在线初始化")
	}
	if _, ok := object["highlight"].(map[string]any)["local"]; ok {
		t.Fatal("内部 highlight.local 不应进入在线初始化")
	}
	highlightObject := object["highlight"].(map[string]any)
	if exportObject, ok := highlightObject["export"].(map[string]any); ok {
		if _, exists := exportObject["schema"]; exists {
			t.Fatalf("非 UI 协议字段 export.schema 不应进入在线初始化: %s", raw)
		}
	}
	for key := range highlightObject["quality"].(map[string]any) {
		switch key {
		case "min_highlights_per_episode", "max_highlights_per_episode", "scoring_selection_disabled":
		default:
			t.Fatalf("非 UI 高光字段 quality.%s 不应进入在线初始化: %s", key, raw)
		}
	}
	for key := range highlightObject {
		switch key {
		case "quality", "export":
		default:
			t.Fatalf("非 UI 高光分组 highlight.%s 不应进入在线初始化: %s", key, raw)
		}
	}
	if _, err := os.Stat(configBootstrapStatePath(path)); err != nil {
		t.Fatal(err)
	}

	// An untouched bootstrap follows the next online version.
	core.Overlay.TemplateFusion.Opacity = 0.66
	core.Highlight.Quality.MaxHighlightsPerEpisode = 9
	updated, err = bootstrapConfigFile(path, core)
	if err != nil || !updated {
		t.Fatalf("untouched bootstrap did not refresh: updated=%v err=%v", updated, err)
	}
	cfg, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Overlay.TemplateFusion.Opacity != 0.66 || cfg.HighlightOverride.Quality.MaxHighlightsPerEpisode != 9 {
		t.Fatalf("online refresh lost: %+v %+v", cfg.Overlay.TemplateFusion, cfg.HighlightOverride.Quality)
	}

	// A local edit is never overwritten by a later server version.
	cfg.Overlay.TemplateFusion.Opacity = 0.11
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	core.Overlay.TemplateFusion.Opacity = 0.88
	updated, err = bootstrapConfigFile(path, core)
	if err != nil || updated {
		t.Fatalf("user edit was overwritten: updated=%v err=%v", updated, err)
	}
	cfg, err = config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Overlay.TemplateFusion.Opacity != 0.11 {
		t.Fatalf("user value lost: %+v", cfg.Overlay.TemplateFusion)
	}
}

func TestHandleGetConfigBootstrapsOnline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	s := &server{cfgPath: path, highlightServerReader: func(context.Context, json.RawMessage) (*config.CoreProfile, error) {
		return bootstrapTestCore(), nil
	}}
	recorder := httptest.NewRecorder()
	s.handleGetConfig(recorder, httptest.NewRequest("GET", "/api/config", nil))
	if recorder.Code != 200 || !s.bootstrapDone {
		t.Fatalf("bootstrap status: code=%d done=%v body=%s", recorder.Code, s.bootstrapDone, recorder.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	overlay := response["overlay"].(map[string]any)
	fusion := overlay["template_fusion"].(map[string]any)
	if fusion["opacity"] != 0.77 {
		t.Fatalf("GET did not return online overlay: %s", recorder.Body.String())
	}
	highlight := response["highlight"].(map[string]any)
	quality := highlight["quality"].(map[string]any)
	if quality["max_highlights_per_episode"] != float64(7) || quality["scoring_selection_disabled"] != false {
		t.Fatalf("GET did not return online highlight with local fast-off: %s", recorder.Body.String())
	}
}
