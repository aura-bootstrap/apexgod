package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// Only child processes with this private flag act as media commands.
func init() {
	if os.Getenv("ENGINE_CENTER_MEDIA_HELPER") != "1" {
		return
	}
	args := strings.Join(os.Args[1:], " ")
	if !strings.Contains(args, "-show_entries") {
		if path := os.Getenv("ENGINE_CENTER_BLOCK_MARK"); path != "" {
			if err := os.MkdirAll(path, 0755); err != nil {
				os.Exit(3)
			}
		}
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
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.MasterFile = filepath.Join(dir, "master.mp4")
	if err := os.WriteFile(cfg.MasterFile, []byte("fake media"), 0600); err != nil {
		t.Fatal(err)
	}
	// 假媒体助手只写十来个字节，最小文件体积门槛会把它判成失败版本；
	// 断点簿记与本轮完成语义和体积策略无关，按其余 e2e 夹具的既有做法关掉门槛。
	cfg.Spec.OutputSpec.MinimumFileSizeMB = 0
	// 容器元数据伪装要解析真实 MP4 box，假产物不是容器，改标签必然失败。
	cfg.Dedup.ContainerMetadata.MetadataJitter = false
	cfg.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
	cfg.Master.ShuffleAlignShot = false
	cfg.Master.AvoidBadFrames = false
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENGINE_CENTER_MEDIA_HELPER", "1")
	return cfg, &ffmpeg.Runner{FFmpeg: self, FFprobe: self}, dir
}

func TestOrdinaryCenterMissingModels(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		cfg, r, dir := ordinaryCenterFixture(t)
		cfg.Dedup.AudioTimbre.Enabled = true
		cfg.Dedup.AudioTimbre.StemSeparation.Enabled = !conversion
		cfg.Dedup.AudioTimbre.VoiceConversion.Enabled = conversion
		events := make(chan Event, 128)
		err := RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{RequireCenterModels: true})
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

func TestOrdinaryCenterModelErrorNeverFallsBack(t *testing.T) {
	for _, fallback := range []string{"original", "dsp"} {
		cfg, r, dir := ordinaryCenterFixture(t)
		cfg.Dedup.AudioTimbre.Enabled = true
		cfg.Dedup.AudioTimbre.StemSeparation.Enabled = true
		cfg.Dedup.AudioTimbre.Fallback = fallback
		boom := errors.New("center separation failed")
		models := &ordinaryFailModels{err: boom}
		events := make(chan Event, 128)
		err := RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{RequireCenterModels: true, TimbreModels: models})
		if !errors.Is(err, boom) || models.calls != 1 || !cfg.Dedup.AudioTimbre.Enabled {
			t.Fatalf("err=%v calls=%d enabled=%v", err, models.calls, cfg.Dedup.AudioTimbre.Enabled)
		}
		for _, ev := range drain(events) {
			if ev.Type == EvAllDone || ev.Type == EvStage && ev.Msg == "母带校验" || strings.Contains(ev.Msg, "回落") {
				t.Fatalf("model error fell back: %+v", ev)
			}
		}
	}
}

func TestOrdinaryCenterCancellation(t *testing.T) {
	cfg, r, dir := ordinaryCenterFixture(t)
	cfg.Dedup.AudioTimbre.Enabled = true
	cfg.Dedup.AudioTimbre.StemSeparation.Enabled = true
	models := &ordinaryFailModels{err: errors.New("must not call")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	barrierCalls := 0
	events := make(chan Event, 128)
	err := RunWithOptions(ctx, cfg, r, dir, "1", nil, nil, events, RunOptions{
		RequireCenterModels: true, TimbreModels: models,
		BeforeCleanup: func() error { barrierCalls++; return nil },
	})
	if !errors.Is(err, context.Canceled) || models.calls != 0 || barrierCalls != 0 {
		t.Fatalf("err=%v model calls=%d barrier calls=%d", err, models.calls, barrierCalls)
	}
	for _, ev := range drain(events) {
		if ev.Type == EvAllDone {
			t.Fatal("canceled timbre completed")
		}
	}
}

func TestOrdinaryCenterCompletionBarrier(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		for _, rejected := range []bool{false, true} {
			cfg, r, dir := ordinaryCenterFixture(t)
			cfg.Dedup.AudioTimbre.Enabled = false
			cfg.VersionsPerProcess = 1
			cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
			st, err := dedup.OpenStore(filepath.Join(dir, "store"))
			if err != nil {
				t.Fatal(err)
			}
			if resumed {
				if err := st.MarkDone(1); err != nil {
					t.Fatal(err)
				}
			}
			events := make(chan Event, 256)
			boom := errors.New("journal persistence failed")
			calls := 0
			err = RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{BeforeCleanup: func() error {
				calls++
				persisted, openErr := dedup.OpenStore(filepath.Join(dir, "store"))
				if openErr != nil {
					t.Fatal(openErr)
				}
				if pending := persisted.Pending(1); len(pending) != 0 {
					t.Errorf("journal barrier preceded version checkpoint: %v", pending)
				}
				for len(events) > 0 {
					ev := <-events
					if ev.Type == EvAllDone {
						t.Error("completion preceded journal")
					}
					if len(events) == 0 {
						break
					}
				}
				if rejected {
					return boom
				}
				return nil
			}})
			if calls != 1 || rejected && !errors.Is(err, boom) || !rejected && err != nil {
				t.Fatalf("resumed=%v rejected=%v calls=%d err=%v", resumed, rejected, calls, err)
			}
			done := 0
			for _, ev := range drain(events) {
				if ev.Type == EvAllDone {
					done++
				}
			}
			if rejected && done != 0 || !rejected && done != 1 {
				t.Fatalf("completion count=%d rejected=%v", done, rejected)
			}
		}
	}
}

// 中心唯一语义下普通 Run 不再回落:需要模型却没绑定时 fail-closed,母带字节不变。
func TestOrdinaryLegacyRunFailsClosedWithoutCenterModels(t *testing.T) {
	cfg, r, dir := ordinaryCenterFixture(t)
	cfg.Dedup.AudioTimbre.Enabled = true
	cfg.Dedup.AudioTimbre.StemSeparation.Enabled = true
	cfg.Dedup.AudioTimbre.Fallback = "original"
	master, err := os.ReadFile(cfg.MasterFile)
	if err != nil {
		t.Fatal(err)
	}
	st, err := dedup.OpenStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	for v := 1; v <= cfg.VersionsPerProcess; v++ {
		if err := st.MarkDone(v); err != nil {
			t.Fatal(err)
		}
	}
	events := make(chan Event, 256)
	if err := Run(context.Background(), cfg, r, dir, "1", nil, nil, events); err == nil || !strings.Contains(err.Error(), "models") {
		t.Fatalf("legacy run must fail closed: %v", err)
	}
	if !cfg.Dedup.AudioTimbre.Enabled {
		t.Fatal("failure must not silently clear audio timbre")
	}
	after, rerr := os.ReadFile(cfg.MasterFile)
	if rerr != nil || string(after) != string(master) {
		t.Fatalf("master bytes changed: %v", rerr)
	}
	for _, ev := range drain(events) {
		if ev.Type == EvAllDone || strings.Contains(ev.Msg, "回落") {
			t.Fatalf("legacy run fell back: %+v", ev)
		}
	}
}

func TestOrdinaryCenterPersistedCompletion(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		done, skipped        []int
		fail, legacy, wantOK bool
	}{
		{name: "partial success", done: []int{1}, fail: true},
		{name: "all failed", fail: true},
		{name: "skipped resume", done: []int{1}, skipped: []int{2}},
		{name: "all skipped resume", skipped: []int{1, 2}},
		{name: "all success", wantOK: true},
		{name: "done resume", done: []int{1, 2}, wantOK: true},
		{name: "legacy failed", fail: true, legacy: true, wantOK: true},
		{name: "legacy skipped", skipped: []int{1, 2}, legacy: true, wantOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, r, dir := ordinaryCenterFixture(t)
			cfg.Dedup.AudioTimbre.Enabled = false
			cfg.VersionsPerProcess = 2
			cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
			cfg.OutDir = filepath.Join(dir, "output")
			st, err := dedup.OpenStore(filepath.Join(dir, "store"))
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range tc.done {
				if err := st.MarkDone(v); err != nil {
					t.Fatal(err)
				}
			}
			for _, v := range tc.skipped {
				if err := st.MarkSkipped(v); err != nil {
					t.Fatal(err)
				}
			}
			if tc.fail {
				t.Setenv("ENGINE_CENTER_ENCODE_FAIL", "1")
			}
			barriers := 0
			events := make(chan Event, 1024)
			err = RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{
				RequireCenterModels: !tc.legacy,
				BeforeCleanup:       func() error { barriers++; return nil },
			})
			if (err == nil) != tc.wantOK {
				t.Fatalf("err=%v wantOK=%v", err, tc.wantOK)
			}
			allDone, fatal := 0, 0
			for _, ev := range drain(events) {
				if ev.Type == EvAllDone {
					allDone++
				}
				if ev.Type == EvError {
					fatal++
				}
			}
			if tc.wantOK {
				if allDone != 1 || fatal != 0 || barriers != 1 {
					t.Fatalf("done=%d fatal=%d barriers=%d", allDone, fatal, barriers)
				}
			} else if allDone != 0 || fatal != 1 || barriers != 0 {
				t.Fatalf("done=%d fatal=%d barriers=%d", allDone, fatal, barriers)
			}
			if tc.name == "all success" {
				persisted, err := dedup.OpenStore(filepath.Join(dir, "store"))
				if err != nil {
					t.Fatal(err)
				}
				if !persisted.IsDone(1) || !persisted.IsDone(2) {
					t.Fatal("success not persisted")
				}
			}
		})
	}
}

func TestOrdinaryCenterMarkPersistenceFailure(t *testing.T) {
	for _, name := range []string{"done.txt", "skipped.txt"} {
		for _, legacy := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/legacy=%v", name, legacy), func(t *testing.T) {
				cfg, r, dir := ordinaryCenterFixture(t)
				cfg.Dedup.AudioTimbre.Enabled = false
				cfg.VersionsPerProcess = 1
				cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
				cfg.OutDir = filepath.Join(dir, "output")
				t.Setenv("ENGINE_CENTER_BLOCK_MARK", filepath.Join(dir, "store", name))
				if name == "skipped.txt" {
					t.Setenv("ENGINE_CENTER_ENCODE_FAIL", "1")
				}
				events := make(chan Event, 1024)
				barriers := 0
				err := RunWithOptions(context.Background(), cfg, r, dir, "1", nil, nil, events, RunOptions{RequireCenterModels: !legacy, BeforeCleanup: func() error { barriers++; return nil }})
				if legacy && err != nil || !legacy && (err == nil || !strings.Contains(err.Error(), "Mark")) {
					t.Fatalf("err=%v", err)
				}
				allDone, fatal, success := 0, 0, 0
				for _, ev := range drain(events) {
					if ev.Type == EvAllDone {
						allDone++
					}
					if ev.Type == EvError {
						fatal++
					}
					if ev.Type == EvTaskDone && (ev.Pct == 1 || ev.Stat != nil && ev.Stat.OK) {
						success++
					}
				}
				if !legacy && (allDone != 0 || fatal != 1 || success != 0 || barriers != 0) {
					t.Fatalf("done=%d fatal=%d success=%d barriers=%d", allDone, fatal, success, barriers)
				}
				if legacy && (allDone != 1 || fatal != 0 || barriers != 1) {
					t.Fatalf("legacy done=%d fatal=%d barriers=%d", allDone, fatal, barriers)
				}
			})
		}
	}
}

func TestCenterTimbreMissingModelsStopsBeforeLegacySidecar(t *testing.T) {
	for _, conversion := range []bool{false, true} {
		cfg := sourceTestConfig()
		cfg.Dedup.AudioTimbre = config.DefaultCoreProfile().Dedup.AudioTimbre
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
	cfg.Dedup.AudioTimbre = config.DefaultCoreProfile().Dedup.AudioTimbre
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
