package devapp

// 高光任务离线夹具:媒体/音频/传统合成/设备参数库四层假件。中心链的模型推理一律
// 由中心 runtime 提供,这里的假件只覆盖非模型的媒体与信号分析层。
// fakeTaskTranscriber 例外:它只服务直接跑 pipeline.Analyze 的双模式用例(那一层
// 没有中心会话),全链仿真不得用它替代中心转写。

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	highlightmedia "fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/dedup"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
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

type fakeHighlightTaskMedia struct {
	mu                  sync.Mutex
	duration            float64
	durations           map[string]float64
	durationErrors      map[string]error
	boundaries          []float64
	sheetErr            error
	exportFailSubstring string
	probeErrors         map[string]error
	verifyErrors        map[string]error
	durationCalls       int
	sheetCalls          int
	exports             []highlightmedia.ExportRequest
	verifies            []string
	probes              []string
}

func newFakeHighlightTaskMedia() *fakeHighlightTaskMedia {
	return &fakeHighlightTaskMedia{
		duration: 60, durations: map[string]float64{}, durationErrors: map[string]error{},
		probeErrors: map[string]error{}, verifyErrors: map[string]error{},
	}
}

func (m *fakeHighlightTaskMedia) Duration(ctx context.Context, path string) (float64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.durationCalls++
	if err := m.durationErrors[path]; err != nil {
		return 0, err
	}
	if duration := m.durations[path]; duration > 0 {
		return duration, nil
	}
	return m.duration, nil
}

func (m *fakeHighlightTaskMedia) SceneBoundaries(ctx context.Context, _ string, duration float64) ([]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	boundaries := append([]float64(nil), m.boundaries...)
	m.mu.Unlock()
	if len(boundaries) > 0 {
		return boundaries, nil
	}
	return []float64{0, duration}, nil
}

func (m *fakeHighlightTaskMedia) ContactSheet(ctx context.Context, request highlightmedia.SheetRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	m.sheetCalls++
	err := m.sheetErr
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(request.OutputPath), 0o700); err != nil {
		return err
	}
	return os.WriteFile(request.OutputPath, []byte{0xff, 0xd8, 0xff, 0xd9}, 0o600)
}

func (m *fakeHighlightTaskMedia) ExportClip(ctx context.Context, request highlightmedia.ExportRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	m.exports = append(m.exports, request)
	fail := m.exportFailSubstring != "" && strings.Contains(request.OutputPath, m.exportFailSubstring)
	m.mu.Unlock()
	if fail {
		return errors.New("FFmpeg raw 导出模拟失败")
	}
	if err := os.MkdirAll(filepath.Dir(request.OutputPath), 0o700); err != nil {
		return err
	}
	return os.WriteFile(request.OutputPath, []byte("verified raw video"), 0o600)
}

func (m *fakeHighlightTaskMedia) VerifySource(ctx context.Context, path string, expected float64) (highlightmedia.Info, error) {
	if err := ctx.Err(); err != nil {
		return highlightmedia.Info{}, err
	}
	m.mu.Lock()
	m.verifies = append(m.verifies, path)
	err := m.verifyErrors[path]
	m.mu.Unlock()
	if err != nil {
		return highlightmedia.Info{}, err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return highlightmedia.Info{}, errors.New("raw 媒体复查失败")
	}
	return highlightmedia.Info{DurationSec: expected, VideoDurationSec: expected, HasVideo: true}, nil
}

func (m *fakeHighlightTaskMedia) Probe(ctx context.Context, path string) (highlightmedia.Info, error) {
	if err := ctx.Err(); err != nil {
		return highlightmedia.Info{}, err
	}
	m.mu.Lock()
	m.probes = append(m.probes, path)
	err := m.probeErrors[path]
	m.mu.Unlock()
	if err != nil {
		return highlightmedia.Info{}, err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return highlightmedia.Info{}, errors.New("最终媒体复查失败")
	}
	return highlightmedia.Info{DurationSec: 1, VideoDurationSec: 1, HasVideo: true}, nil
}

// SourceFrames 提供 30fps 的假源帧栅格。中心导出链要求媒体层实现 SourceFrameReader,
// 否则 alignExportSource 会否掉每一个 proposal,整集候选都判「无可行导出区间」。
func (m *fakeHighlightTaskMedia) SourceFrames(ctx context.Context, path string, lo, hi float64) (highlightmedia.SourceFrameWindow, error) {
	if err := ctx.Err(); err != nil {
		return highlightmedia.SourceFrameWindow{}, err
	}
	if _, err := m.Probe(ctx, path); err != nil {
		return highlightmedia.SourceFrameWindow{}, err
	}
	version, err := highlightmedia.SourceVersion(path)
	if err != nil {
		return highlightmedia.SourceFrameWindow{}, err
	}
	m.mu.Lock()
	duration := m.duration
	m.mu.Unlock()
	const fps = 30
	first := int64(math.Floor(lo*fps)) - 1
	last := int64(math.Ceil(hi*fps)) + 1
	if first < 0 {
		first = 0
	}
	if limit := int64(duration * fps); last > limit {
		last = limit
	}
	frames := make([]highlightmedia.SourceFrame, 0, last-first+1)
	for pts := first; pts <= last; pts++ {
		frames = append(frames, highlightmedia.SourceFrame{PTS: pts, Seconds: float64(pts) / fps})
	}
	return highlightmedia.SourceFrameWindow{Frames: frames, TimeBaseNum: 1, TimeBaseDen: fps, SourceVersion: version}, nil
}

func (m *fakeHighlightTaskMedia) exportCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.exports)
}

type fakeTraditionalInvocation struct {
	batch       string
	mode        string
	sourceCount int
	composed    []int
	// highlightDomain 是传统合成收到的高光域原始字节。中心任务只允许媒体投影
	// (DecodeCenterTaskLocal 注入 highlight.local),出现执行身份/评分/whisper 路径
	// 就说明中心快照被旧域污染,两条执行契约的互斥被破坏。
	highlightDomain []byte
}

type fakeTraditionalRunner struct {
	mu                    sync.Mutex
	invocations           []fakeTraditionalInvocation
	completed             []string
	failed                []string
	done                  map[string]bool
	failSeq               int
	interruptAfterPrepare bool
	composeHook           func(context.Context, int) error
	composeStarted        chan struct{}
	composeOnce           sync.Once
}

func newFakeTraditionalRunner() *fakeTraditionalRunner {
	return &fakeTraditionalRunner{done: map[string]bool{}}
}

func (r *fakeTraditionalRunner) run(ctx context.Context, cfg *config.Config, _ *ffmpeg.Runner, workDir, batch string, _ engine.Verifier, _ json.RawMessage, events chan<- engine.Event, sources []engine.SourceVersion, options engine.SourceOptions) error {
	r.mu.Lock()
	r.invocations = append(r.invocations, fakeTraditionalInvocation{
		batch: batch, mode: cfg.Master.Cropping.Mode, sourceCount: len(sources),
		highlightDomain: append([]byte(nil), cfg.Highlight...),
	})
	callIndex := len(r.invocations) - 1
	r.mu.Unlock()
	// 中心成片计数只认去重库里的 Done(centerHighlightCompleted),假合成必须落账,
	// 否则完成数恒为 0、每个任务都判目标缺口。
	st, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		return err
	}
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := fmt.Sprintf("%s/%d", batch, source.Seq)
		r.mu.Lock()
		done := r.done[key]
		r.mu.Unlock()
		if done {
			continue
		}
		prepared, err := options.PrepareSource(ctx, source)
		if err == nil {
			err = options.ValidateSource(ctx, prepared)
		}
		if err != nil {
			r.recordFailure(key, source.Seq, events, err)
			continue
		}
		r.mu.Lock()
		interrupt := r.interruptAfterPrepare
		r.interruptAfterPrepare = false
		hook := r.composeHook
		r.mu.Unlock()
		if interrupt {
			return errors.New("传统生成在 raw 后模拟中断")
		}
		// composed 记录「已领取进入合成」的版本序号(与用户版夹具同语义),不是成功
		// 出片数:取消用例正是靠它证明停止后不再领取新版本。
		r.mu.Lock()
		r.invocations[callIndex].composed = append(r.invocations[callIndex].composed, source.Seq)
		r.mu.Unlock()
		if hook != nil {
			if r.composeStarted != nil {
				r.composeOnce.Do(func() { close(r.composeStarted) })
			}
			if err := hook(ctx, source.Seq); err != nil {
				if ctx.Err() != nil {
					break
				}
				return err
			}
		}
		if ctx.Err() != nil {
			break
		}
		r.mu.Lock()
		fail := r.failSeq == source.Seq
		r.mu.Unlock()
		if fail {
			r.recordFailure(key, source.Seq, events, errors.New("传统 compose 模拟失败"))
			continue
		}
		output := filepath.Join(cfg.OutDir, fmt.Sprintf("highlight-%s-%03d.mp4", batch, source.Seq))
		if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(output, []byte("complete traditional output"), 0o600); err != nil {
			return err
		}
		if err := options.ValidateOutput(ctx, prepared, output); err != nil {
			_ = os.Remove(output)
			r.recordFailure(key, source.Seq, events, err)
			continue
		}
		if err := options.OnOutput(ctx, prepared, output); err != nil {
			r.recordFailure(key, source.Seq, events, err)
			continue
		}
		if err := st.MarkDone(source.Seq); err != nil {
			return err
		}
		r.mu.Lock()
		r.done[key] = true
		r.completed = append(r.completed, key)
		r.mu.Unlock()
		events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Pct: 1, Msg: "成功"}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	events <- engine.Event{Type: engine.EvAllDone, Msg: "传统模拟完成"}
	return nil
}

func (r *fakeTraditionalRunner) recordFailure(key string, seq int, events chan<- engine.Event, err error) {
	r.mu.Lock()
	r.failed = append(r.failed, key)
	r.mu.Unlock()
	events <- engine.Event{Type: engine.EvTaskDone, TaskID: seq, Msg: "失败: " + err.Error()}
}

func (r *fakeTraditionalRunner) invocationCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.invocations)
}

func (r *fakeTraditionalRunner) snapshotCalls() []fakeTraditionalInvocation {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]fakeTraditionalInvocation, len(r.invocations))
	for index, call := range r.invocations {
		result[index] = call
		result[index].composed = append([]int(nil), call.composed...)
	}
	return result
}

// fakeHighlightAudioPreparer 必须落真实 WAV 字节与真实 SHA256:中心适配器会逐项
// 比对采样率/声道/时长与内容摘要,假摘要会在上传前就被拒。
type fakeHighlightAudioPreparer struct {
	mu       sync.Mutex
	requests []audio.AudioPrepareRequest
}

func (p *fakeHighlightAudioPreparer) Prepare(_ context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	samples := int64(request.MediaDurationSec * audio.AnalysisSampleRate)
	raw := make([]byte, 44+int(samples)*2)
	copy(raw, "RIFF")
	binary.LittleEndian.PutUint32(raw[4:], uint32(len(raw)-8))
	copy(raw[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(raw[16:], 16)
	binary.LittleEndian.PutUint16(raw[20:], 1)
	binary.LittleEndian.PutUint16(raw[22:], uint16(request.Format.Channels))
	binary.LittleEndian.PutUint32(raw[24:], uint32(request.Format.SampleRate))
	binary.LittleEndian.PutUint32(raw[28:], uint32(request.Format.SampleRate*2))
	binary.LittleEndian.PutUint16(raw[32:], 2)
	binary.LittleEndian.PutUint16(raw[34:], 16)
	copy(raw[36:], "data")
	binary.LittleEndian.PutUint32(raw[40:], uint32(len(raw)-44))
	path := audio.AnalysisWAVPath(request.TaskTempDir, request.EpisodeNumber)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return audio.PreparedAudio{}, err
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return audio.PreparedAudio{}, err
	}
	sum := sha256.Sum256(raw)
	return audio.PreparedAudio{
		SourceVideoPath: request.SourceVideoPath, WAVPath: path,
		EpisodeNumber: request.EpisodeNumber, DurationSec: request.MediaDurationSec, MediaDurationSec: request.MediaDurationSec,
		SampleCount: samples, Format: request.Format, ContentSHA256: hex.EncodeToString(sum[:]),
	}, nil
}

func (p *fakeHighlightAudioPreparer) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

// fakeHighlightSpeechGrid 是假素材的语音栅格:每 10 秒一句,句间留 1 秒静音。
// 转写与信号分析必须共用同一栅格。静音/停顿是导出规划器唯一的切点证据来源,
// 缺了它整集候选都会被判「无可行导出区间」,与评分无关。
func fakeHighlightSpeechGrid(duration float64) (speech, silence, pauses []domain.AudioInterval) {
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

type fakeHighlightAudioAnalyzer struct {
	mu       sync.Mutex
	prepared []audio.PreparedAudio
}

func (a *fakeHighlightAudioAnalyzer) Analyze(_ context.Context, prepared audio.PreparedAudio) (audio.AudioAnalysis, error) {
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
	speech, silence, pauses := fakeHighlightSpeechGrid(prepared.DurationSec)
	return audio.AudioAnalysis{
		EpisodeNumber: prepared.EpisodeNumber, DurationSec: prepared.DurationSec,
		VAD:      domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Coverage: audio.AnalysisCoverage{StartSec: 0, EndSec: prepared.DurationSec, Complete: true},
		Speech:   speech,
		Silence:  silence, Pauses: pauses, Overlaps: []domain.OverlapInterval{},
		SoundEvents: []domain.SoundEvent{}, Frames: frames,
	}, nil
}

func (a *fakeHighlightAudioAnalyzer) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prepared)
}

type fakeTaskTranscriber struct {
	mu           sync.Mutex
	failEpisodes map[int]bool
	calls        []int
}

func (f *fakeTaskTranscriber) Transcribe(ctx context.Context, episode domain.Episode, _ transcript.ProgressFunc) (domain.Transcript, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transcript{}, err
	}
	f.mu.Lock()
	f.calls = append(f.calls, episode.EpisodeNumber)
	fail := f.failEpisodes[episode.EpisodeNumber]
	f.mu.Unlock()
	if fail {
		return domain.Transcript{}, errors.New("中心转写模拟失败")
	}
	result, ok := transcript.LoadSidecar(episode)
	if !ok {
		return domain.Transcript{}, errors.New("测试字幕不可用")
	}
	return result, nil
}

// fakeHighlightVerifier 替代开发版本地参数库。每次 Fetch 返回新副本:生产会在
// 早退与收尾路径清零秘方域,复用同一指针会让续跑拿到空核。
type fakeHighlightVerifier struct {
	mu       sync.Mutex
	checkErr error
	fetchErr error
	timbre   *config.DedupCfg
}

func (v *fakeHighlightVerifier) Check(context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.checkErr
}

func (v *fakeHighlightVerifier) Fetch(context.Context, json.RawMessage) (*config.CoreProfile, int64, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.fetchErr != nil {
		return nil, 0, v.fetchErr
	}
	core := *configfixture.FullCoreProfile()
	// 开发版默认参数库开启音色分离/转换,而高光全链仿真固定无音色选择(音色绑定与
	// 母带链由 center_timbre_task_test 覆盖)。创建期与运行期都读这一份核,音色漂移
	// 门禁比较的正是这两次读取,故默认必须在这里显式关闭而不是只改冻结快照。
	// 只关选择位:生产核是完整合法配置,整份 AudioTimbre 清零会让 MergeCore 把
	// fallback 抹成空串,真实传统链的 Validate 随即拒绝整集。
	core.Dedup.AudioTimbre.Enabled = false
	core.Dedup.StemSeparation.Enabled = false
	core.Dedup.VoiceConversion.Enabled = false
	if v.timbre != nil {
		timbre := *v.timbre
		if timbre.AudioTimbre.Fallback == "" {
			timbre.AudioTimbre.Fallback = core.Dedup.AudioTimbre.Fallback
		}
		core.Dedup.AudioTimbre = timbre.AudioTimbre
		core.Dedup.DSPColoring = timbre.DSPColoring
		core.Dedup.StemSeparation = timbre.StemSeparation
		core.Dedup.VoiceConversion = timbre.VoiceConversion
	}
	return &core, 1, nil
}
