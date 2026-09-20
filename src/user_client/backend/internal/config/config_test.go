package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func hasField(errs []FieldError, field string) bool {
	for _, err := range errs {
		if err.Field == field {
			return true
		}
	}
	return false
}

func TestDefaultAndLocalProjection(t *testing.T) {
	cfg := Default()
	if cfg.Dedup.TemporalProcessing.InterpolationProbability != 0.6 || cfg.Dedup.TemporalProcessing.InterpolationMode != "linear" {
		t.Fatal("完整内存默认值错误")
	}
	if len(cfg.Overlay.Title.Texts) != 15 || len(cfg.Overlay.ScrollingText.Texts) != 15 {
		t.Fatalf("默认文案数量错误: title=%d scrolling=%d", len(cfg.Overlay.Title.Texts), len(cfg.Overlay.ScrollingText.Texts))
	}
	if cfg.Overlay.Title.Texts[0] != "[爆] 高能名场面" || cfg.Overlay.Title.Texts[14] != "年度最佳实至名归" || cfg.Overlay.ScrollingText.Texts[14] != "细节控狂喜" {
		t.Fatal("默认文案未恢复 HEAD 原文")
	}
	cfg.Overlay.Title.FontFile = "title.ttf"
	cfg.Overlay.Title.FontBold = true
	cfg.Overlay.Title.FontStrokePX = RangeF{1, 2}
	cfg.Overlay.Title.ScrollSpeedPXPerSec = RangeF{3, 4}
	cfg.Overlay.ScrollingText.TopEnabled = true
	cfg.Overlay.ScrollingText.FontFile = "scroll.ttf"
	cfg.Overlay.ScrollingText.FontBold = true
	cfg.Overlay.ScrollingText.FontStrokePX = RangeF{2, 3}
	overlay := cfg.Overlay
	raw, err := MarshalLocal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	local, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !local.CoreEmpty() || local.Clip.Cropping.WindowDurationSec != (RangeF{600, 720}) {
		t.Fatal("本地投影应保留 clip.cropping.window_duration_sec 并清空服务端核心字段")
	}
	if !reflect.DeepEqual(local.Overlay, overlay) {
		t.Fatalf("完整 Overlay 往返丢失字段:\nwant=%+v\ngot=%+v", overlay, local.Overlay)
	}
}

func TestMergeCoreUsesCompleteLocalOverlay(t *testing.T) {
	local := Default()
	local.Overlay.Title.FontFile = "local-title.ttf"
	local.Overlay.Title.FontStrokePX = RangeF{2, 4}
	local.Overlay.Title.Texts = []string{"local title"}
	local.Overlay.ScrollingText.TopEnabled = true
	local.Overlay.ScrollingText.FontFile = "local-scroll.ttf"
	local.Overlay.ScrollingText.SpeedPXPerSec = RangeF{33, 44}
	local.Overlay.ScrollingText.Texts = []string{"local scroll"}
	core := DefaultCoreProfile()
	core.Overlay.Title.FontFile = "remote-title.ttf"
	core.Overlay.Title.Texts = []string{"remote"}
	core.Overlay.ScrollingText.FontFile = "remote-scroll.ttf"
	core.Overlay.ScrollingText.Texts = []string{"remote"}

	merged := MergeCore(local, core)
	if !reflect.DeepEqual(merged.Overlay, local.Overlay) {
		t.Fatalf("MergeCore 应由本地完整 Overlay 覆盖远端:\nwant=%+v\ngot=%+v", local.Overlay, merged.Overlay)
	}
}

func TestValidateFinalPathsAndCoreEmpty(t *testing.T) {
	cfg := Default()
	cfg.Concurrency.TaskScheduling.WorkerCount = 65
	if !hasField(cfg.Validate(), "concurrency.task_scheduling.worker_count") {
		t.Fatal("并发错误未使用最终路径")
	}

	cfg = Default()
	cfg.Dedup.TemporalProcessing.InterpolationProbability = 1.01
	cfg.Dedup.TemporalProcessing.InterpolationMode = "nearest"
	cfg.Overlay.Title.FontFile = `dir/title.ttf`
	cfg.Overlay.ScrollingText.FontStrokePX = RangeF{0, 7}
	for _, field := range []string{
		"dedup.temporal_processing.interpolation_probability",
		"dedup.temporal_processing.interpolation_mode",
		"overlay.title.font_file",
		"overlay.scrolling_text.font_stroke_px",
	} {
		if !hasField(cfg.Validate(), field) {
			t.Fatalf("未返回最终字段路径 %q: %+v", field, cfg.Validate())
		}
	}

	localRaw, err := MarshalLocal(Default())
	if err != nil {
		t.Fatal(err)
	}
	local, err := DecodeLocal(localRaw)
	if err != nil {
		t.Fatal(err)
	}
	if errs := local.Validate(); len(errs) != 0 {
		t.Fatalf("CoreEmpty 本地投影不应误报服务端核心字段: %+v", errs)
	}
	local.Concurrency.TaskScheduling.WorkerCount = 65
	if !hasField(local.Validate(), "concurrency.task_scheduling.worker_count") {
		t.Fatal("本地存在非零并发时仍应沿用旧校验")
	}
}

func TestDecodeLocalRejectsIncompleteAndExtraShape(t *testing.T) {
	valid, err := MarshalLocal(Default())
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(fn func(map[string]any)) []byte {
		var value map[string]any
		if err := json.Unmarshal(valid, &value); err != nil {
			t.Fatal(err)
		}
		fn(value)
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	cases := map[string][]byte{
		"empty domains": []byte(`{"project":"","src_dir":"","out_dir":"","episode_regex":"","episode_files":[],"master_file":"","out_name":"","versions_per_process":0,"clip":{},"overlay":{},"env":{"font":"","proxy":"","ffmpeg_url":""}}`),
		"missing top": mutate(func(v map[string]any) {
			delete(v, "project")
		}),
		"extra top": mutate(func(v map[string]any) {
			v["extra"] = true
		}),
		"missing clip nested": mutate(func(v map[string]any) {
			delete(v["clip"].(map[string]any)["cropping"].(map[string]any)["window_duration_sec"].(map[string]any), "max")
		}),
		"extra clip nested": mutate(func(v map[string]any) {
			v["clip"].(map[string]any)["cropping"].(map[string]any)["max_head_trim_sec"] = 1
		}),
		"missing overlay nested": mutate(func(v map[string]any) {
			delete(v["overlay"].(map[string]any)["title"].(map[string]any), "font_file")
		}),
		"extra overlay nested": mutate(func(v map[string]any) {
			v["overlay"].(map[string]any)["top_band"].(map[string]any)["width"] = 100
		}),
		"missing env nested": mutate(func(v map[string]any) {
			delete(v["env"].(map[string]any), "proxy")
		}),
		"extra env nested": mutate(func(v map[string]any) {
			v["env"].(map[string]any)["extra"] = true
		}),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeLocal(raw); err == nil {
				t.Fatal("应拒绝不精确的本地投影 shape")
			}
		})
	}
}

func TestLoadRejectsLegacyAndUnknownSchema(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"legacy":  `{"concat":{},"clip":{},"params":{},"colors":{},"texts":{},"encode":{}}`,
		"unknown": `{"master":{},"clip":{},"dedup":{},"overlay":{},"encoding":{},"spec":{},"concurrency":{},"params":{}}`,
		"missing": `{"master":{},"clip":{},"dedup":{},"overlay":{},"encoding":{},"spec":{}}`,
	} {
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(p); err == nil {
			t.Fatalf("%s 应拒绝", name)
		}
	}
}

func TestSaveLoadNewSchema(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	want := Default()
	want.Overlay.Title.FontFile = "title.ttf"
	want.Overlay.Title.FontStrokePX = RangeF{1, 2}
	want.Overlay.ScrollingText.TopEnabled = true
	want.Overlay.ScrollingText.FontFile = "scroll.ttf"
	want.Overlay.ScrollingText.Texts = []string{"完整本地页面"}
	if err := want.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got.CoreEmpty() || got.Clip.Cropping.WindowDurationSec != (RangeF{600, 720}) || !reflect.DeepEqual(got.Overlay, want.Overlay) {
		t.Fatalf("本地投影往返错误: %+v", got)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err = json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"master", "dedup", "encoding", "spec", "concurrency", "concat", "params", "colors", "texts", "encode"} {
		if _, ok := top[forbidden]; ok {
			t.Fatalf("本地投影出现禁止顶层键 %s", forbidden)
		}
	}
}

func TestRenderOutName(t *testing.T) {
	got, err := RenderOutName("x-{task}-{seq:03d}.mp4", "", "7", 4)
	if err != nil || got != "x-7-004.mp4" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}
