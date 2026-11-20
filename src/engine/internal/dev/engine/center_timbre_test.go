package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/dedup"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
)

// Only child processes with this private flag act as media commands.
func init() {
	if os.Getenv("ENGINE_CENTER_MEDIA_HELPER") != "1" {
		return
	}
	args := strings.Join(os.Args[1:], " ")
	if !strings.Contains(args, "-show_entries") {
		if os.Getenv("ENGINE_CENTER_ENCODE_FAIL") == "1" {
			os.Exit(4)
		}
	}
	if strings.Contains(args, "format=duration") {
		fmt.Print("600\n")
	} else if strings.Contains(args, "stream=codec_type,duration") {
		fmt.Print(`{"streams":[{"codec_type":"video","duration":"600"},{"codec_type":"audio","duration":"600"}]}`)
	} else if strings.Contains(args, "-show_entries") {
		fmt.Print(`{"streams":[{"duration":"600","sample_rate":"48000","channels":2,"codec_name":"pcm_s16le"}],"format":{"format_name":"wav"}}`)
	} else if os.Args[len(os.Args)-1] == "-" {
		fmt.Print("fake media")
	} else if err := os.WriteFile(os.Args[len(os.Args)-1], []byte("fake media"), 0600); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func ordinaryCenterFixture(t *testing.T) (*config.Config, *ffmpeg.Runner, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.MasterFile = filepath.Join(dir, "master.mp4")
	if err := os.WriteFile(cfg.MasterFile, []byte("fake media"), 0600); err != nil {
		t.Fatal(err)
	}
	// 假媒体助手只写十来个字节，最小文件体积门槛会把它判成失败版本。
	cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
	// 开发版默认开 GOP 随机化,而它与体积门槛互斥;门槛既已关掉,随机化也须归零。
	cfg.Dedup.EncodingVariation.GopJitter = config.RangeF{}
	// 容器元数据伪装要解析真实 MP4 box，假产物不是容器，改标签必然失败。
	cfg.Dedup.ContainerMetadata.MetadataJitter = false
	cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
	cfg.Master.ShuffleAlignShot = false
	cfg.Master.AvoidBadFrames = false
	cfg.Overlay.TemplateFusion.Enabled = false
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENGINE_CENTER_MEDIA_HELPER", "1")
	return cfg, &ffmpeg.Runner{FFmpeg: self, FFprobe: self}, dir
}

func TestCenterTimbreMissingModelsStopsBeforeLegacySidecar(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		cfg := sourceTestConfig()
		cfg.Dedup.AudioTimbre = configfixture.FullCoreProfile().Dedup.AudioTimbre
		cfg.Dedup.AudioTimbre.Enabled = true
		cfg.Dedup.AudioTimbre.StemSeparation.Enabled = !conversion
		cfg.Dedup.AudioTimbre.VoiceConversion.Enabled = conversion
		ops := newFakeSourceOps()
		_, stage, err := prepareSourceVersion(context.Background(), cfg, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw.mp4"}, SourceOptions{RequireCenterModels: true}, ops.sourceVersionOperations, make(chan Event, 128))
		if err == nil || stage != SourceStagePrepare || !strings.Contains(err.Error(), "models") {
			t.Fatalf("stage=%s err=%v", stage, err)
		}
		if len(ops.validates) != 0 || len(ops.probeCalls) != 0 {
			t.Fatal("failed center model gate reached master validation")
		}
	}
}

type centerTimbreSpy struct {
	calls int
}

func (s *centerTimbreSpy) Separate(context.Context, string, string, string) (string, error) {
	s.calls++
	return "", errors.New("unexpected separate")
}

func (s *centerTimbreSpy) Convert(context.Context, string, string, string) error {
	s.calls++
	return errors.New("unexpected convert")
}

func TestCenterTimbreCancellationStopsBeforeModelCalls(t *testing.T) {
	cfg := sourceTestConfig()
	cfg.Dedup.AudioTimbre = configfixture.FullCoreProfile().Dedup.AudioTimbre
	cfg.Dedup.AudioTimbre.Enabled = true
	cfg.Dedup.AudioTimbre.StemSeparation.Enabled = true
	models := &centerTimbreSpy{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ops := newFakeSourceOps()
	_, stage, err := prepareSourceVersion(ctx, cfg, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw.mp4"}, SourceOptions{RequireCenterModels: true, TimbreModels: models}, ops.sourceVersionOperations, make(chan Event, 128))
	if !errors.Is(err, context.Canceled) || stage != SourceStagePrepare || models.calls != 0 || len(ops.validates) != 0 || len(ops.probeCalls) != 0 {
		t.Fatalf("stage=%s err=%v calls=%d", stage, err, models.calls)
	}
}

func TestCenterTimbreDisabledNeedsNoModelBinding(t *testing.T) {
	cfg := sourceTestConfig()
	ops := newFakeSourceOps()
	ops.probeDur["raw.mp4"] = 60
	prepared, stage, err := prepareSourceVersion(context.Background(), cfg, nil, t.TempDir(), SourceVersion{Seq: 1, Path: "raw.mp4"}, SourceOptions{RequireCenterModels: true}, ops.sourceVersionOperations, make(chan Event, 128))
	if err != nil || stage != "" || prepared.source.Path != "raw.mp4" {
		t.Fatalf("stage=%s err=%v prepared=%+v", stage, err, prepared.source)
	}
}

type ordinaryFailModels struct {
	err   error
	calls int
}

func (m *ordinaryFailModels) Separate(context.Context, string, string, string) (string, error) {
	m.calls++
	return "", m.err
}

func (m *ordinaryFailModels) Convert(context.Context, string, string, string) error {
	m.calls++
	return m.err
}

// 母带级音色与版本级同受中心约束:开发版默认开音色,未绑定模型必须在母带校验前中止。
func TestOrdinaryCenterMissingModels(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		cfg, r, dir := ordinaryCenterFixture(t)
		cfg.Dedup.AudioTimbre.Enabled = true
		cfg.Dedup.AudioTimbre.StemSeparation.Enabled = !conversion
		cfg.Dedup.AudioTimbre.VoiceConversion.Enabled = conversion
		events := make(chan Event, 256)
		err := RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{})
		if err == nil || !strings.Contains(err.Error(), "models") {
			t.Fatalf("conversion=%v err=%v", conversion, err)
		}
		for _, ev := range drain(events) {
			if ev.Type == EvAllDone || ev.Type == EvStage && ev.Msg == "母带校验" {
				t.Fatalf("strict failure advanced: %+v", ev)
			}
		}
	}
}

// 中心模型失败即中止:不回落、不清音色开关、母带字节不变。
func TestOrdinaryCenterModelErrorNeverFallsBack(t *testing.T) {
	for _, fallback := range []string{"original", "dsp"} {
		cfg, r, dir := ordinaryCenterFixture(t)
		cfg.Dedup.AudioTimbre.Enabled = true
		cfg.Dedup.AudioTimbre.StemSeparation.Enabled = true
		cfg.Dedup.AudioTimbre.Fallback = fallback
		master, err := os.ReadFile(cfg.MasterFile)
		if err != nil {
			t.Fatal(err)
		}
		boom := errors.New("center separation failed")
		models := &ordinaryFailModels{err: boom}
		events := make(chan Event, 256)
		err = RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{TimbreModels: models})
		if !errors.Is(err, boom) || models.calls != 1 || !cfg.Dedup.AudioTimbre.Enabled {
			t.Fatalf("err=%v calls=%d enabled=%v", err, models.calls, cfg.Dedup.AudioTimbre.Enabled)
		}
		after, rerr := os.ReadFile(cfg.MasterFile)
		if rerr != nil || string(after) != string(master) {
			t.Fatalf("master bytes changed: %v", rerr)
		}
		for _, ev := range drain(events) {
			if ev.Type == EvAllDone || ev.Type == EvStage && ev.Msg == "母带校验" || strings.Contains(ev.Msg, "回落") {
				t.Fatalf("model error fell back: %+v", ev)
			}
		}
	}
}

type ordinaryOKModels struct {
	separate, convert int
}

func (m *ordinaryOKModels) Separate(_ context.Context, _, vocals, bgm string) (string, error) {
	m.separate++
	for _, p := range []string{vocals, bgm} {
		if err := os.WriteFile(p, []byte("fake media"), 0600); err != nil {
			return "", err
		}
	}
	return "cpu", nil
}

func (m *ordinaryOKModels) Convert(_ context.Context, _, _, out string) error {
	m.convert++
	return os.WriteFile(out, []byte("fake media"), 0600)
}

// 母带级音色确实消费中心模型:分离与转换各调用一次,产物落在 timbre 工作目录,
// 且原母带字节不被改写(替换只发生在返回路径上)。
func TestOrdinaryCenterMasterConsumesModels(t *testing.T) {
	cfg, r, dir := ordinaryCenterFixture(t)
	cfg.Dedup.AudioTimbre.Enabled = true
	cfg.Dedup.AudioTimbre.StemSeparation.Enabled = true
	cfg.Dedup.AudioTimbre.VoiceConversion.Enabled = true
	cfg.Dedup.AudioTimbre.VoiceConversion.VoiceLibraryDir = ordinaryVoiceLib(t)
	cfg.Dedup.AudioTimbre.VoiceConversion.VoicePick = "fixed"
	cfg.Dedup.AudioTimbre.VoiceConversion.FixedVoice = "va"
	cfg.VersionsPerProcess = 1
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
	cfg.OutDir = filepath.Join(dir, "output")
	master, err := os.ReadFile(cfg.MasterFile)
	if err != nil {
		t.Fatal(err)
	}
	st, err := dedup.OpenStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDone(1); err != nil {
		t.Fatal(err)
	}
	models := &ordinaryOKModels{}
	events := make(chan Event, 512)
	if err := RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{TimbreModels: models}); err != nil {
		t.Fatalf("center timbre run failed: %v", err)
	}
	if models.separate != 1 || models.convert != 1 {
		t.Fatalf("master-level timbre bypassed center models: %+v", models)
	}
	if _, err := os.Stat(filepath.Join(dir, "timbre", "master_timbre.mp4")); err != nil {
		t.Fatalf("center timbre master missing: %v", err)
	}
	after, rerr := os.ReadFile(cfg.MasterFile)
	if rerr != nil || string(after) != string(master) {
		t.Fatalf("original master bytes changed: %v", rerr)
	}
	done, fellBack := 0, false
	for _, ev := range drain(events) {
		if ev.Type == EvAllDone {
			done++
		}
		fellBack = fellBack || strings.Contains(ev.Msg, "回落")
	}
	if done != 1 || fellBack {
		t.Fatalf("done=%d fallback=%v", done, fellBack)
	}
}

func ordinaryVoiceLib(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{"voices":[{"id":"va","file":"a.wav"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.wav"), []byte("RIFF"), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}
