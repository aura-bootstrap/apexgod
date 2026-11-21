package userapp

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
)

func TestHighlightSourceConfigDisablesTraditionalEditing(t *testing.T) {
	cfg := config.Default()
	cfg.Master.Bookends = config.BookendsCfg{IntroEnabled: true, IntroPath: "intro.mp4", OutroEnabled: true, OutroPath: "outro.mp4"}
	cfg.Master.Cropping.Mode = "shuffle"
	cfg.Master.Cropping.MaxHeadTrimSec = 12
	cfg.Master.Cropping.MicroSegmentCount = config.RangeF{Min: 4, Max: 4}
	cfg.Master.Transition.Probability = 1
	cfg.Master.ShotAlignment.ShuffleAlignShot = true
	cfg.Master.BadFrameAvoidance.AvoidBadFrames = true
	before := cfg.Master
	opts := withHighlightSourceConfig(engine.SourceOptions{})
	if opts.PrepareConfig == nil {
		t.Fatal("高光 Source 必须安装配置钩子")
	}
	got := opts.PrepareConfig(cfg)
	if got == cfg || got.Master.Assembly != before.Assembly {
		t.Fatal("高光配置必须隔离副本且保留非剪辑域")
	}
	if got.Master.Bookends != (config.BookendsCfg{}) || got.Master.Cropping.Mode != "full" ||
		got.Master.Cropping.MaxHeadTrimSec != 0 || got.Master.Cropping.MicroSegmentCount != (config.RangeF{Min: 1, Max: 1}) ||
		got.Master.Transition.Probability != 0 || got.Master.ShotAlignment.ShuffleAlignShot || got.Master.BadFrameAvoidance.AvoidBadFrames {
		t.Fatalf("高光传统剪辑禁用不完整: %+v", got.Master)
	}
	if cfg.Master != before {
		t.Fatal("高光配置钩子修改了调用方配置")
	}
}

// engineHighlightConfig 是批处理音频文本链的中心执行档。plan.Run 对流式链返回
// ErrAmbiguousStreamingExecution,完整管线模拟固定用 audio_text_v1。
func engineHighlightConfig() config.HighlightConfig {
	public := config.DefaultHighlightConfig()
	public.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	public.HighlightAnalysisCfg = config.DefaultHighlightCore().HighlightAnalysisCfg
	return public
}

// seedHighlightModel 把执行档直接固化进 config.json 的 highlight.model。
// 本机环境/成片时长剥离到 highlight.local / highlight.export 真值源,
// 与一次性迁移的落盘形态一致;返回公开档供断言。
func seedHighlightModel(t *testing.T, manager *config.HighlightConfigManager, public config.HighlightConfig) config.HighlightConfig {
	t.Helper()
	cfg, err := config.Load(manager.Path())
	if err != nil {
		t.Fatal(err)
	}
	if public.Local != (config.HighlightLocalCfg{}) {
		cfg.Highlight.Local = public.Local
	}
	if public.Export != nil {
		cfg.HighlightExportOverride = public.Export
	}
	stored := public
	stored.Local = config.HighlightLocalCfg{}
	stored.Export = nil
	cfg.HighlightModel = &stored
	if err := cfg.Save(manager.Path()); err != nil {
		t.Fatal(err)
	}
	return public
}

// 以下三层假件只覆盖非模型的媒体与信号分析层。模型推理一律由中心 runtime 提供,
// 假件不得伪造评分或转写响应。

type highlightSimMedia struct {
	mu            sync.Mutex
	duration      float64
	boundaries    []float64
	durationFunc  func(context.Context, string) (float64, error)
	contactSheets []media.SheetRequest
	exports       []media.ExportRequest
}

func (m *highlightSimMedia) Duration(ctx context.Context, path string) (float64, error) {
	if m.durationFunc != nil {
		return m.durationFunc(ctx, path)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return m.duration, nil
}

func (m *highlightSimMedia) SceneBoundaries(ctx context.Context, _ string, _ float64) ([]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]float64(nil), m.boundaries...), nil
}

func (m *highlightSimMedia) ContactSheet(ctx context.Context, request media.SheetRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(request.OutputPath), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(request.OutputPath, []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}, 0o600); err != nil {
		return err
	}
	m.mu.Lock()
	m.contactSheets = append(m.contactSheets, request)
	m.mu.Unlock()
	return nil
}

func (m *highlightSimMedia) ExportClip(ctx context.Context, request media.ExportRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(request.OutputPath), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(request.OutputPath, []byte("verified fake highlight source"), 0o600); err != nil {
		return err
	}
	m.mu.Lock()
	m.exports = append(m.exports, request)
	m.mu.Unlock()
	return nil
}

func (m *highlightSimMedia) Probe(ctx context.Context, path string) (media.Info, error) {
	if err := ctx.Err(); err != nil {
		return media.Info{}, err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return media.Info{}, errors.New("fake media is missing or empty")
	}
	return media.Info{DurationSec: 1, VideoDurationSec: 1, HasVideo: true}, nil
}

func (m *highlightSimMedia) VerifySource(ctx context.Context, path string, expected float64) (media.Info, error) {
	if _, err := m.Probe(ctx, path); err != nil {
		return media.Info{}, err
	}
	return media.Info{DurationSec: expected, VideoDurationSec: expected, HasVideo: true}, nil
}

func (m *highlightSimMedia) exportCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.exports)
}

// SourceFrames 提供 30fps 的假源帧栅格。中心导出链要求媒体层实现 SourceFrameReader,
// 否则 alignExportSource 会否掉每一个 proposal,整集候选都判「无可行导出区间」。
func (m *highlightSimMedia) SourceFrames(ctx context.Context, path string, lo, hi float64) (media.SourceFrameWindow, error) {
	if err := ctx.Err(); err != nil {
		return media.SourceFrameWindow{}, err
	}
	if _, err := m.Probe(ctx, path); err != nil {
		return media.SourceFrameWindow{}, err
	}
	version, err := media.SourceVersion(path)
	if err != nil {
		return media.SourceFrameWindow{}, err
	}
	const fps = 30
	first := int64(math.Floor(lo*fps)) - 1
	last := int64(math.Ceil(hi*fps)) + 1
	if first < 0 {
		first = 0
	}
	if limit := int64(m.duration * fps); last > limit {
		last = limit
	}
	frames := make([]media.SourceFrame, 0, last-first+1)
	for pts := first; pts <= last; pts++ {
		frames = append(frames, media.SourceFrame{PTS: pts, Seconds: float64(pts) / fps})
	}
	return media.SourceFrameWindow{Frames: frames, TimeBaseNum: 1, TimeBaseDen: fps, SourceVersion: version}, nil
}

type highlightSimAudioPreparer struct {
	mu       sync.Mutex
	requests []audio.AudioPrepareRequest
}

func (p *highlightSimAudioPreparer) Prepare(_ context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	return audio.PreparedAudio{
		SourceVideoPath: request.SourceVideoPath, WAVPath: audio.AnalysisWAVPath(request.TaskTempDir, request.EpisodeNumber),
		EpisodeNumber: request.EpisodeNumber, DurationSec: request.MediaDurationSec, MediaDurationSec: request.MediaDurationSec,
		SampleCount: int64(request.MediaDurationSec * audio.AnalysisSampleRate), Format: request.Format,
		ContentSHA256: strings.Repeat("a", 64),
	}, nil
}

func (p *highlightSimAudioPreparer) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

// highlightSimSpeechGrid 是假素材的语音栅格:每 10 秒一句,句间留 1 秒静音。
// 转写与信号分析必须共用同一栅格。静音/停顿是导出规划器唯一的切点证据来源,
// 缺了它整集候选都会被判「无可行导出区间」,与评分无关。
func highlightSimSpeechGrid(duration float64) (speech, silence, pauses []domain.AudioInterval) {
	speech = []domain.AudioInterval{}
	silence = []domain.AudioInterval{{StartSec: 0, EndSec: 0.5}}
	pauses = []domain.AudioInterval{}
	for start := 0.0; start+10 <= duration; start += 10 {
		speech = append(speech, domain.AudioInterval{StartSec: start + 0.5, EndSec: start + 9.5})
		if start+10 < duration {
			gap := domain.AudioInterval{StartSec: start + 9.5, EndSec: start + 10.5}
			silence = append(silence, gap)
			pauses = append(pauses, gap)
		}
	}
	silence = append(silence, domain.AudioInterval{StartSec: duration - 0.5, EndSec: duration})
	return speech, silence, pauses
}

type highlightSimAudioAnalyzer struct {
	mu       sync.Mutex
	prepared []audio.PreparedAudio
}

func (a *highlightSimAudioAnalyzer) Analyze(_ context.Context, prepared audio.PreparedAudio) (audio.AudioAnalysis, error) {
	a.mu.Lock()
	a.prepared = append(a.prepared, prepared)
	a.mu.Unlock()
	frames := make([]audio.PCMFrame, 0, int(prepared.DurationSec*2)+1)
	for start := 0.0; start < prepared.DurationSec; start += 0.5 {
		end := start + 0.5
		if end > prepared.DurationSec {
			end = prepared.DurationSec
		}
		frames = append(frames, audio.PCMFrame{
			StartSec: start, EndSec: end, RMS: 0.1, DBFS: -20, PeakDBFS: -14,
			ZeroCrossingRate: 0.1, Speech: true, PitchValid: true, PitchHz: 180, PitchConfidence: 0.9,
		})
	}
	speech, silence, pauses := highlightSimSpeechGrid(prepared.DurationSec)
	return audio.AudioAnalysis{
		EpisodeNumber: prepared.EpisodeNumber, DurationSec: prepared.DurationSec,
		VAD:      domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Coverage: audio.AnalysisCoverage{StartSec: 0, EndSec: prepared.DurationSec, Complete: true},
		Speech:   speech,
		Silence:  silence, Pauses: pauses, Overlaps: []domain.OverlapInterval{},
		SoundEvents: []domain.SoundEvent{}, Frames: frames,
	}, nil
}

func (a *highlightSimAudioAnalyzer) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prepared)
}
