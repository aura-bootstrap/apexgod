package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"

	"fengshen-slicer/internal/config"
)

func TestFieldCoverage(t *testing.T) {
	defs := map[string]bool{}
	for _, fd := range fieldDefs() {
		defs[fd.Key] = true
	}
	for _, key := range leafKeys() {
		if !defs[key] {
			t.Fatalf("配置字段 %s 没有对应表单控件", key)
		}
	}
}

func TestGetSetRoundTrip(t *testing.T) {
	cfg := config.Default()
	for _, fd := range fieldDefs() {
		val, err := getField(cfg, fd.Key)
		if err != nil {
			t.Fatalf("get %s: %v", fd.Key, err)
		}
		if err := setField(cfg, fd.Key, val); err != nil {
			t.Fatalf("set %s with %q: %v", fd.Key, val, err)
		}
		val2, err := getField(cfg, fd.Key)
		if err != nil || val2 != val {
			t.Fatalf("round trip %s: %q != %q (%v)", fd.Key, val2, val, err)
		}
	}
}

func TestSetFieldTypes(t *testing.T) {
	cfg := config.Default()
	if err := setField(cfg, "concat.target_length", "1200"); err != nil {
		t.Fatal(err)
	}
	if cfg.Concat.TargetLength != 1200 {
		t.Fatalf("got %v", cfg.Concat.TargetLength)
	}
	if err := setField(cfg, "params.bar_alpha", "0.35~0.6"); err != nil {
		t.Fatal(err)
	}
	if cfg.Params.BarAlpha.Min != 0.35 || cfg.Params.BarAlpha.Max != 0.6 {
		t.Fatalf("got %+v", cfg.Params.BarAlpha)
	}
	if err := setField(cfg, "params.crf_choices", "27, 29"); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Params.CRFChoices) != 2 || cfg.Params.CRFChoices[1] != 29 {
		t.Fatalf("got %+v", cfg.Params.CRFChoices)
	}
	if err := setField(cfg, "texts.top", "第一条\n第二条"); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Texts.Top) != 2 || cfg.Texts.Top[1] != "第二条" {
		t.Fatalf("got %+v", cfg.Texts.Top)
	}
	if err := setField(cfg, "workers", "abc"); err == nil {
		t.Fatal("bad int should error")
	}
	if err := setField(cfg, "params.bar_alpha", "0.5"); err == nil {
		t.Fatal("range without ~ should error")
	}
}

func TestAppSmoke(t *testing.T) {
	test.NewApp()
	cfg := config.Default()
	win := test.NewWindow(nil)
	app := NewApp(win, cfg, t.TempDir()+"/config.json", t.TempDir())
	if app == nil {
		t.Fatal("app nil")
	}
	for _, cat := range categories {
		app.show(cat)
	}
	app.reload()
	app.save()
	if cfg.Validate() != nil {
		t.Fatal("default cfg should validate")
	}
}
