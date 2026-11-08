package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/transcript"
	localhighlight "fengshen-slicer/internal/highlight"
)

// TestDevelopmentStreamProjectionHelpers 验证冻结任务快照中的流式参数经
// developmentStreamOptions / developmentAudioAnalysisOptions 投影为任务
// 10/11 可直接消费的入参：默认投影通过各自 Validate，显式数值（含合法零值）
// 逐字段原样保留，legacy 链投影保持零值。
func TestDevelopmentStreamProjectionHelpers(t *testing.T) {
	analysis := localhighlight.StreamAnalysisDefaults()

	options := developmentStreamOptions(analysis)
	want := transcript.StreamOptions{
		WindowSec: 30, StepSec: 2, StableRounds: 2,
		TimestampToleranceSec: 0.20, FinalizeDelaySec: 2,
	}
	if options != want {
		t.Fatalf("默认流式窗口投影不符: got %+v want %+v", options, want)
	}
	if err := options.Validate(); err != nil {
		t.Fatalf("投影的 StreamOptions 应可被流式后端直接消费: %v", err)
	}

	custom := analysis
	custom.StreamWindowSec = 45
	custom.StreamStepSec = 3
	custom.StreamStableRounds = 4
	custom.StreamTimestampToleranceSec = 0
	custom.StreamFinalizeDelaySec = 0
	options = developmentStreamOptions(custom)
	if options.WindowSec != 45 || options.StepSec != 3 || options.StableRounds != 4 ||
		options.TimestampToleranceSec != 0 || options.FinalizeDelaySec != 0 {
		t.Fatalf("显式流式参数（含零值）未被原样投影: %+v", options)
	}
	if err := options.Validate(); err != nil {
		t.Fatalf("含零容差/零延迟的流式参数应通过校验: %v", err)
	}

	projected := developmentAudioAnalysisOptions(analysis)
	if err := projected.Validate(); err != nil {
		t.Fatalf("投影的 AnalysisOptions 应通过音频校验: %v", err)
	}
	if projected.VAD != (audio.VADOptions{
		NoiseFloorPercentile: 20, EnterOffsetDB: 10, ExitOffsetDB: 6,
		AbsoluteEnterDBFS: -50, AbsoluteExitDBFS: -55, EnterFrames: 2, ExitFrames: 3,
		MinSpeechDurationSec: 0.06, MergeSpeechGapSec: 0.20, PauseThresholdSec: 0.35,
	}) {
		t.Fatalf("VAD 投影不符: %+v", projected.VAD)
	}
	if projected.Pitch != (audio.PitchOptions{
		MinHz: 70, MaxHz: 350, MinRMS: 0.003,
		MinConfidence: 0.55, MaxZeroCrossingRate: 0.30,
	}) {
		t.Fatalf("音高投影不符: %+v", projected.Pitch)
	}
	if projected.Overlap != (audio.ConservativeOverlapDetector{MinConsecutiveFrames: 3, MinConfidence: 0.60}) {
		t.Fatalf("重叠说话投影不符: %+v", projected.Overlap)
	}

	// legacy 链的流式字段全为零：投影必须保持零值，audio 的零值语义会选择
	// 默认分析行为，任务 10/11 不会在批处理链上读到伪造的流式参数。
	legacyAnalysis := localhighlight.LegacyAnalysisDefaults()
	if got := developmentStreamOptions(legacyAnalysis); got != (transcript.StreamOptions{}) {
		t.Fatalf("legacy 配置的流式窗口投影必须为零值: %+v", got)
	}
	legacy := developmentAudioAnalysisOptions(legacyAnalysis)
	if legacy != (audio.AnalysisOptions{}) {
		t.Fatalf("legacy 配置的音频分析投影必须为零值: %+v", legacy)
	}
	if legacy.WithDefaults() != audio.DefaultAnalysisOptions() {
		t.Fatalf("零值投影应回退到默认分析选项")
	}
}

// TestDevelopmentStreamingTranscriberProjection 验证
// developmentStreamingTranscriber 用任务快照冻结的 whisper_stream_cli_path +
// whisper_model_path 构造固定流式后端；批处理 whisper_cli_path 不会被隐式
// 复用，Identity() 只随流式 CLI 与模型变化，供任务 10/11 的检查点恢复校验。
func TestDevelopmentStreamingTranscriberProjection(t *testing.T) {
	dir := t.TempDir()
	streamCLI := filepath.Join(dir, "whisper-stream-cli.exe")
	batchCLI := filepath.Join(dir, "whisper-cli.exe")
	model := filepath.Join(dir, "ggml-model.bin")
	vadModel := filepath.Join(dir, "ggml-vad.bin")
	if err := os.WriteFile(model, []byte("model-bytes"), 0o600); err != nil {
		t.Fatalf("写入模型占位文件失败: %v", err)
	}
	snapshotWith := func(local localhighlight.LocalConfig) localhighlight.Config {
		return localhighlight.Config{Local: local}
	}

	if got := developmentStreamingTranscriber(snapshotWith(localhighlight.LocalConfig{})); got != nil {
		t.Fatalf("空本机快照不得构造流式后端: %+v", got)
	}
	if got := developmentStreamingTranscriber(snapshotWith(localhighlight.LocalConfig{
		WhisperCLIPath: batchCLI, WhisperModelPath: model,
	})); got != nil {
		t.Fatalf("批处理 whisper_cli_path 不得被隐式复用为流式后端: %+v", got)
	}
	if got := developmentStreamingTranscriber(snapshotWith(localhighlight.LocalConfig{
		WhisperStreamCLIPath: streamCLI,
	})); got != nil {
		t.Fatalf("缺少模型路径不得构造流式后端: %+v", got)
	}

	local := localhighlight.LocalConfig{
		WhisperCLIPath: batchCLI, WhisperStreamCLIPath: streamCLI,
		WhisperModelPath: model, VADModelPath: vadModel, WhisperThreads: 6,
	}
	got := developmentStreamingTranscriber(snapshotWith(local))
	if got == nil {
		t.Fatal("流式 CLI 与模型路径齐备时应构造固定流式后端")
	}
	if got.CLIPath != streamCLI || got.ModelPath != model || got.Threads != 6 ||
		!got.VAD || got.VADModelPath != vadModel {
		t.Fatalf("流式后端字段与冻结快照不一致: %+v", got)
	}

	identity := got.Identity()
	if !strings.Contains(identity, streamCLI) || !strings.Contains(identity, model) {
		t.Fatalf("Identity 必须冻结流式 CLI 与模型身份: %q", identity)
	}
	if strings.Contains(identity, batchCLI) {
		t.Fatalf("Identity 不得包含批处理 CLI 路径: %q", identity)
	}
	if again := developmentStreamingTranscriber(snapshotWith(local)); again == nil || again.Identity() != identity {
		t.Fatal("同一冻结快照的流式身份必须稳定，检查点恢复才能校验通过")
	}

	batchRotated := local
	batchRotated.WhisperCLIPath = filepath.Join(dir, "whisper-cli-v2.exe")
	if rotated := developmentStreamingTranscriber(snapshotWith(batchRotated)); rotated == nil || rotated.Identity() != identity {
		t.Fatal("批处理 CLI 轮换不得影响流式后端身份")
	}
	streamRotated := local
	streamRotated.WhisperStreamCLIPath = filepath.Join(dir, "whisper-stream-cli-v2.exe")
	if rotated := developmentStreamingTranscriber(snapshotWith(streamRotated)); rotated == nil || rotated.Identity() == identity {
		t.Fatal("流式 CLI 轮换必须改变身份，使旧检查点恢复校验失败")
	}

	noVAD := local
	noVAD.VADModelPath = ""
	if without := developmentStreamingTranscriber(snapshotWith(noVAD)); without == nil || without.VAD || without.VADModelPath != "" {
		t.Fatalf("未配置 VAD 模型时流式后端不得启用 VAD: %+v", without)
	}
}
