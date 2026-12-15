package subtitlerender

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitlefont"
)

const realInstalledAssets = `C:\Users\User\AppData\Local\Programs\FengShenSlicerDev\assets`

type realBurnRunner struct {
	ffmpeg  string
	ffprobe string
}

func (r realBurnRunner) Run(ctx context.Context, args []string, logPath string) error {
	log, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.CommandContext(ctx, r.ffmpeg, args...)
	cmd.Dir = filepath.Dir(logPath)
	cmd.Stdout = io.Discard
	cmd.Stderr = log
	if err := cmd.Run(); err != nil {
		_, _ = log.Seek(0, io.SeekStart)
		detail, _ := io.ReadAll(log)
		return fmt.Errorf("ffmpeg: %w: %s", err, detail)
	}
	return nil
}

func (r realBurnRunner) Output(ctx context.Context, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, r.ffmpeg, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, output)
	}
	return output, nil
}

func (r realBurnRunner) ProbeDuration(ctx context.Context, path string) (float64, error) {
	return r.probeDuration(ctx, path, "format")
}

func (r realBurnRunner) probeDuration(ctx context.Context, path, selector string) (float64, error) {
	args := []string{"-v", "error"}
	entries := selector + "=duration"
	if strings.HasPrefix(selector, "stream:") {
		args = append(args, "-select_streams", strings.TrimPrefix(selector, "stream:"))
		entries = "stream=duration"
	}
	args = append(args, "-show_entries", entries, "-of", "default=noprint_wrappers=1:nokey=1", path)
	cmd := exec.CommandContext(ctx, r.ffprobe, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("ffprobe: %w: %s", err, output)
	}
	return strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
}

func realBurnBinaries(t *testing.T) realBurnRunner {
	t.Helper()
	if runtime.GOOS != "windows" {
		t.Fatalf("real libass test requires Windows, got %s", runtime.GOOS)
	}
	runner := realBurnRunner{
		ffmpeg:  filepath.Join(realInstalledAssets, "runtime_bins", "ffmpeg", "ffmpeg.exe"),
		ffprobe: filepath.Join(realInstalledAssets, "runtime_bins", "ffmpeg", "ffprobe.exe"),
	}
	for _, path := range []string{runner.ffmpeg, runner.ffprobe} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("required bundled binary %s: %v", path, err)
		}
	}
	return runner
}

func realSelectedFont(t *testing.T) subtitlefont.Asset {
	t.Helper()
	fontsDir := filepath.Join(realInstalledAssets, "fonts")
	asset, err := subtitlefont.Resolve(filepath.Join(fontsDir, "manifest.json"), fontsDir, "SourceHanSansCN-Regular.otf")
	if err != nil {
		t.Fatalf("resolve bundled font: %v", err)
	}
	return asset
}

func runRealBurnFFmpeg(ctx context.Context, runner realBurnRunner, args ...string) error {
	cmd := exec.CommandContext(ctx, runner.ffmpeg, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, output)
	}
	return nil
}

func decodeRealFrame(ctx context.Context, runner realBurnRunner, path string, at float64, width, height int, pixelFormat string) ([]byte, error) {
	bytesPerPixel := 1
	if pixelFormat == "rgb24" {
		bytesPerPixel = 3
	}
	cmd := exec.CommandContext(ctx, runner.ffmpeg, "-v", "error", "-ss", strconv.FormatFloat(at, 'f', 3, 64), "-i", path,
		"-frames:v", "1", "-f", "rawvideo", "-pix_fmt", pixelFormat, "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("decode frame: %w: %s", err, stderr.Bytes())
	}
	expected := width * height * bytesPerPixel
	if len(output) != expected {
		return nil, fmt.Errorf("decoded %d bytes, want %d", len(output), expected)
	}
	return output, nil
}

type brightBounds struct {
	count             int
	minX, minY        int
	maxX, maxY        int
	activeLineWindows int
}

func measureBrightPixels(frame []byte, width, height int) brightBounds {
	result := brightBounds{minX: width, minY: height, maxX: -1, maxY: -1}
	rowCounts := make([]int, height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if frame[y*width+x] <= 100 {
				continue
			}
			result.count++
			rowCounts[y]++
			if x < result.minX {
				result.minX = x
			}
			if x > result.maxX {
				result.maxX = x
			}
			if y < result.minY {
				result.minY = y
			}
			if y > result.maxY {
				result.maxY = y
			}
		}
	}
	inLine := false
	lineRows := 0
	for _, count := range append(rowCounts, 0) {
		if count > 2 {
			inLine = true
			lineRows++
			continue
		}
		if inLine && lineRows >= 4 {
			result.activeLineWindows++
		}
		inLine = false
		lineRows = 0
	}
	return result
}

type realStream struct {
	CodecType string `json:"codec_type"`
	CodecName string `json:"codec_name"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	SAR       string `json:"sample_aspect_ratio"`
}

func probeRealStreams(ctx context.Context, runner realBurnRunner, path string) []realStream {
	var document struct {
		Streams []realStream `json:"streams"`
	}
	probeRealJSON(ctx, runner, &document, "-show_entries", "stream=codec_type,codec_name,width,height,sample_aspect_ratio", path)
	return document.Streams
}

type realPacket struct {
	CodecType string `json:"codec_type"`
	PTS       string `json:"pts_time"`
	Duration  string `json:"duration_time"`
}

func probeRealAudioPackets(ctx context.Context, runner realBurnRunner, path string) []realPacket {
	var document struct {
		Packets []realPacket `json:"packets"`
	}
	probeRealJSON(ctx, runner, &document, "-select_streams", "a:0", "-show_packets", "-show_entries", "packet=codec_type,pts_time,duration_time", path)
	return document.Packets
}

func probeRealVideoFrameTimes(ctx context.Context, runner realBurnRunner, path string) []float64 {
	var document struct {
		Frames []struct {
			PTS string `json:"best_effort_timestamp_time"`
		} `json:"frames"`
	}
	probeRealJSON(ctx, runner, &document, "-select_streams", "v:0", "-show_frames", "-show_entries", "frame=best_effort_timestamp_time", path)
	result := make([]float64, 0, len(document.Frames))
	for _, frame := range document.Frames {
		value, err := strconv.ParseFloat(frame.PTS, 64)
		if err != nil {
			panic(fmt.Sprintf("invalid video PTS %q: %v", frame.PTS, err))
		}
		result = append(result, value)
	}
	return result
}

func probeRealJSON(ctx context.Context, runner realBurnRunner, target any, args ...string) {
	if len(args) == 0 {
		panic("ffprobe JSON requires a media path")
	}
	mediaPath := args[len(args)-1]
	probeArgs := append([]string{"-v", "error"}, args[:len(args)-1]...)
	probeArgs = append(probeArgs, "-of", "json", mediaPath)
	cmd := exec.CommandContext(ctx, runner.ffprobe, probeArgs...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		panic(fmt.Sprintf("ffprobe JSON failed: %v: %s", err, output))
	}
	if err := json.Unmarshal(output, target); err != nil {
		panic(fmt.Sprintf("invalid ffprobe JSON: %v: %s", err, output))
	}
}

func requireAudioPacketsEqual(t *testing.T, before, after []realPacket) {
	t.Helper()
	if len(before) == 0 || len(before) != len(after) {
		t.Fatalf("audio packet count changed: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if before[i].CodecType != "audio" || after[i].CodecType != "audio" || before[i].PTS != after[i].PTS || before[i].Duration != after[i].Duration {
			t.Fatalf("audio packet %d changed: %+v -> %+v", i, before[i], after[i])
		}
	}
}

func requirePerSegmentOffsetsEqual(t *testing.T, beforeVideo, afterVideo []float64, beforeAudio, afterAudio []realPacket, boundaries []float64) {
	t.Helper()
	toTimes := func(packets []realPacket) []float64 {
		result := make([]float64, 0, len(packets))
		for _, packet := range packets {
			value, err := strconv.ParseFloat(packet.PTS, 64)
			if err != nil {
				t.Fatalf("invalid audio PTS %q: %v", packet.PTS, err)
			}
			result = append(result, value)
		}
		return result
	}
	beforeAudioTimes := toTimes(beforeAudio)
	afterAudioTimes := toTimes(afterAudio)
	for _, boundary := range boundaries {
		bv, ok := firstTimeAtOrAfter(beforeVideo, boundary)
		if !ok {
			t.Fatalf("missing input video frame at %.3f", boundary)
		}
		av, ok := firstTimeAtOrAfter(afterVideo, boundary)
		if !ok {
			t.Fatalf("missing output video frame at %.3f", boundary)
		}
		ba, ok := firstTimeAtOrAfter(beforeAudioTimes, boundary)
		if !ok {
			t.Fatalf("missing input audio packet at %.3f", boundary)
		}
		aa, ok := firstTimeAtOrAfter(afterAudioTimes, boundary)
		if !ok {
			t.Fatalf("missing output audio packet at %.3f", boundary)
		}
		beforeOffset := ba - bv
		afterOffset := aa - av
		if math.Abs(beforeOffset-afterOffset) > .001 {
			t.Errorf("segment %.3f A/V offset changed: %.6f -> %.6f", boundary, beforeOffset, afterOffset)
		}
	}
}

func firstTimeAtOrAfter(values []float64, boundary float64) (float64, bool) {
	for _, value := range values {
		if value+1e-6 >= boundary {
			return value, true
		}
	}
	return 0, false
}

func requireTopHalfColorEqual(t *testing.T, before, after []byte, width, height int, at float64) {
	t.Helper()
	means := func(frame []byte) [3]float64 {
		var sums [3]int64
		count := int64(width * (height / 2))
		for i := 0; i < width*(height/2); i++ {
			for channel := 0; channel < 3; channel++ {
				sums[channel] += int64(frame[3*i+channel])
			}
		}
		return [3]float64{float64(sums[0]) / float64(count), float64(sums[1]) / float64(count), float64(sums[2]) / float64(count)}
	}
	beforeMean := means(before)
	afterMean := means(after)
	for channel := 0; channel < 3; channel++ {
		if math.Abs(beforeMean[channel]-afterMean[channel]) > 8 {
			t.Errorf("segment %.1fs channel %d mean changed: %.2f -> %.2f", at, channel, beforeMean[channel], afterMean[channel])
		}
	}
}

func TestRealBurnSpecialPathLongTraditionalTimelineAndCanvas(t *testing.T) {
	runner := realBurnBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	dir := t.TempDir()
	originalDir := filepath.Join(dir, "原始 输入's,[v1]")
	if err := os.Mkdir(originalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(originalDir, "原始 视频's,[v1].mp4")
	if err := runRealBurnFFmpeg(ctx, runner, "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "color=black:size=640x360:rate=25:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000:duration=2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", input); err != nil {
		t.Fatal(err)
	}

	asset := realSelectedFont(t)
	longTraditional := "這是一段真正較長的繁體中文字幕，用來驗證自動換行仍然維持兩行，而且所有文字都停留在安全畫幅之內。"
	if err := subtitlefont.RequireGlyphs(asset, []string{longTraditional}); err != nil {
		t.Fatal(err)
	}
	fontStyle := subtitlefont.Style{FontID: asset.ID, FontSize: 24, MaxLines: 2, BottomMargin: 36, Outline: 2, Shadow: 1}
	layout, err := subtitlefont.LayoutSubtitle(asset, longTraditional, 640, 360, fontStyle, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(layout.Lines) != 2 {
		t.Fatalf("long Traditional Chinese layout lines = %d, want 2: %q", len(layout.Lines), layout.Lines)
	}
	finalText := strings.Join(layout.Lines, "\n")
	literalControlText := `控制 {\c&H0000FF&} \N \h 顯示`
	if err := subtitlefont.RequireGlyphs(asset, []string{literalControlText}); err != nil {
		t.Fatal(err)
	}
	cues := []subtitlecue.Cue{
		{ID: "long-traditional", Start: .2, End: 1.4, SourceText: longTraditional, FinalText: finalText},
		{ID: "literal-controls", Start: 1.5, End: 1.9, SourceText: literalControlText, FinalText: literalControlText},
	}
	ass := filepath.Join(originalDir, "原 字幕's,[v1].ass")
	srt := filepath.Join(originalDir, "原 字幕's,[v1].srt")
	cueStyle := subtitlecue.Style{FontFile: asset.Family, FontSize: 24, MaxLines: 2, BottomMargin: 36, Outline: 2, Shadow: 1, PlayResX: 640, PlayResY: 360}
	if err := subtitlecue.WriteASS(ass, cues, cueStyle); err != nil {
		t.Fatal(err)
	}
	if err := subtitlecue.WriteSRT(srt, cues); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(dir, "work")
	output := filepath.Join(dir, "成片 输出.mp4")
	if err := Burn(ctx, runner, input, ass, output, filepath.Join(realInstalledAssets, "fonts"), 18, 2, workDir); err != nil {
		t.Fatal(err)
	}
	// The original special path is a real Burn input. libass deliberately gets a
	// fixed-name private copy, not the original path whose direct probe fails.
	if _, err := os.Stat(ass); err != nil {
		t.Fatal(err)
	}
	burnLog, err := os.ReadFile(filepath.Join(workDir, "subtitle-burn.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(burnLog), ".subtitle-input.ass") || strings.Contains(string(burnLog), "原 字幕's,[v1].ass") {
		t.Fatalf("burn log does not prove private fixed-name ASS consumption:\n%s", burnLog)
	}

	streams := probeRealStreams(ctx, runner, output)
	if len(streams) != 2 || streams[0].CodecType != "video" || streams[0].Width != 640 || streams[0].Height != 360 || streams[0].SAR != "1:1" || streams[1].CodecType != "audio" {
		t.Fatalf("output canvas/streams changed: %+v", streams)
	}
	videoTimes := probeRealVideoFrameTimes(ctx, runner, output)
	if len(videoTimes) != 50 || math.Abs(videoTimes[0]) > 1e-6 {
		t.Fatalf("first-frame PTS/frame count invalid: first=%v count=%d", videoTimes[0], len(videoTimes))
	}
	for _, test := range []struct {
		at      float64
		minimum int
		maximum int
	}{{0, 0, 20}, {.5, 500, 0}, {1.45, 0, 20}, {1.7, 100, 0}, {1.96, 0, 20}} {
		frame, err := decodeRealFrame(ctx, runner, output, test.at, 640, 360, "gray")
		if err != nil {
			t.Fatal(err)
		}
		bounds := measureBrightPixels(frame, 640, 360)
		if bounds.count < test.minimum || test.maximum > 0 && bounds.count > test.maximum {
			t.Fatalf("bright pixels at %.2fs = %d, want min=%d max=%d", test.at, bounds.count, test.minimum, test.maximum)
		}
		if test.at == 0 && bounds.count > 0 {
			t.Fatalf("first frame must be blank, bounds=%+v", bounds)
		}
		if test.at == .5 {
			if bounds.activeLineWindows != 2 {
				t.Fatalf("rendered long cue line windows = %d, want 2; bounds=%+v", bounds.activeLineWindows, bounds)
			}
			if bounds.minX < 20 || bounds.maxX >= 620 || bounds.minY < 12 || bounds.maxY >= 336 {
				t.Fatalf("subtitle escaped safe 640x360 canvas: %+v", bounds)
			}
		}
	}

	controlFrame, err := decodeRealFrame(ctx, runner, output, 1.7, 640, 360, "rgb24")
	if err != nil {
		t.Fatal(err)
	}
	coloredPixels := 0
	for i := 0; i+2 < len(controlFrame); i += 3 {
		maximum := max(controlFrame[i], max(controlFrame[i+1], controlFrame[i+2]))
		minimum := min(controlFrame[i], min(controlFrame[i+1], controlFrame[i+2]))
		if maximum > 100 && maximum-minimum > 60 {
			coloredPixels++
		}
	}
	if coloredPixels != 0 {
		t.Fatalf("literal ASS override text changed rendered color; colored pixels=%d", coloredPixels)
	}

	beforeAudio, err := runner.probeDuration(ctx, input, "stream:a:0")
	if err != nil {
		t.Fatal(err)
	}
	afterAudio, err := runner.probeDuration(ctx, output, "stream:a:0")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(beforeAudio-afterAudio) > .05 {
		t.Fatalf("audio duration changed: %.3f -> %.3f", beforeAudio, afterAudio)
	}
	beforeStreams := probeRealStreams(ctx, runner, input)
	if len(beforeStreams) != 2 || beforeStreams[1].CodecName != streams[1].CodecName {
		t.Fatalf("audio codec was not stream-copied: %+v -> %+v", beforeStreams, streams)
	}
	requireAudioPacketsEqual(t, probeRealAudioPackets(ctx, runner, input), probeRealAudioPackets(ctx, runner, output))
	parsedSRT, err := subtitlecue.ParseSRT(srt)
	if err != nil || len(parsedSRT) != 2 || parsedSRT[0].FinalText != finalText || parsedSRT[1].FinalText != literalControlText {
		t.Fatalf("readable SRT/final cue mismatch: %+v, %v", parsedSRT, err)
	}
}

func TestRealBurnPreservesPerSegmentAVSyncAndAudioPackets(t *testing.T) {
	runner := realBurnBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	dir := t.TempDir()
	input := filepath.Join(dir, "three-segments.mp4")
	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	for _, segment := range []struct {
		color     string
		frequency int
	}{{"red", 440}, {"green", 660}, {"blue", 880}} {
		args = append(args,
			"-f", "lavfi", "-i", fmt.Sprintf("color=c=%s:size=320x180:rate=25:duration=1", segment.color),
			"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=48000:duration=1", segment.frequency))
	}
	args = append(args,
		"-filter_complex", "[0:v][1:a][2:v][3:a][4:v][5:a]concat=n=3:v=1:a=1[v][a]",
		"-map", "[v]", "-map", "[a]", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", input)
	if err := runRealBurnFFmpeg(ctx, runner, args...); err != nil {
		t.Fatal(err)
	}

	asset := realSelectedFont(t)
	cues := []subtitlecue.Cue{
		{ID: "segment-1", Start: .2, End: .8, FinalText: "第一段字幕"},
		{ID: "segment-2", Start: 1.2, End: 1.8, FinalText: "第二段字幕"},
		{ID: "segment-3", Start: 2.2, End: 2.8, FinalText: "第三段字幕"},
	}
	if err := subtitlefont.RequireGlyphs(asset, []string{"第一段字幕", "第二段字幕", "第三段字幕"}); err != nil {
		t.Fatal(err)
	}
	ass := filepath.Join(dir, "segments.ass")
	if err := subtitlecue.WriteASS(ass, cues, subtitlecue.Style{FontFile: asset.Family, FontSize: 18, MaxLines: 2, BottomMargin: 20, Outline: 1, Shadow: 1, PlayResX: 320, PlayResY: 180}); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "burned.mp4")
	if err := Burn(ctx, runner, input, ass, output, filepath.Join(realInstalledAssets, "fonts"), 18, 3, dir); err != nil {
		t.Fatal(err)
	}

	beforeStreams := probeRealStreams(ctx, runner, input)
	afterStreams := probeRealStreams(ctx, runner, output)
	if len(beforeStreams) != 2 || len(afterStreams) != 2 || beforeStreams[1].CodecName != afterStreams[1].CodecName {
		t.Fatalf("audio codec changed: %+v -> %+v", beforeStreams, afterStreams)
	}
	beforePackets := probeRealAudioPackets(ctx, runner, input)
	afterPackets := probeRealAudioPackets(ctx, runner, output)
	requireAudioPacketsEqual(t, beforePackets, afterPackets)
	beforeVideo := probeRealVideoFrameTimes(ctx, runner, input)
	afterVideo := probeRealVideoFrameTimes(ctx, runner, output)
	if len(beforeVideo) != 75 || len(afterVideo) != 75 || math.Abs(afterVideo[0]) > 1e-6 {
		t.Fatalf("video timestamps invalid: input=%d output=%d first=%v", len(beforeVideo), len(afterVideo), afterVideo[0])
	}
	for i := range beforeVideo {
		if math.Abs(beforeVideo[i]-afterVideo[i]) > 1e-6 {
			t.Fatalf("video PTS %d changed: %.6f -> %.6f", i, beforeVideo[i], afterVideo[i])
		}
	}
	requirePerSegmentOffsetsEqual(t, beforeVideo, afterVideo, beforePackets, afterPackets, []float64{0, 1, 2})
	for _, at := range []float64{.5, 1.5, 2.5} {
		beforeFrame, err := decodeRealFrame(ctx, runner, input, at, 320, 180, "rgb24")
		if err != nil {
			t.Fatal(err)
		}
		afterFrame, err := decodeRealFrame(ctx, runner, output, at, 320, 180, "rgb24")
		if err != nil {
			t.Fatal(err)
		}
		requireTopHalfColorEqual(t, beforeFrame, afterFrame, 320, 180, at)
	}
	beforeAudioDuration, err := runner.probeDuration(ctx, input, "stream:a:0")
	if err != nil {
		t.Fatal(err)
	}
	afterAudioDuration, err := runner.probeDuration(ctx, output, "stream:a:0")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(beforeAudioDuration-afterAudioDuration) > .05 {
		t.Fatalf("three-segment audio duration changed: %.3f -> %.3f", beforeAudioDuration, afterAudioDuration)
	}
}
