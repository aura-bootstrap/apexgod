package timbre

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// TestMain 兼任模型媒体伪 ffprobe:被复制成同名 exe 召唤时按夹具应答。
func TestMain(m *testing.M) {
	modelMediaHelper()
	os.Exit(m.Run())
}

func TestParseAudioStreamJSON(t *testing.T) {
	dur, sr, err := parseAudioStreamJSON([]byte(`{"streams":[{"duration":"981.400","sample_rate":"48000"}]}`))
	if err != nil || dur != 981.4 || sr != 48000 {
		t.Fatalf("valid: %v %v %v", dur, sr, err)
	}
	if _, _, err := parseAudioStreamJSON([]byte(`{"streams":[]}`)); err == nil {
		t.Fatal("empty streams want error")
	}
	if _, _, err := parseAudioStreamJSON([]byte(`{"streams":[{"duration":"abc"}]}`)); err == nil {
		t.Fatal("bad duration want error")
	}
}

func TestExtractArgs(t *testing.T) {
	a := strings.Join(extractArgs("m.mp4", "o.wav"), " ")
	for _, want := range []string{"-vn", "-ac 2", "-ar 48000", "pcm_s16le"} {
		if !strings.Contains(a, want) {
			t.Fatalf("extract args missing %q: %s", want, a)
		}
	}
}

func TestMuxArgs(t *testing.T) {
	a := strings.Join(muxArgs("m.mp4", "mix.wav", "out.mp4", "", 981.4), " ")
	for _, want := range []string{"-map 0:v", "-map 1:a", "-c:v copy", "-c:a aac", "-b:a 128k", "atrim=0:981.4"} {
		if !strings.Contains(a, want) {
			t.Fatalf("mux args missing %q: %s", want, a)
		}
	}
	if strings.Contains(a, "-shortest") {
		t.Fatalf("mux args must not carry -shortest: %s", a)
	}
	if got := strings.Join(muxArgs("m.mp4", "mix.wav", "out.mp4", "192k", 981.4), " "); !strings.Contains(got, "-b:a 192k") {
		t.Fatalf("custom bitrate: %s", got)
	}
}

func TestMixArgsPassthrough(t *testing.T) {
	a := mixArgs("v.wav", "", "out.wav", 1, 1, "off", 0, 100)
	if len(a) != 6 || strings.Contains(strings.Join(a, " "), "filter_complex") {
		t.Fatalf("no-bgm want passthrough: %v", a)
	}
}

func TestMixArgsSeparated(t *testing.T) {
	a := strings.Join(mixArgs("v.wav", "b.wav", "out.wav", 0.95, 0.9, "warm", 5, 981.4), " ")
	for _, want := range []string{
		"volume=0.95", "volume=0.9",
		"equalizer=f=250:t=q:w=1:g=2.5", "equalizer=f=8000:t=q:w=1:g=-2.5",
		"atempo=1.05", "apad", "atrim=0:981.4",
		"amix=inputs=2:duration=first:normalize=0", "pcm_s16le",
	} {
		if !strings.Contains(a, want) {
			t.Fatalf("mix args missing %q: %s", want, a)
		}
	}
}

func TestMixArgsTempoZeroAndClamp(t *testing.T) {
	if got := strings.Join(mixArgs("v.wav", "b.wav", "o.wav", 1, 1, "off", 0, 100), " "); strings.Contains(got, "atempo") {
		t.Fatalf("tempo 0 must not emit atempo: %s", got)
	}
	if got := bgmTempoChain(200, 100); !strings.Contains(got, "atempo=2") {
		t.Fatalf("clamp high want atempo=2: %s", got)
	}
	if got := bgmTempoChain(-80, 100); !strings.Contains(got, "atempo=0.5") {
		t.Fatalf("clamp low want atempo=0.5: %s", got)
	}
	if bgmTempoChain(0, 100) != "" {
		t.Fatal("tempo 0 want empty chain")
	}
}

func TestBgmTiltFilters(t *testing.T) {
	if bgmTiltFilters("off") != "" || bgmTiltFilters("") != "" {
		t.Fatal("off/empty want empty")
	}
	if !strings.Contains(bgmTiltFilters("bright"), "g=3") {
		t.Fatal("bright want +3 treble")
	}
}

func writeVoiceLib(t *testing.T, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.wav", "b.wav"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("RIFF"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadLibraryErrors(t *testing.T) {
	if _, err := loadLibrary(t.TempDir()); err == nil {
		t.Fatal("missing manifest want error")
	}
	if _, err := loadLibrary(writeVoiceLib(t, `{"voices":[]}`)); err == nil {
		t.Fatal("empty voices want error")
	}
	if _, err := loadLibrary(writeVoiceLib(t, `{"voices":[{"id":"x","file":"nope.wav"}]}`)); err == nil {
		t.Fatal("missing voice file want error")
	}
	if _, err := loadLibrary(writeVoiceLib(t, `not json`)); err == nil {
		t.Fatal("bad json want error")
	}
}

func TestLibraryPick(t *testing.T) {
	lib, err := loadLibrary(writeVoiceLib(t, `{"voices":[
		{"id":"va","file":"a.wav","gender":"f","style":"calm","duration_sec":8},
		{"id":"vb","file":"b.wav","gender":"m","style":"bright","duration_sec":6}]}`))
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	v, err := lib.pick(rng, "random", "")
	if err != nil || (v.ID != "va" && v.ID != "vb") {
		t.Fatalf("random: %v %v", v, err)
	}
	first, _ := lib.pick(rng, "round_robin", "")
	second, _ := lib.pick(rng, "round_robin", "")
	third, _ := lib.pick(rng, "round_robin", "")
	if first.ID != "va" || second.ID != "vb" || third.ID != "va" {
		t.Fatalf("round_robin wrap: %s %s %s", first.ID, second.ID, third.ID)
	}
	v, err = lib.pick(rng, "fixed", "vb")
	if err != nil || v.ID != "vb" {
		t.Fatalf("fixed hit: %v %v", v, err)
	}
	if _, err = lib.pick(rng, "fixed", "ghost"); err == nil {
		t.Fatal("fixed miss want error")
	}
}

// round_robin 游标须跨出片持续推进:两次独立加载同目录(模拟两次出片)返回同一缓存实例。
func TestLibraryCachedRoundRobinProgress(t *testing.T) {
	dir := writeVoiceLib(t, `{"voices":[
		{"id":"va","file":"a.wav","gender":"f","style":"calm","duration_sec":8},
		{"id":"vb","file":"b.wav","gender":"m","style":"bright","duration_sec":6}]}`)
	rng := rand.New(rand.NewSource(1))
	l1, err := loadLibraryCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := l1.pick(rng, "round_robin", "")
	l2, err := loadLibraryCached(dir)
	if err != nil {
		t.Fatal(err)
	}
	if l1 != l2 {
		t.Fatal("同目录须返回缓存实例")
	}
	second, _ := l2.pick(rng, "round_robin", "")
	if first.ID != "va" || second.ID != "vb" {
		t.Fatalf("跨次推进: %s %s", first.ID, second.ID)
	}
}

func TestResolveVoiceDir(t *testing.T) {
	abs := os.TempDir()
	if !filepath.IsAbs(abs) {
		t.Skip("TempDir 非绝对路径")
	}
	previous := assetsVoicesRoot
	t.Cleanup(func() { SetVoicesRoot(previous) })
	SetVoicesRoot("")
	if got := resolveVoiceDir("exe", abs); got != abs {
		t.Fatalf("abs passthrough: %s", got)
	}
	if got := resolveVoiceDir("exe", "voices"); got != "" {
		t.Fatalf("default voices fell back to exeDir: %s", got)
	}
	manifestDir := filepath.Join(t.TempDir(), "manifest-voices")
	SetVoicesRoot(manifestDir)
	if got := resolveVoiceDir("exe", "voices"); got != manifestDir {
		t.Fatalf("default voices did not use manifest directory: %s", got)
	}
	if got := resolveVoiceDir("exe", "custom-voices"); got != filepath.Join("exe", "custom-voices") {
		t.Fatalf("custom relative library changed semantics: %s", got)
	}
}

func TestRangeFloat(t *testing.T) {
	if got := rangeFloat(rand.New(rand.NewSource(1)), config.RangeF{Min: 2, Max: 2}); got != 2 {
		t.Fatalf("max<=min want min: %v", got)
	}
	got := rangeFloat(rand.New(rand.NewSource(1)), config.RangeF{Min: 0.5, Max: 1.5})
	if got < 0.5 || got > 1.5 {
		t.Fatalf("out of range: %v", got)
	}
}

func TestProcessDisabledPassthrough(t *testing.T) {
	r := &ffmpeg.Runner{FFmpeg: "no-such-ffmpeg", FFprobe: "no-such-ffprobe"}
	out, rep, err := ProcessWithModels(context.Background(), r, config.DedupCfg{}, "m.mp4", t.TempDir(), "", func(string, ...any) {}, nil)
	if err != nil || out != "m.mp4" || rep.Fallback != "" || len(rep.Layers) != 0 {
		t.Fatalf("disabled want passthrough: %s %+v %v", out, rep, err)
	}
}

// 中心唯一语义:抽取失败即中止任务,母带保持原路径,不再回落 dsp/original。
func TestProcessExtractFailureIsFatal(t *testing.T) {
	cfg := config.DedupCfg{AudioTimbre: config.AudioTimbreCfg{Enabled: true, Fallback: "dsp"}}
	r := &ffmpeg.Runner{FFmpeg: "no-such-ffmpeg", FFprobe: "no-such-ffprobe"}
	out, rep, err := ProcessWithModels(context.Background(), r, cfg, "m.mp4", t.TempDir(), "", func(string, ...any) {}, nil)
	if err == nil {
		t.Fatal("extract failure must abort the task")
	}
	if out != "m.mp4" {
		t.Fatalf("failure want original path: %s", out)
	}
	if rep.Stage != "extract" || rep.Fallback != "" {
		t.Fatalf("want stage=extract and no fallback: %+v", rep)
	}
}

// 需要分离/转换却没有中心模型时 fail-closed,绝不静默出片。
func TestProcessMissingCenterModelsIsFatal(t *testing.T) {
	cfg := config.DedupCfg{AudioTimbre: config.AudioTimbreCfg{Enabled: true}}
	cfg.StemSeparation.Enabled = true
	r := &ffmpeg.Runner{FFmpeg: "no-such-ffmpeg", FFprobe: "no-such-ffprobe"}
	out, rep, err := ProcessWithModels(context.Background(), r, cfg, "m.mp4", t.TempDir(), "", func(string, ...any) {}, nil)
	if err == nil || out != "m.mp4" || rep.Stage != "separate" {
		t.Fatalf("missing models want fatal separate: %s %+v %v", out, rep, err)
	}
}
