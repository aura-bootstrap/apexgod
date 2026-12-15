package subtitleacceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitlefont"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/shared/subtitlerender"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/modelclient"
)

type realSidecar struct {
	path  string
	calls atomic.Int32
}

func (s *realSidecar) SidecarCues(ctx context.Context) ([]modelclient.SubtitleCue, bool, error) {
	return s.SidecarCuesForPath(ctx, "")
}

func (s *realSidecar) SidecarCuesForPath(_ context.Context, sourcePath string) ([]modelclient.SubtitleCue, bool, error) {
	s.calls.Add(1)
	cues, err := subtitlecue.ParseSRT(s.path)
	if err != nil {
		return nil, true, err
	}
	result := make([]modelclient.SubtitleCue, len(cues))
	for i, cue := range cues {
		if sourcePath != "" && cue.SourcePath != "" && filepath.Clean(sourcePath) != filepath.Clean(cue.SourcePath) {
			return nil, true, fmt.Errorf("sidecar source mismatch")
		}
		result[i] = modelclient.SubtitleCue{ID: cue.ID, StartSec: cue.SourceStart, EndSec: cue.SourceEnd, SourceText: cue.SourceText, Text: cue.FinalText}
	}
	return result, true, nil
}

type unexpectedTranscription struct{ calls atomic.Int32 }

func (t *unexpectedTranscription) TranscribeSegment(context.Context, subtitlecue.SourceSegment) ([]modelclient.RuntimeTranscriptItem, error) {
	t.calls.Add(1)
	return nil, fmt.Errorf("sidecar exists; ASR must not run")
}

type realRemasterFixture struct {
	runner   *ffmpeg.Runner
	source   string
	cache    *subtitleproc.Cache
	ffmpeg   string
	ffprobe  string
	fonts    string
	manifest string
}

func newRealRemasterFixture(t *testing.T) *realRemasterFixture {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate acceptance test")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", ".."))
	binDir := filepath.Join(root, "assets", "runtime_bins", "ffmpeg")
	runner := ffmpeg.NewRunner(binDir)
	for _, path := range []string{runner.FFmpeg, runner.FFprobe} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Fatalf("real media binary unavailable %s: %v", path, err)
		}
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := runner.Run(ctx, []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=c=0x202020:size=320x180:rate=25:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", source,
	}, filepath.Join(dir, "create-source.log")); err != nil {
		t.Fatal(err)
	}
	cache, err := subtitleproc.NewCache(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	return &realRemasterFixture{
		runner: runner, source: source, cache: cache, ffmpeg: runner.FFmpeg, ffprobe: runner.FFprobe,
		fonts: filepath.Join(root, "assets", "fonts"), manifest: filepath.Join(root, "assets", "fonts", "manifest.json"),
	}
}

func (f *realRemasterFixture) request(workDir, version string, sidecar *realSidecar, conversion, font string) subtitleproc.Request {
	return subtitleproc.Request{
		VersionID: version, Width: 320, Height: 180, WorkDir: workDir,
		Plan: subtitlecue.CompositionPlan{VersionID: version, Duration: 2, Segments: []subtitlecue.SourceSegment{{
			SourcePath: f.source, SourceStart: 0, SourceEnd: 2, OutputStart: 0, OutputEnd: 2, Speed: 1, FPS: 25,
		}}},
		Config: subtitleproc.Config{
			Mode:      subtitleproc.ModeRemaster,
			Detection: subtitleproc.DetectionConfig{BandStart: .58, SceneThreshold: .35, CloseGap: 24, EdgePad: 2, Motion: true, Alpha: true, Grain: true},
			Text:      subtitleproc.TextConfig{Conversion: conversion},
			Style:     subtitleproc.StyleConfig{OverrideFont: true, FontFile: font, FontSize: 26, MaxLines: 2, BottomMargin: 12, Outline: 2, Shadow: 1},
			Output:    subtitleproc.OutputConfig{WriteSRT: true, WriteASS: true, BurnIn: true, Verify: true, CRF: 23},
		},
	}
}

func (f *realRemasterFixture) processor(sidecar *realSidecar, transcription *unexpectedTranscription) *subtitleproc.Processor {
	return &subtitleproc.Processor{
		Cache: f.cache, Cleaner: subtitleproc.CoreCleaner{FFmpeg: f.ffmpeg, FFprobe: f.ffprobe},
		Cues:               &subtitleproc.CenterCues{Sidecar: sidecar, Transcriber: transcription},
		FontSourceManifest: f.manifest, FontsDir: f.fonts, ResourceRevision: "real-acceptance-fonts", BurnRunner: f.runner,
	}
}

func writeRealSidecar(t *testing.T, dir, name, text string) *realSidecar {
	t.Helper()
	path := filepath.Join(dir, name)
	content := "1\n00:00:00,200 --> 00:00:01,800\n" + text + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return &realSidecar{path: path}
}

func TestRealRemasterSidecarConversionFontAndArtifacts(t *testing.T) {
	fixture := newRealRemasterFixture(t)
	root := t.TempDir()
	simplified := writeRealSidecar(t, root, "simplified.srt", "简化汉字台词")
	traditional := writeRealSidecar(t, root, "traditional.srt", "繁體漢字臺詞")
	long := writeRealSidecar(t, root, "long.srt", "这是验证字幕自动换行与繁体转换的长台词")
	tests := []struct {
		name       string
		sidecar    *realSidecar
		conversion string
		font       string
		contains   []string
		forbidden  string
	}{
		{name: "unchanged-regular", sidecar: simplified, conversion: "none", font: "SourceHanSansCN-Regular.otf", contains: []string{"简化汉字台词"}},
		{name: "s2t", sidecar: simplified, conversion: "s2t", font: "SourceHanSansCN-Regular.otf", contains: []string{"簡化漢字", "詞"}, forbidden: "简化"},
		{name: "t2s-bold", sidecar: traditional, conversion: "t2s", font: "SourceHanSansCN-Bold.otf", contains: []string{"体汉字台词"}, forbidden: "臺"},
		{name: "unchanged-bold", sidecar: simplified, conversion: "none", font: "SourceHanSansCN-Bold.otf", contains: []string{"简化汉字台词"}},
		{name: "long-two-lines", sidecar: long, conversion: "s2t", font: "SourceHanSansCN-Bold.otf", contains: []string{"這是", "詞"}},
	}
	type evidence struct {
		result subtitleproc.Result
		frame  []byte
	}
	results := make(map[string]evidence, len(tests))
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			transcription := &unexpectedTranscription{}
			processor := fixture.processor(test.sidecar, transcription)
			workDir := filepath.Join(root, test.name+"-work")
			if err := os.MkdirAll(workDir, 0o700); err != nil {
				t.Fatal(err)
			}
			req := fixture.request(workDir, test.name, test.sidecar, test.conversion, test.font)
			prepared, err := processor.Prepare(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if len(prepared.Sources) != 1 || prepared.Sources[0].Path == "" || len(prepared.Reports) != 1 || prepared.Reports[0].Frames == 0 {
				t.Fatalf("real cleaning evidence missing: %+v %+v", prepared.Sources, prepared.Reports)
			}
			output := filepath.Join(root, test.name, "final.mp4")
			result, err := processor.Finish(ctx, prepared, prepared.Sources[0].Path, output)
			if err != nil {
				t.Fatal(err)
			}
			if transcription.calls.Load() != 0 || test.sidecar.calls.Load() == 0 {
				t.Fatalf("source priority violated: sidecar=%d ASR=%d", test.sidecar.calls.Load(), transcription.calls.Load())
			}
			assertRealRemasterArtifacts(t, ctx, fixture, result, test.contains, test.forbidden)
			if test.name == "long-two-lines" && strings.Count(result.Report.Cues[0].FinalText, "\n") != 1 {
				t.Fatalf("final layout was not written back as two shared SRT/ASS lines: %q", result.Report.Cues[0].FinalText)
			}
			frame := decodeRealGrayFrame(t, ctx, fixture.ffmpeg, result.VideoPath, .8, 320, 180)
			bright := 0
			for _, value := range frame {
				if value > 180 {
					bright++
				}
			}
			t.Logf("font=%s family=%s sha=%s bright=%d", result.Report.FontID, result.Report.FontFamily, result.Report.FontSHA256[:12], bright)
			results[test.name] = evidence{result: result, frame: frame}
		})
	}
	regular, regularOK := results["unchanged-regular"]
	bold, boldOK := results["unchanged-bold"]
	if !regularOK || !boldOK {
		t.Fatal("font comparison requires both successful real burns")
	}
	if regular.result.Report.FontSHA256 == bold.result.Report.FontSHA256 || regular.result.Report.FontID == bold.result.Report.FontID {
		t.Fatalf("font override did not select a different asset: %+v %+v", regular.result.Report, bold.result.Report)
	}
	if bytes.Equal(regular.frame, bold.frame) {
		t.Fatal("Regular and Bold burns produced identical pixels")
	}
	if regular.result.Report.Cues[0].FinalText != bold.result.Report.Cues[0].FinalText {
		t.Fatal("font comparison changed subtitle text")
	}
}

func TestRealBurnSelectedFontWeight(t *testing.T) {
	fixture := newRealRemasterFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cues := []subtitlecue.Cue{{ID: "1", SourceStart: .2, SourceEnd: 1.8, Start: .2, End: 1.8, SourceText: "简化汉字台词", FinalText: "简化汉字台词", Origin: subtitlecue.OriginSidecar}}
	frames := make(map[string][]byte)
	families := make(map[string]string)
	for _, id := range []string{"SourceHanSansCN-Regular.otf", "SourceHanSansCN-Bold.otf"} {
		asset, err := subtitlefont.Resolve(fixture.manifest, fixture.fonts, id)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(asset.Family, "思源") || asset.Family == "" {
			t.Fatalf("ASS received a display label instead of an internal family: %+v", asset)
		}
		families[id] = asset.Family
		if asset.Bold != strings.Contains(id, "Bold") {
			t.Fatalf("wrong OpenType weight for %s: %+v", id, asset)
		}
		resolved, err := subtitlefont.ResolveFaceFile(fixture.fonts, asset.Family, asset.Bold)
		if err != nil || filepath.Base(resolved) != id {
			t.Fatalf("face resolution for %s = %q, %v", id, resolved, err)
		}
		dir := t.TempDir()
		ass := filepath.Join(dir, "selected.ass")
		if err := subtitlecue.WriteASS(ass, cues, subtitlecue.Style{FontFile: asset.Family, Bold: asset.Bold, FontSize: 26, MaxLines: 2, BottomMargin: 12, Outline: 2, Shadow: 1, PlayResX: 320, PlayResY: 180}); err != nil {
			t.Fatal(err)
		}
		output := filepath.Join(dir, "selected.mp4")
		if err := subtitlerender.BurnSelected(ctx, fixture.runner, fixture.source, ass, output, asset.Path, 23, 2, dir); err != nil {
			t.Fatal(err)
		}
		frames[id] = decodeRealGrayFrame(t, ctx, fixture.ffmpeg, output, .8, 320, 180)
	}
	if families["SourceHanSansCN-Regular.otf"] != families["SourceHanSansCN-Bold.otf"] {
		t.Fatalf("expected two weights of one family: %+v", families)
	}
	if bytes.Equal(frames["SourceHanSansCN-Regular.otf"], frames["SourceHanSansCN-Bold.otf"]) {
		t.Fatal("selected Bold font still produced Regular pixels")
	}
}

func assertRealRemasterArtifacts(t *testing.T, ctx context.Context, fixture *realRemasterFixture, result subtitleproc.Result, contains []string, forbidden string) {
	t.Helper()
	for _, path := range []string{result.VideoPath, result.SRTPath, result.ASSPath, result.ReportPath} {
		if info, err := os.Stat(path); err != nil || info.Size() == 0 {
			t.Fatalf("published artifact missing %s: %v", path, err)
		}
	}
	if result.Report.CueCount != 1 || len(result.Report.Cues) != 1 || result.Report.Cues[0].Origin != subtitlecue.OriginSidecar {
		t.Fatalf("unexpected cue evidence: %+v", result.Report)
	}
	finalText := result.Report.Cues[0].FinalText
	for _, value := range contains {
		if !strings.Contains(finalText, value) {
			t.Fatalf("final text %q does not contain %q", finalText, value)
		}
	}
	if forbidden != "" && strings.Contains(finalText, forbidden) {
		t.Fatalf("final text %q still contains %q", finalText, forbidden)
	}
	parsed, err := subtitlecue.ParseSRT(result.SRTPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0].FinalText != finalText || parsed[0].Start != .2 || parsed[0].End != 1.8 {
		t.Fatalf("SRT does not round-trip final cues: %+v", parsed)
	}
	assData, err := os.ReadFile(result.ASSPath)
	if err != nil {
		t.Fatal(err)
	}
	ass := string(assData)
	if !strings.Contains(ass, "Dialogue: 0,0:00:00.20,0:00:01.80") || !strings.Contains(ass, strings.ReplaceAll(finalText, "\n", `\N`)) {
		t.Fatalf("ASS text/timeline differs from SRT: %s", ass)
	}
	if !strings.Contains(ass, "Style: Subtitle,"+result.Report.FontFamily+",") {
		t.Fatalf("ASS does not use resolved font family %q: %s", result.Report.FontFamily, ass)
	}
	var persisted subtitleproc.Report
	reportData, err := os.ReadFile(result.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(reportData, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Digest() != result.Report.Digest() || !persisted.Output.DurationVerified || persisted.Output.ExpectedDuration != 2 || !persisted.Output.BurnIn {
		t.Fatalf("persisted report differs or output was not verified: %+v", persisted)
	}
	probe := exec.CommandContext(ctx, fixture.ffprobe, "-v", "error", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", result.VideoPath)
	probeOutput, err := probe.CombinedOutput()
	if err != nil || strings.TrimSpace(string(probeOutput)) == "" {
		t.Fatalf("burned output lost audio: %v %s", err, probeOutput)
	}
}

func decodeRealGrayFrame(t *testing.T, ctx context.Context, binary, path string, at float64, width, height int) []byte {
	t.Helper()
	cmd := exec.CommandContext(ctx, binary, "-v", "error", "-ss", strconv.FormatFloat(at, 'f', 3, 64), "-i", path, "-frames:v", "1", "-f", "rawvideo", "-pix_fmt", "gray", "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("decode real burned frame: %v: %s", err, stderr.Bytes())
	}
	if len(output) != width*height {
		t.Fatalf("decoded %d bytes, want %d", len(output), width*height)
	}
	return output
}
