package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalProjectionRoundTrip(t *testing.T) {
	want := Default()
	want.Project = "测试项目"
	want.SrcDir = `W:\素材`
	want.OutDir = `W:\输出`
	want.OutName = "测试-{task}-{seq:03d}.mp4"
	want.VersionsPerProcess = 7
	want.MasterFile = `W:\母带.mp4`
	want.EpisodeFiles = []string{"第1集.mp4"}
	want.Master.Bookends.IntroEnabled = true
	want.Master.Bookends.IntroPath = `W:\片头.mp4`
	want.Master.Cropping.Mode = "window"
	want.Master.Cropping.WindowDurationSec = RangeF{120, 180}
	want.Overlay.TopBand.Enabled = false
	want.Env = EnvCfg{Font: "msyh.ttc", Proxy: "http://127.0.0.1:7897"}

	raw, err := MarshalLocal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeLocal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Project != want.Project || got.SrcDir != want.SrcDir || got.OutDir != want.OutDir ||
		got.OutName != want.OutName || got.VersionsPerProcess != want.VersionsPerProcess ||
		got.MasterFile != want.MasterFile || got.Env != want.Env {
		t.Fatalf("任务级标量往返不一致: %+v", got)
	}
	if got.Master.Bookends != want.Master.Bookends || got.Master.Cropping.Mode != "window" ||
		got.Master.Cropping.WindowDurationSec != (RangeF{120, 180}) {
		t.Fatalf("master 本地可见域往返不一致: %+v", got.Master)
	}
	if got.Overlay.TopBand.Enabled != false {
		t.Fatal("overlay 应整组往返")
	}
	if !got.CoreEmpty() {
		t.Fatal("本地投影解码后秘方域必须为零")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, domain := range []string{"clip", "dedup", "encoding", "spec", "concurrency", "highlight"} {
		if _, ok := top[domain]; ok {
			t.Fatalf("本地投影不得含 %s 域", domain)
		}
	}
}

func TestDefaultLocalIsFactoryLocalOnly(t *testing.T) {
	c := DefaultLocal()
	if !c.CoreEmpty() {
		t.Fatal("出厂本地态秘方域必须为零")
	}
	if c.Master.Cropping.Mode != "shuffle" {
		t.Fatalf("出厂裁剪模式应为 shuffle,实际 %q", c.Master.Cropping.Mode)
	}
	if c.Project == "" || !c.Overlay.TopBand.Enabled {
		t.Fatal("出厂本地态应保留可见域默认值")
	}
	if c.Env.Font != "" {
		t.Fatal("env 不进用户版界面,出厂默认应清空")
	}
}

func TestDecodeLocalStripsTaskSnapshotFields(t *testing.T) {
	raw, err := MarshalLocal(DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	raw, err = WithTaskMode(raw, "highlight")
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	object["highlight"] = json.RawMessage(`{"version":3}`)
	raw, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeLocal(raw)
	if err != nil {
		t.Fatalf("任务快照形态应可解码: %v", err)
	}
	if !got.CoreEmpty() {
		t.Fatal("解码后秘方域必须为零")
	}
	mode, present, err := SnapshotTaskMode(raw)
	if err != nil || !present || mode != "highlight" {
		t.Fatalf("快照模式读回: %q present=%v err=%v", mode, present, err)
	}
}

func TestMergeCoreLocalPriority(t *testing.T) {
	core := DefaultCoreProfile()
	core.Overlay.TopBand.Enabled = false
	core.Master.Bookends.IntroEnabled = true
	core.Master.Cropping.Mode = "full"
	core.Master.Cropping.WindowDurationSec = RangeF{600, 720}
	core.Master.Assembly.TargetDurationSec = 1234
	// 生产默认秘方已清空,这里显式灌非零值,避免「零==零」恒真断言
	core.Dedup.GeometryTransform.PixelShiftPX = RangeF{10, 18}
	core.Concurrency.TaskScheduling.WorkerCount = 3

	for _, tc := range []struct {
		name        string
		localMode   string
		localWindow RangeF
		wantWindow  RangeF
	}{
		{"本地窗口有效则本地胜", "window", RangeF{120, 180}, RangeF{120, 180}},
		{"本地 min<=0 取参数库", "window", RangeF{0, 180}, RangeF{600, 720}},
		{"本地区间非法取参数库", "window", RangeF{200, 100}, RangeF{600, 720}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := DefaultLocal()
			local.Overlay.TopBand.Enabled = true
			local.Master.Bookends.IntroEnabled = false
			local.Master.Cropping.Mode = tc.localMode
			local.Master.Cropping.WindowDurationSec = tc.localWindow

			got := MergeCore(local, core)
			if !got.Overlay.TopBand.Enabled {
				t.Fatal("overlay 必须恒取本地")
			}
			if got.Master.Bookends.IntroEnabled {
				t.Fatal("master.bookends 必须恒取本地")
			}
			if got.Master.Cropping.Mode != tc.localMode {
				t.Fatalf("cropping.mode 必须恒取本地,实际 %q", got.Master.Cropping.Mode)
			}
			if got.Master.Cropping.WindowDurationSec != tc.wantWindow {
				t.Fatalf("window_duration_sec 期望 %+v,实际 %+v", tc.wantWindow, got.Master.Cropping.WindowDurationSec)
			}
			if got.Master.Assembly.TargetDurationSec != 1234 {
				t.Fatal("master 必须恒取参数库")
			}
			if got.Dedup.GeometryTransform.PixelShiftPX != core.Dedup.GeometryTransform.PixelShiftPX {
				t.Fatal("dedup 必须恒取参数库")
			}
			if got.Concurrency.TaskScheduling.WorkerCount != core.Concurrency.TaskScheduling.WorkerCount {
				t.Fatal("concurrency 必须恒取参数库")
			}
			if local.Master.Assembly.TargetDurationSec == 1234 {
				t.Fatal("MergeCore 不得改写本地配置")
			}
		})
	}
}

func TestZeroizeCoreKeepsLocalDomains(t *testing.T) {
	c := Default()
	c.Master.Bookends.IntroEnabled = true
	c.Master.Cropping.Mode = "window"
	c.Master.Cropping.WindowDurationSec = RangeF{120, 180}
	c.Overlay.Title.TopEnabled = true
	c.Env.Proxy = "http://127.0.0.1:7897"
	c.Project = "保留项目"

	c.ZeroizeCore()
	if !c.CoreEmpty() {
		t.Fatal("清零后秘方域必须为零")
	}
	if !c.Master.Bookends.IntroEnabled || c.Master.Cropping.Mode != "window" ||
		c.Master.Cropping.WindowDurationSec != (RangeF{120, 180}) {
		t.Fatalf("master 本地可见域必须存活: %+v", c.Master)
	}
	if !c.Overlay.Title.TopEnabled {
		t.Fatal("overlay 必须整组存活")
	}
	if c.Project != "保留项目" || c.Env.Proxy != "http://127.0.0.1:7897" {
		t.Fatal("任务级标量与 env 必须存活")
	}
}

func TestLoadLocalWithReportMissingFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	c, rep, err := LoadLocalWithReport(p)
	if err != nil {
		t.Fatal(err)
	}
	if rep.LegacyFull || rep.BackupPath != "" {
		t.Fatalf("缺失文件不应有副作用: %+v", rep)
	}
	if !c.CoreEmpty() {
		t.Fatal("缺失文件应起步于本地出厂态")
	}
}

func TestLoadLocalWithReportUnrecognizedBacksUp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	body := []byte(`{"project":"坏文件","unknown_domain":{}}`)
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	c, rep, err := LoadLocalWithReport(p)
	if err == nil {
		t.Fatal("无法识别的文件应报非致命错误")
	}
	if rep.BackupPath == "" {
		t.Fatal("应备份原文件")
	}
	backed, rerr := os.ReadFile(rep.BackupPath)
	if rerr != nil || string(backed) != string(body) {
		t.Fatalf("备份内容应与原文件一致: %v", rerr)
	}
	if !c.CoreEmpty() {
		t.Fatal("应回退本地出厂态")
	}
}

func TestDecodeLocalRejectsUnknownAndMissing(t *testing.T) {
	valid, err := MarshalLocal(Default())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(valid, &object); err != nil {
		t.Fatal(err)
	}
	withUnknown, _ := json.Marshal(map[string]any{"project": "x", "master": object["master"]})
	if _, err := DecodeLocal(withUnknown); err == nil {
		t.Fatal("本地投影不得接受秘方域")
	}
	delete(object, "overlay")
	missing, _ := json.Marshal(object)
	if _, err := DecodeLocal(missing); err == nil {
		t.Fatal("缺少 overlay 域应拒绝")
	}
}

func TestDecodeLocalNormalizesEmptyCropMode(t *testing.T) {
	raw, err := MarshalLocal(Default())
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	var master map[string]json.RawMessage
	if err := json.Unmarshal(object["master"], &master); err != nil {
		t.Fatal(err)
	}
	var cropping map[string]json.RawMessage
	if err := json.Unmarshal(master["cropping"], &cropping); err != nil {
		t.Fatal(err)
	}
	cropping["mode"] = json.RawMessage(`""`)
	master["cropping"], _ = json.Marshal(cropping)
	object["master"], _ = json.Marshal(master)
	patched, _ := json.Marshal(object)

	c, err := DecodeLocal(patched)
	if err != nil {
		t.Fatal(err)
	}
	if c.Master.Cropping.Mode != "full" {
		t.Fatalf("空串 mode 应迁移为 full,实际 %q", c.Master.Cropping.Mode)
	}
}
