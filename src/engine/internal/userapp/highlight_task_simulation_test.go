package userapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/secret"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

// 全链仿真只替换四个外部边界:模型中心(HTTP 假中心)、媒体工具链、设备参数库
// 与传统合成。任务创建、冻结、会话、日志、目录、清单与完成状态都走生产代码路径。

const (
	highlightSimRawMediaMarker = "PRIVATE-RAW-EPISODE-MARKER"
	highlightSimDialogueMarker = "完整对白"
)

// highlightSimScenario 描述假中心对单个候选的评分应答。preset 决定事件形态,
// failCode 非空即让该 job 以中心执行器错误码终态失败。
type highlightSimScenario struct {
	preset   string
	delay    time.Duration
	failCode string
}

const (
	highlightSimPresetSingle     = "single"
	highlightSimPresetZero       = "zero_output"
	highlightSimPresetLowScore   = "low_score"
	highlightSimPresetIncomplete = "incomplete"
	highlightSimPresetDuplicate  = "duplicate"
)

type highlightSimOptions struct {
	defaultScenario highlightSimScenario
	scenarios       map[int]highlightSimScenario
	duration        float64
	boundaries      []float64
	// serialize 让假中心按候选序号依次完成评分,用于对照「顺序完成」与「乱序完成」的永久记录。
	serialize          bool
	holdTranscribe     bool
	holdScore          bool
	workers            int
	maxCandidates      int
	publicMutator      func(*highlightapi.PublicConfig)
	transcribeFailures int
	failTranscribe     map[int]string
	stream             bool
}

type highlightSimTraditionalCall struct {
	Mode     string
	Sources  []engine.SourceVersion
	Composed []int
}

type highlightSimTraditional struct {
	mu             sync.Mutex
	calls          []highlightSimTraditionalCall
	composeHook    func(context.Context, int) error
	composeStarted chan struct{}
	composeOnce    sync.Once
}

func (r *highlightSimTraditional) run(ctx context.Context, cfg *config.Config, _ *ffmpeg.Runner, workDir string, _ string, _ engine.Verifier, _ json.RawMessage, events chan<- engine.Event, sources []engine.SourceVersion, opts engine.SourceOptions) error {
	call := highlightSimTraditionalCall{Mode: cfg.Master.Cropping.Mode, Sources: append([]engine.SourceVersion(nil), sources...)}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	callIndex := len(r.calls) - 1
	r.mu.Unlock()
	completed := 0
	st, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		return err
	}
	for _, source := range sources {
		if ctx.Err() != nil {
			break
		}
		events <- engine.Event{Type: engine.EvTaskStart, TaskID: source.Seq, Msg: fmt.Sprintf("版本 %d 开始", source.Seq)}
		if opts.PrepareSource != nil {
			updated, err := opts.PrepareSource(ctx, source)
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				return err
			}
			source = updated
		}
		if opts.ValidateSource != nil {
			if err := opts.ValidateSource(ctx, source); err != nil {
				return err
			}
		}
		call.Composed = append(call.Composed, source.Seq)
		r.mu.Lock()
		r.calls[callIndex].Composed = append(r.calls[callIndex].Composed, source.Seq)
		r.mu.Unlock()
		if r.composeHook != nil {
			if r.composeStarted != nil {
				r.composeOnce.Do(func() { close(r.composeStarted) })
			}
			if err := r.composeHook(ctx, source.Seq); err != nil {
				if ctx.Err() != nil {
					break
				}
				return err
			}
		}
		if ctx.Err() != nil {
			break
		}
		output := filepath.Join(cfg.OutDir, fmt.Sprintf("final-%03d.mp4", source.Seq))
		if err := os.MkdirAll(cfg.OutDir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(output, []byte("verified fake final output"), 0o600); err != nil {
			return err
		}
		if opts.ValidateOutput != nil {
			if err := opts.ValidateOutput(ctx, source, output); err != nil {
				return err
			}
		}
		if opts.OnOutput != nil {
			if err := opts.OnOutput(ctx, source, output); err != nil {
				return err
			}
		}
		// 生产链在 OnOutput 之后落完成状态,中心成片计数只认去重库里的 Done。
		if err := st.MarkDone(source.Seq); err != nil {
			return err
		}
		completed++
		events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Pct: 1, Msg: "成功"}
	}
	if ctx.Err() != nil {
		for _, source := range sources {
			for _, seq := range call.Composed {
				if seq == source.Seq {
					events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Msg: "中断"}
					break
				}
			}
			break
		}
	}
	events <- engine.Event{Type: engine.EvAllDone, Msg: fmt.Sprintf("完成 %d/%d", completed, len(sources))}
	return nil
}

func (r *highlightSimTraditional) snapshotCalls() []highlightSimTraditionalCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]highlightSimTraditionalCall, len(r.calls))
	for index, call := range r.calls {
		result[index] = call
		result[index].Sources = append([]engine.SourceVersion(nil), call.Sources...)
		result[index].Composed = append([]int(nil), call.Composed...)
	}
	return result
}

// highlightSimWAVPreparer 必须落真实 WAV 字节与真实 SHA256:中心适配器会逐项
// 比对采样率/声道/时长与内容摘要,假摘要会在上传前就被拒。
type highlightSimWAVPreparer struct {
	mu       sync.Mutex
	requests []audio.AudioPrepareRequest
}

func (p *highlightSimWAVPreparer) Prepare(_ context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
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

func (p *highlightSimWAVPreparer) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.requests)
}

// highlightSimVerifier 替代设备参数库。每次 Fetch 返回新副本:生产会在早退与
// 收尾路径清零秘方域,复用同一指针会让续跑拿到空核。
type highlightSimVerifier struct {
	mu        sync.Mutex
	checkErr  error
	fetchErr  error
	highlight config.HighlightCfg
}

func (v *highlightSimVerifier) Check(context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.checkErr
}

func (v *highlightSimVerifier) Fetch(context.Context, json.RawMessage) (*config.CoreProfile, int64, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.fetchErr != nil {
		return nil, 0, v.fetchErr
	}
	core := *config.DefaultCoreProfile()
	core.Highlight = v.highlight
	return &core, 1, nil
}

type highlightSimFixture struct {
	server      *server
	center      *modelcentertest.Center
	verifier    *highlightSimVerifier
	media       *highlightSimMedia
	audio       *highlightSimWAVPreparer
	analyzer    *highlightSimAudioAnalyzer
	traditional *highlightSimTraditional
	policyRef   domain.ExportPolicyRef
	srcDir      string
	episodePath string

	mu                 sync.Mutex
	defaultScenario    highlightSimScenario
	scenarios          map[int]highlightSimScenario
	serialize          bool
	holdTranscribe     bool
	holdScore          bool
	scoreCond          *sync.Cond
	scoreTurn          int
	scoreOrder         []int
	transcribeFailures int
	failTranscribe     map[int]string
}

func (f *highlightSimFixture) scenarioFor(index int) highlightSimScenario {
	f.mu.Lock()
	defer f.mu.Unlock()
	if scenario, ok := f.scenarios[index]; ok {
		return scenario
	}
	return f.defaultScenario
}

func (f *highlightSimFixture) setDefaultScenario(scenario highlightSimScenario) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defaultScenario = scenario
}

func (f *highlightSimFixture) setHoldTranscribe(hold bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdTranscribe = hold
}

func (f *highlightSimFixture) setHoldScore(hold bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holdScore = hold
}

func (f *highlightSimFixture) scoreCompletions() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.scoreOrder...)
}

func (f *highlightSimFixture) centerRequests(scene string) []modelcentertest.Request {
	var result []modelcentertest.Request
	for _, request := range f.center.Requests() {
		if request.Scene == scene {
			result = append(result, request)
		}
	}
	return result
}

// handle 是假中心的推理替身:转写返回覆盖整集的对白,评分按候选 scenario 产出事件。
func (f *highlightSimFixture) handle(request modelcentertest.Request) modelcentertest.Response {
	f.mu.Lock()
	serialize, holdTranscribe, holdScore := f.serialize, f.holdTranscribe, f.holdScore
	f.mu.Unlock()
	switch request.Scene {
	case "highlight.transcribe":
		if holdTranscribe {
			return modelcentertest.Response{Hold: true}
		}
		f.mu.Lock()
		if request.Body.Transcribe != nil {
			if code := f.failTranscribe[request.Body.Transcribe.EpisodeNumber]; code != "" {
				f.mu.Unlock()
				return modelcentertest.Response{Code: code}
			}
		}
		if f.transcribeFailures > 0 {
			f.transcribeFailures--
			f.mu.Unlock()
			return modelcentertest.Response{Code: "center_result_invalid/model_load"}
		}
		f.mu.Unlock()
		duration := 0.0
		if request.Body.Transcribe != nil {
			duration = f.media.duration
		}
		var items []integration.RuntimeTranscriptItem
		for index, start := 1, 0.0; start+10 <= duration; index, start = index+1, start+10 {
			text := fmt.Sprintf("第 %d 句%s。", index, highlightSimDialogueMarker)
			probability := 0.99
			items = append(items, integration.RuntimeTranscriptItem{
				StartSec: start + 0.5, EndSec: start + 9.5, Text: text, Probability: &probability,
				Words: []integration.RuntimeTranscriptWord{{StartSec: start + 0.5, EndSec: start + 9.5, Text: text, Probability: &probability}},
			})
		}
		if request.Body.Transcribe.Stream {
			commit := integration.RuntimeStreamCommit{EpisodeNumber: request.Body.Transcribe.EpisodeNumber, Revision: 1, CommittedThroughSec: duration, Items: items, Final: true}
			return modelcentertest.Response{Commits: []integration.RuntimeStreamCommit{commit}, Stream: &commit}
		}
		return modelcentertest.Response{Items: items}
	case "highlight.score":
		if request.Body.Score == nil {
			return modelcentertest.Response{Code: "center_request_invalid"}
		}
		index := request.Body.Score.CandidateIndex
		scenario := f.scenarioFor(index)
		if serialize {
			// 串行 profile 按候选序号依次完成,与 delay 决定的乱序 profile 形成对照。
			f.mu.Lock()
			for f.scoreTurn != index {
				f.scoreCond.Wait()
			}
			f.mu.Unlock()
			defer func() {
				f.mu.Lock()
				f.scoreTurn++
				f.scoreCond.Broadcast()
				f.mu.Unlock()
			}()
		}
		if scenario.delay > 0 {
			time.Sleep(scenario.delay)
		}
		f.mu.Lock()
		f.scoreOrder = append(f.scoreOrder, index)
		f.mu.Unlock()
		if scenario.failCode != "" {
			return modelcentertest.Response{Code: scenario.failCode}
		}
		if holdScore {
			return modelcentertest.Response{Hold: true}
		}
		return modelcentertest.Response{Events: highlightSimEvents(*request.Body.Score, scenario.preset)}
	}
	return modelcentertest.Response{Code: "center_executor_failed"}
}

func highlightSimEvents(input integration.RuntimeScoreInput, preset string) []*integration.RuntimeRawEvent {
	if preset == highlightSimPresetZero || len(input.EligibleUnits) == 0 {
		return []*integration.RuntimeRawEvent{}
	}
	startID := input.EligibleUnits[0].ID
	endID := input.EligibleUnits[len(input.EligibleUnits)-1].ID
	event := func(highlight, completeness float64) *integration.RuntimeRawEvent {
		return &integration.RuntimeRawEvent{
			HighlightScore: highlight, ConflictScore: .9, EmotionScore: .9, ReversalScore: .9,
			VisualScore: .9, HookScore: .9, CompletenessScore: completeness,
			StartUnitID: &startID, EndUnitID: &endID,
			Title: "音频文本高光", Reason: "台词和音频证据齐备", Tags: []string{"剧情"}, IncludeInCompilation: true,
		}
	}
	switch preset {
	case highlightSimPresetLowScore:
		return []*integration.RuntimeRawEvent{event(.2, .95)}
	case highlightSimPresetIncomplete:
		return []*integration.RuntimeRawEvent{event(.95, .2)}
	case highlightSimPresetDuplicate:
		return []*integration.RuntimeRawEvent{event(.95, .9), event(.95, .9)}
	default:
		return []*integration.RuntimeRawEvent{event(.95, .9)}
	}
}

// highlightSimResolveServer 只服务调参解析:创建链的 analysis 冻结记录必须来自
// 服务器下发,离线会回落流式默认档。运行时 base 走 verify-task 全量下发,夹具把
// 同一份 public 分析值镜像进 highlightSimVerifier 的 core.Highlight。
func highlightSimResolveServer(t *testing.T, public highlightapi.PublicConfig) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/highlight-config/resolve" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, err := json.Marshal(highlightapi.ResolveResponse{
			ConfigRef: highlightapi.ConfigRef{Track: highlightapi.TrackTraditional, Version: 1, SHA256: strings.Repeat("a", 64), SecretRevision: "secret-rev-1"},
			Config:    public,
		})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	t.Setenv(highlightURLEnv, server.URL)
}

func newHighlightSimFixture(t *testing.T, options highlightSimOptions) *highlightSimFixture {
	t.Helper()
	if options.duration == 0 {
		options.duration = 120
	}
	if options.boundaries == nil {
		options.boundaries = []float64{0, options.duration}
	}
	if options.workers == 0 {
		options.workers = 2
	}
	fixture := &highlightSimFixture{
		defaultScenario: options.defaultScenario, scenarios: options.scenarios,
		serialize: options.serialize, holdTranscribe: options.holdTranscribe, holdScore: options.holdScore,
		transcribeFailures: options.transcribeFailures, failTranscribe: options.failTranscribe,
	}
	fixture.scoreCond = sync.NewCond(&fixture.mu)
	fixture.center = modelcentertest.New(modelcentertest.Options{Handler: fixture.handle})
	t.Cleanup(fixture.center.Close)

	public := highlightapi.DefaultPublicConfig()
	if options.stream {
		public = highlightapi.DefaultStreamPublicConfig()
	}
	public.Quality.CandidateWorkers = options.workers
	public.Quality.MaxCandidatesPerEpisode = options.maxCandidates
	if options.publicMutator != nil {
		options.publicMutator(&public)
	}
	highlightSimResolveServer(t, public)

	oldVersion := appVersion
	appVersion = "highlight-simulation-test"
	t.Cleanup(func() { appVersion = oldVersion })

	s := newGatedServer(t, map[string]any{"ok": true})
	fixture.server = s
	localSecrets := secret.NewMemorySecretStore()
	s.highlightSecrets = localSecrets
	s.highlightConfig = config.NewHighlightConfigManager(s.exeDir, localSecrets)
	model := engineHighlightConfig()
	model.AnalysisChain = public.AnalysisChain
	model.Local = config.DefaultHighlightLocal()
	model.Version = 1
	seedHighlightModel(t, s.highlightConfig, model)

	policy := domain.DraftExportPolicy()
	_, hash, err := domain.CanonicalExportPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	fixture.policyRef = domain.ExportPolicyRef{Kind: "highlight_export", Version: 1, SHA256: hash}
	s.highlightExportPolicyResolver = func(context.Context, string, json.RawMessage) (highlightapi.ExportPolicyResolveResponse, error) {
		return highlightapi.ExportPolicyResolveResponse{Policy: policy, PolicyRef: fixture.policyRef}, nil
	}
	caps := integration.RuntimeCapabilities{Schema: 1}
	whisperComponent, whisperProtocol := "whisper-batch", domain.CenterWhisperBatchProtocol
	if options.stream {
		whisperComponent, whisperProtocol = "whisper-stream", domain.CenterWhisperStreamProtocol
	}
	for _, v := range []struct{ scene, component, protocol string }{
		{"highlight.transcribe", whisperComponent, whisperProtocol},
		{"highlight.score", "llama-runtime", domain.CenterLlamaProtocol},
	} {
		caps.Capabilities = append(caps.Capabilities, integration.RuntimeCapability{
			Scene: v.scene, State: integration.CapabilityAvailable,
			Binding:   &integration.ExecutionBindingRef{Scene: v.scene, Revision: 1, SHA256: strings.Repeat("ab", 32)},
			Component: &integration.ExecutionComponentRef{ID: v.component, Version: "v1", ManifestSHA256: strings.Repeat("cd", 32), Protocol: v.protocol},
		})
	}
	vadEnabled := false
	caps.Capabilities[0].VADEnabled = &vadEnabled
	s.centerCapabilitiesReader = func(context.Context) (integration.RuntimeCapabilities, error) { return caps, nil }
	s.centerTimbreReader = func(context.Context, json.RawMessage) (domain.CenterTimbreConfig, error) {
		return domain.CenterTimbreConfig{}, nil
	}
	shared, err := integration.New(fixture.center.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.modelCenterClient = shared
	fixture.verifier = &highlightSimVerifier{}
	fixture.verifier.highlight = config.HighlightCfg{HighlightAnalysisCfg: publicHighlightAnalysis(public)}

	s.runner.Source = "highlight-simulation"
	fixture.media = &highlightSimMedia{duration: options.duration, boundaries: options.boundaries}
	s.highlightMediaFactory = func(_, _ string, _ float64) highlightTaskMedia { return fixture.media }
	fixture.audio = &highlightSimWAVPreparer{}
	fixture.analyzer = &highlightSimAudioAnalyzer{}
	s.highlightAudioFactory = func(_, _ string) (audio.AudioPreparer, audio.Analyzer) {
		if options.stream {
			return fixture.audio, centerStreamAnalyzer{fixture.analyzer}
		}
		return fixture.audio, fixture.analyzer
	}
	fixture.traditional = &highlightSimTraditional{composeStarted: make(chan struct{})}
	s.highlightRunSources = fixture.traditional.run
	fixture.srcDir = filepath.Join(s.exeDir, "episodes")
	fixture.episodePath = filepath.Join(fixture.srcDir, "第1集.mp4")
	return fixture
}

func (f *highlightSimFixture) createTask(t *testing.T, target int, episodePaths ...string) *store.Task {
	t.Helper()
	if err := os.MkdirAll(f.srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if len(episodePaths) == 0 {
		episodePaths = []string{f.episodePath}
	}
	for _, path := range episodePaths {
		if err := os.WriteFile(path, []byte(highlightSimRawMediaMarker), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	body, err := json.Marshal(map[string]any{
		"task_mode": "highlight", "model_execution": "center", "name": "用户高光模拟",
		"src_dir": f.srcDir, "episode_files": episodePaths, "target": target,
		"export_policy_ref": f.policyRef,
	})
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	f.server.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建高光任务失败: %d %s", recorder.Code, recorder.Body.String())
	}
	var created struct {
		Task store.Task `json:"task"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	task, err := f.server.taskDB.GetTask(created.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func highlightSimSRTTimestamp(seconds float64) string {
	totalMilliseconds := int(seconds * 1000)
	hours := totalMilliseconds / 3600000
	totalMilliseconds %= 3600000
	minutes := totalMilliseconds / 60000
	totalMilliseconds %= 60000
	wholeSeconds := totalMilliseconds / 1000
	milliseconds := totalMilliseconds % 1000
	return fmt.Sprintf("%02d:%02d:%02d.%03d", hours, minutes, wholeSeconds, milliseconds)
}

// writeHighlightSimSidecar 落一份与假音频分析同栅格的同名字幕。默认夹具不写字幕,
// 以便全链仿真真的走中心转写;只有字幕短路用例才调用它。
func (f *highlightSimFixture) writeHighlightSimSidecar(t *testing.T) {
	t.Helper()
	var subtitle strings.Builder
	for index, start := 1, 0.0; start+10 <= f.media.duration; index, start = index+1, start+10 {
		fmt.Fprintf(&subtitle, "%d\n%s --> %s\n第 %d 句%s。\n\n", index,
			highlightSimSRTTimestamp(start+0.5), highlightSimSRTTimestamp(start+9.5), index, highlightSimDialogueMarker)
	}
	path := strings.TrimSuffix(f.episodePath, filepath.Ext(f.episodePath)) + ".srt"
	if err := os.WriteFile(path, []byte(subtitle.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *highlightSimFixture) createStandardTask(t *testing.T) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"name": "普通任务不应评分", "src_dir": f.srcDir,
		"episode_regex": `^第(\d+)集\.mp4$`, "target": 1,
	})
	recorder := httptest.NewRecorder()
	f.server.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(body)))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建普通任务失败: %d %s", recorder.Code, recorder.Body.String())
	}
}

func (f *highlightSimFixture) configForTask(t *testing.T, task *store.Task, mode string) *config.Config {
	t.Helper()
	cfg, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	if mode != "" {
		cfg.Master.Cropping.Mode = mode
	}
	return cfg
}

type highlightSimRun struct {
	fixture       *highlightSimFixture
	taskID        int64
	result        chan error
	consumerDone  chan struct{}
	published     chan engine.Event
	collectorDone chan struct{}
	mu            sync.Mutex
	events        []engine.Event
}

func (f *highlightSimFixture) startTask(task *store.Task, cfg *config.Config, ctx context.Context) *highlightSimRun {
	run := &highlightSimRun{
		fixture: f, taskID: task.ID, result: make(chan error, 1), consumerDone: make(chan struct{}),
		published: make(chan engine.Event, 4096), collectorDone: make(chan struct{}),
	}
	f.server.mu.Lock()
	f.server.runs[task.ID] = &taskRunState{total: task.Target, taskWorkers: 1}
	f.server.mu.Unlock()
	if err := f.server.taskDB.SetStatus(task.ID, store.TaskRunning); err != nil {
		panic(err)
	}
	f.server.hub.mu.Lock()
	f.server.hub.clients[run.published] = struct{}{}
	f.server.hub.mu.Unlock()
	go func() {
		for event := range run.published {
			run.mu.Lock()
			run.events = append(run.events, event)
			run.mu.Unlock()
		}
		close(run.collectorDone)
	}()
	events := make(chan engine.Event, 4096)
	go func() {
		f.server.consume(events, task.ID)
		close(run.consumerDone)
	}()
	taskInfo, _ := json.Marshal(map[string]any{
		"band": false, "target": task.Target, "hw": map[string]any{"os": "test"}, "task_mode": "highlight",
	})
	go func() {
		err := f.server.runHighlightTask(ctx, task, cfg, f.verifier, taskInfo, events)
		if err != nil {
			events <- engine.Event{Type: engine.EvError, Msg: err.Error()}
		}
		run.result <- err
	}()
	return run
}

func (r *highlightSimRun) wait(t *testing.T) error {
	t.Helper()
	var err error
	select {
	case err = <-r.result:
	case <-time.After(60 * time.Second):
		t.Fatal("高光模拟运行超时")
	}
	select {
	case <-r.consumerDone:
	case <-time.After(10 * time.Second):
		t.Fatal("高光模拟事件消费者未结束")
	}
	r.fixture.server.hub.mu.Lock()
	delete(r.fixture.server.hub.clients, r.published)
	r.fixture.server.hub.mu.Unlock()
	close(r.published)
	<-r.collectorDone
	if err != nil {
		for _, event := range r.snapshotEvents() {
			t.Logf("仿真事件 %v %s", event.Type, event.Msg)
		}
		if task, getErr := r.fixture.server.taskDB.GetTask(r.taskID); getErr == nil {
			if raw, readErr := os.ReadFile(filepath.Join(task.WorkDir, "highlight_analysis_diagnostics.json")); readErr == nil {
				t.Logf("分析诊断: %s", raw)
			}
		}
		for _, request := range r.fixture.center.Requests() {
			t.Logf("中心请求 scene=%s component=%s transcribe=%v score=%v", request.Scene, request.Body.Component.ID, request.Body.Transcribe != nil, request.Body.Score != nil)
		}
	}
	return err
}

func (r *highlightSimRun) stop() {
	r.fixture.server.mu.Lock()
	if current := r.fixture.server.runs[r.taskID]; current != nil {
		current.stopped = true
	}
	r.fixture.server.mu.Unlock()
}

func (r *highlightSimRun) snapshotEvents() []engine.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]engine.Event(nil), r.events...)
}

func (f *highlightSimFixture) runTask(t *testing.T, task *store.Task, cfg *config.Config) error {
	t.Helper()
	return f.startTask(task, cfg, context.Background()).wait(t)
}

func (f *highlightSimFixture) storedTask(t *testing.T, id int64) *store.Task {
	t.Helper()
	task, err := f.server.taskDB.GetTask(id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func assertHighlightSimSourcesRemoved(t *testing.T, task *store.Task) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(task.WorkDir, "highlight_sources")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned raw source directory remains: %v", err)
	}
}

func readHighlightSimCatalog(t *testing.T, task *store.Task) (catalog.Catalog, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(task.WorkDir, "highlight_catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var value catalog.Catalog
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value, data
}

func readHighlightSimJournal(t *testing.T, task *store.Task) centerJobJournalData {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(task.WorkDir, "highlight_center_jobs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var value centerJobJournalData
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func readHighlightSimManifest(t *testing.T, task *store.Task) finalize.Manifest {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(task.OutDir, "highlights.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest finalize.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

// assertHighlightSimSecurity 守护两条边界:原始素材字节不得进入任何元数据;
// 台词只允许留在任务私有回执里,不得进入目录/摘要/清单/任务行/事件。
func assertHighlightSimSecurity(t *testing.T, fixture *highlightSimFixture, task *store.Task, events []engine.Event) {
	t.Helper()
	public := []string{}
	for _, name := range []string{
		filepath.Join(task.WorkDir, "highlight_catalog.json"),
		filepath.Join(task.OutDir, "analysis_summary.json"),
		filepath.Join(task.OutDir, "highlights.json"),
	} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		public = append(public, string(data))
	}
	encodedTask, _ := json.Marshal(task)
	encodedEvents, _ := json.Marshal(events)
	public = append(public, string(encodedTask), string(encodedEvents))
	var eventText strings.Builder
	for _, event := range events {
		eventText.WriteString(event.Msg)
		eventText.WriteByte('\n')
	}
	public = append(public, eventText.String())

	all := append([]string(nil), public...)
	for _, root := range []string{task.WorkDir, task.OutDir} {
		if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			all = append(all, path+"\n"+string(data))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for index, value := range all {
		if strings.Contains(value, highlightSimRawMediaMarker) {
			t.Fatalf("安全扫描发现原始素材标记泄漏到元数据[%d]", index)
		}
	}
	for index, value := range public {
		if strings.Contains(value, highlightSimDialogueMarker) || strings.Contains(value, "data:image") {
			t.Fatalf("公开元数据[%d]包含台词或图片: %s", index, value)
		}
	}
	for _, request := range fixture.center.Requests() {
		raw, err := json.Marshal(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), highlightSimRawMediaMarker) {
			t.Fatal("中心请求携带了原始素材字节")
		}
	}
}

func assertHighlightSimSingleSummary(t *testing.T, events []engine.Event, wantType engine.EventType, want string) {
	t.Helper()
	count := 0
	for _, event := range events {
		if strings.HasPrefix(event.Msg, "高光任务总结：") {
			count++
			if event.Type != wantType || event.Msg != want {
				t.Fatalf("最终总结事件错误: %+v", event)
			}
		}
		if strings.HasPrefix(event.Msg, "高光成片：") || strings.HasPrefix(event.Msg, "高光分析汇总：") {
			t.Fatalf("旧汇总日志仍输出: %+v", event)
		}
	}
	if count != 1 {
		t.Fatalf("最终总结数量 = %d, want 1: %+v", count, events)
	}
}

func TestHighlightTaskSimulationFullChain(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{})
	task := fixture.createTask(t, 2)
	run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
	if err := run.wait(t); err != nil {
		t.Fatal(err)
	}
	stored := fixture.storedTask(t, task.ID)
	if stored.Status != store.TaskDone || stored.Done != 2 || stored.Failed != 0 || stored.PlannedTotal == nil || *stored.PlannedTotal != 2 {
		t.Fatalf("完整任务状态错误: %+v", stored)
	}
	frozen, err := config.CenterHighlightExecutionFromTask(stored.ParamsJSON)
	if err != nil || frozen == nil || frozen.ModelExecution != "center" || frozen.ScoreRoute != "center" {
		t.Fatalf("中心执行快照未固定: %+v err=%v", frozen, err)
	}
	value, _ := readHighlightSimCatalog(t, stored)
	if len(value.Selected) != 2 || value.AnalysisSummary.ZeroOutput || value.AnalysisSummary.TargetShortfall != 0 {
		t.Fatalf("目录选择错误: %+v", value)
	}
	calls := fixture.traditional.snapshotCalls()
	if len(calls) != 1 || len(calls[0].Sources) != 2 || !reflect.DeepEqual(calls[0].Composed, []int{1, 2}) {
		t.Fatalf("传统生成调用错误: %+v", calls)
	}
	manifest := readHighlightSimManifest(t, stored)
	if len(manifest.Highlights) != 2 {
		t.Fatalf("最终清单错误: %+v", manifest)
	}
	for _, item := range manifest.Highlights {
		if item.Path == "" || item.SourceEnd <= item.SourceStart || item.Title == "" || item.Reason == "" || item.Score < 0.7 {
			t.Fatalf("清单来源元数据不完整: %+v", item)
		}
		if _, err := os.Stat(filepath.Join(stored.OutDir, filepath.FromSlash(item.Path))); err != nil {
			t.Fatal(err)
		}
	}
	// 转写与评分都必须真的经中心:每集一次转写,每候选一次评分。
	if transcribes := fixture.centerRequests("highlight.transcribe"); len(transcribes) != 1 {
		t.Fatalf("中心转写次数错误: %+v", transcribes)
	}
	scores := fixture.centerRequests("highlight.score")
	if len(scores) != value.AnalysisSummary.Candidates || len(scores) == 0 {
		t.Fatalf("中心评分次数 = %d, want %d", len(scores), value.AnalysisSummary.Candidates)
	}
	for _, request := range scores {
		if request.Body.Score == nil || request.Body.Score.AnalysisChain != string(domain.AnalysisChainAudioTextV1) || request.Body.Score.AudioFeatures == nil {
			t.Fatalf("评分请求不是音频文本契约: %+v", request.Body.Score)
		}
		if request.Body.Transcribe != nil || request.Body.Vision != nil {
			t.Fatalf("文本评分意外携带转写或视觉输入: %+v", request.Body)
		}
	}
	if fixture.audio.callCount() != 1 || fixture.analyzer.callCount() != 1 {
		t.Fatalf("共享音频未被复用: prepare=%d analyze=%d", fixture.audio.callCount(), fixture.analyzer.callCount())
	}
	assertHighlightSimSourcesRemoved(t, stored)
	assertHighlightSimSecurity(t, fixture, stored, run.snapshotEvents())
	assertHighlightSimSingleSummary(t, run.snapshotEvents(), engine.EvAllDone, "高光任务总结：处理成功 1 集，失败 0 集，成片 2/2 条")
	var scoreLines []string
	scored := 0
	for _, event := range run.snapshotEvents() {
		if event.Type != engine.EvLog || !strings.Contains(event.Msg, "评分 [") {
			continue
		}
		scoreLines = append(scoreLines, event.Msg)
		if strings.Contains(event.Msg, "失败（") {
			continue
		}
		if !strings.Contains(event.Msg, "事件") || !strings.Contains(event.Msg, "入选 ") {
			t.Fatalf("评分日志缺少事件结论: %q", event.Msg)
		}
		scored++
	}
	if len(scoreLines) != value.AnalysisSummary.Candidates || scored == 0 {
		t.Fatalf("评分日志行数 = %d（含结论 %d）, want %d: %v", len(scoreLines), scored, value.AnalysisSummary.Candidates, scoreLines)
	}
	requestsBefore := len(fixture.center.Requests())
	fixture.createStandardTask(t)
	if len(fixture.center.Requests()) != requestsBefore {
		t.Fatal("普通任务创建触发了中心模型调用")
	}
}

func TestHighlightTaskSimulationPreservesCroppingModes(t *testing.T) {
	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
			task := fixture.createTask(t, 1)
			if err := fixture.runTask(t, task, fixture.configForTask(t, task, mode)); err != nil {
				t.Fatal(err)
			}
			stored := fixture.storedTask(t, task.ID)
			calls := fixture.traditional.snapshotCalls()
			if len(calls) != 1 || calls[0].Mode != mode || len(calls[0].Sources) != 1 {
				t.Fatalf("高光被强制改为 full 或版本数错误: %+v", calls)
			}
			value, before := readHighlightSimCatalog(t, stored)
			_, after := readHighlightSimCatalog(t, stored)
			if !bytes.Equal(before, after) || len(value.Selected) != 1 {
				t.Fatal("传统生成改写了高光目录")
			}
			if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 1 {
				t.Fatalf("模式 %s 清单不一一对应: %+v", mode, manifest)
			}
		})
	}
}

func TestHighlightTaskSimulationShortfallAndZeroOutput(t *testing.T) {
	// 中心链把有产出的目标缺口记为部分完成,零产出仍失败,两端同构;
	// 目录/清单仍须如实记录已出片数,不得用重复或未审核事件补足。
	t.Run("target_shortfall", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
		task := fixture.createTask(t, 4)
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
		err := run.wait(t)
		if err != nil {
			t.Fatalf("有产出的目标缺口不应作为整任务失败: %v", err)
		}
		stored := fixture.storedTask(t, task.ID)
		value, _ := readHighlightSimCatalog(t, stored)
		if stored.Status != store.TaskPartial || stored.Done != 2 || *stored.PlannedTotal != 2 || len(value.Selected) != 2 || value.AnalysisSummary.TargetShortfall != 2 {
			t.Fatalf("目标不足状态错误: task=%+v summary=%+v", stored, value.AnalysisSummary)
		}
		assertHighlightSimSingleSummary(t, run.snapshotEvents(), engine.EvPartialDone, "高光任务总结：处理成功 1 集，失败 0 集，成片 2/4 条")
	})

	t.Run("duplicate_shortfall", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetDuplicate}})
		task := fixture.createTask(t, 3)
		err := fixture.runTask(t, task, fixture.configForTask(t, task, "full"))
		if err != nil {
			t.Fatalf("重复事件未用于补足目标,已有产出应部分完成: %v", err)
		}
		stored := fixture.storedTask(t, task.ID)
		value, _ := readHighlightSimCatalog(t, stored)
		if stored.Status != store.TaskPartial || len(value.Selected) != 2 || value.AnalysisSummary.DuplicateEvents != 2 || value.AnalysisSummary.TargetShortfall != 1 || stored.Done != 2 {
			t.Fatalf("重复事件被用于补足目标: %+v task=%+v", value.AnalysisSummary, stored)
		}
	})

	// 模型零事件时仍按每集保底直接截取候选窗口(不评分、不走安全切点规划),固定保底出内容。
	t.Run(highlightSimPresetZero, func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetZero}})
		task := fixture.createTask(t, 2)
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
		if err := run.wait(t); err != nil {
			t.Fatalf("保底有产出后仍有缺口,应部分完成: %v", err)
		}
		stored := fixture.storedTask(t, task.ID)
		value, _ := readHighlightSimCatalog(t, stored)
		if stored.Status != store.TaskPartial || stored.Done != 1 || stored.Failed != 0 || stored.PlannedTotal == nil || *stored.PlannedTotal != 1 || len(value.Selected) != 1 {
			t.Fatalf("候选保底未补足到每集保底数: task=%+v selected=%d", stored, len(value.Selected))
		}
		if value.Selected[0].SourceCut != nil {
			t.Fatalf("候选保底不应携带安全切点证据: %+v", value.Selected[0])
		}
		if summary := value.AnalysisSummary; summary.ZeroOutput || summary.SelectedEvents != 1 || summary.TargetShortfall != 1 || summary.CandidateFallbackEvents != 1 {
			t.Fatalf("候选保底诊断错误: %+v", summary)
		}
		if len(fixture.traditional.snapshotCalls()) != 1 {
			t.Fatalf("候选保底传统生成次数错误: %+v", fixture.traditional.snapshotCalls())
		}
		if _, err := os.Stat(stored.OutDir); err != nil {
			t.Fatalf("候选保底未创建成片目录: %v", err)
		}
	})

	// 每集硬保底:低分/不完整事件虽被阈值拒绝,仍按每集保底数补足;安全切点与时长上限不放宽,
	// 补足只到保底数为止,不越过保底去凑全局目标。
	for _, preset := range []string{highlightSimPresetLowScore, highlightSimPresetIncomplete} {
		t.Run(preset, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: preset}})
			task := fixture.createTask(t, 2)
			run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
			if err := run.wait(t); err != nil {
				t.Fatalf("硬保底有产出后仍有缺口,应部分完成: %v", err)
			}
			stored := fixture.storedTask(t, task.ID)
			value, _ := readHighlightSimCatalog(t, stored)
			if stored.Status != store.TaskPartial || stored.Done != 1 || stored.Failed != 0 || stored.PlannedTotal == nil || *stored.PlannedTotal != 1 || len(value.Selected) != 1 {
				t.Fatalf("硬保底未补足到每集保底数: task=%+v selected=%d", stored, len(value.Selected))
			}
			if summary := value.AnalysisSummary; summary.ZeroOutput || summary.SelectedEvents != 1 || summary.TargetShortfall != 1 {
				t.Fatalf("硬保底诊断错误: %+v", summary)
			}
			if len(fixture.traditional.snapshotCalls()) != 1 {
				t.Fatalf("硬保底传统生成次数错误: %+v", fixture.traditional.snapshotCalls())
			}
			if _, err := os.Stat(stored.OutDir); err != nil {
				t.Fatalf("硬保底未创建成片目录: %v", err)
			}
		})
	}
}

func TestHighlightTaskSimulationCandidateLimitFromServer(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		duration: 120, boundaries: []float64{0, 60, 120}, maxCandidates: 1,
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle},
	})
	task := fixture.createTask(t, 4)
	if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
		t.Fatalf("候选上限生效后的部分完成失败: %v", err)
	}
	stored := fixture.storedTask(t, task.ID)
	value, _ := readHighlightSimCatalog(t, stored)
	if value.AnalysisSummary.Candidates != 1 || len(value.Selected) != 1 || stored.Status != store.TaskPartial {
		t.Fatalf("每集候选上限未生效: summary=%+v selected=%d status=%s", value.AnalysisSummary, len(value.Selected), stored.Status)
	}
}

func TestHighlightTaskSimulationDirectCutCandidateLimitUsesHighlightCap(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		duration: 120, boundaries: []float64{0, 60, 120}, maxCandidates: 1,
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle},
		publicMutator: func(public *highlightapi.PublicConfig) {
			public.Quality.MinHighlightsPerEpisode = 0
			public.Quality.MaxHighlightsPerEpisode = 2
			public.Quality.ScoringSelectionDisabled = true
		},
	})
	fastMode := true
	local, err := fixture.server.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	local.HighlightOverride.Quality.ScoringSelectionDisabled = &fastMode
	if err := local.Save(fixture.server.cfgPath); err != nil {
		t.Fatal(err)
	}
	task := fixture.createTask(t, 4)
	if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
		t.Fatalf("快速直裁按每集高光上限召回失败: %v", err)
	}
	stored := fixture.storedTask(t, task.ID)
	value, _ := readHighlightSimCatalog(t, stored)
	if value.AnalysisSummary.Candidates != 2 || len(value.Selected) != 2 || stored.Status != store.TaskPartial {
		t.Fatalf("快速直裁误用服务器候选上限: summary=%+v selected=%d status=%s", value.AnalysisSummary, len(value.Selected), stored.Status)
	}
}

func TestHighlightTaskSimulationTransientNativeFailureRecoversSession(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}, transcribeFailures: 1, stream: true,
	})
	task := fixture.createTask(t, 1)
	_ = fixture.runTask(t, task, fixture.configForTask(t, task, "full"))
	stored := fixture.storedTask(t, task.ID)
	journal := readHighlightSimJournal(t, stored)
	transcribeJobs := []integration.RuntimeSnapshot{}
	for _, job := range journal.Jobs {
		if job.Binding.Scene == "highlight.transcribe" {
			transcribeJobs = append(transcribeJobs, job)
		}
	}
	if len(transcribeJobs) != 2 || transcribeJobs[0].Code != "center_result_invalid/model_load" || transcribeJobs[1].State != "succeeded" || !transcribeJobs[1].Acknowledged {
		t.Fatalf("恢复回执错误: %+v", transcribeJobs)
	}
	if transcribeJobs[0].SessionID == transcribeJobs[1].SessionID {
		t.Fatal("恢复没有重开任务会话")
	}
}

func TestHighlightTaskSimulationConsecutiveNativeFailuresStopBackend(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}, stream: true,
		failTranscribe: map[int]string{
			1: "center_result_invalid/model_load", 2: "center_result_invalid/model_load", 3: "center_result_invalid/model_load",
		},
	})
	episodePaths := []string{
		filepath.Join(fixture.srcDir, "第1集.mp4"),
		filepath.Join(fixture.srcDir, "第2集.mp4"),
		filepath.Join(fixture.srcDir, "第3集.mp4"),
	}
	task := fixture.createTask(t, 3, episodePaths...)
	run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
	err := run.wait(t)
	if err == nil || !strings.Contains(err.Error(), "原生流式 Whisper 后端不可用") || !strings.Contains(err.Error(), "center_result_invalid/model_load") {
		t.Fatalf("三连失败未返回稳定后端终态: %v", err)
	}
	stored := fixture.storedTask(t, task.ID)
	value, loadErr := catalog.NewStreamStore(stored.WorkDir).Load()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if stored.Status != store.TaskFailed || value.AnalysisSummary.EpisodeFailures != 2 || value.AnalysisSummary.UnprocessedEpisodes != 1 {
		t.Fatalf("三连失败状态或统计错误: %+v summary=%+v", stored, value.AnalysisSummary)
	}
	if requests := fixture.centerRequests("highlight.transcribe"); len(requests) != 6 {
		t.Fatalf("每集必须只恢复重试一次: %+v", requests)
	}
	var messages []string
	for _, event := range run.snapshotEvents() {
		messages = append(messages, event.Msg)
	}
	joined := strings.Join(messages, "\n")
	for episodeNumber := 1; episodeNumber <= 3; episodeNumber++ {
		for _, message := range []string{
			fmt.Sprintf("第 %d 集零进度转写失败后恢复并重试一次（center_result_invalid/model_load）", episodeNumber),
			fmt.Sprintf("第 %d 集零进度转写重试后仍失败（center_result_invalid/model_load）", episodeNumber),
		} {
			if !strings.Contains(joined, message) {
				t.Fatalf("用户可见日志缺少 %q: %s", message, joined)
			}
		}
	}
}

func TestHighlightTaskSimulationModelFailureIsolation(t *testing.T) {
	for _, code := range []string{
		"center_llama_inference_failed",
		"center_runtime_busy",
		"center_job_timeout",
		"center_result_invalid",
	} {
		t.Run(code, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{
				duration: 120, boundaries: []float64{0, 60, 120},
				scenarios: map[int]highlightSimScenario{
					0: {failCode: code},
					1: {preset: highlightSimPresetSingle},
				},
			})
			task := fixture.createTask(t, 1)
			if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
				t.Fatal(err)
			}
			stored := fixture.storedTask(t, task.ID)
			value, _ := readHighlightSimCatalog(t, stored)
			if stored.Status != store.TaskDone || stored.Done != 1 || len(value.Selected) != 1 || value.Selected[0].StartSec < 30 {
				t.Fatalf("失败候选污染了目录或其他候选未继续: %+v selected=%+v", value.AnalysisSummary, value.Selected)
			}
			if len(value.AnalysisSummary.CandidateFailures) == 0 {
				t.Fatalf("缺少候选技术失败诊断: %+v", value.AnalysisSummary)
			}
			if calls := fixture.traditional.snapshotCalls(); len(calls) != 1 || len(calls[0].Sources) != 1 {
				t.Fatalf("未审核候选进入传统生成: %+v", calls)
			}
		})
	}
}

func TestHighlightTaskSimulationGlobalAuthorizationFailures(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		check error
		fetch error
	}{
		{name: "device_check", check: errors.New("设备授权失败")},
		{name: "params_fetch", fetch: errors.New("参数库下发失败")},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{})
			fixture.verifier.checkErr = testCase.check
			fixture.verifier.fetchErr = testCase.fetch
			task := fixture.createTask(t, 1)
			run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
			if err := run.wait(t); err == nil {
				t.Fatal("全局授权/参数失败仍被当作成功")
			}
			stored := fixture.storedTask(t, task.ID)
			if stored.Status != store.TaskFailed || stored.Done != 0 || len(fixture.center.Requests()) != 0 || len(fixture.traditional.snapshotCalls()) != 0 {
				t.Fatalf("全局失败未隔离: %+v requests=%+v", stored, fixture.center.Requests())
			}
			if _, err := os.Stat(filepath.Join(stored.WorkDir, "highlight_catalog.json")); !os.IsNotExist(err) {
				t.Fatal("全局失败仍写入目录")
			}
		})
	}
}

func TestHighlightTaskSimulationResumeKeepsFrozenIdentity(t *testing.T) {
	t.Run("after_catalog_zero_scoring", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
		task := fixture.createTask(t, 1)
		cfg := fixture.configForTask(t, task, "window")
		if err := fixture.runTask(t, task, cfg); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		_, before := readHighlightSimCatalog(t, stored)
		requestsBefore := len(fixture.center.Requests())
		// 轮换服务端调参不得影响已冻结任务:续跑只读目录,不重新解析、不重新评分。
		highlightSimResolveServer(t, highlightapi.DefaultStreamPublicConfig())
		if err := fixture.runTask(t, stored, cfg); err != nil {
			t.Fatal(err)
		}
		stored = fixture.storedTask(t, task.ID)
		_, after := readHighlightSimCatalog(t, stored)
		if !bytes.Equal(before, after) || len(fixture.center.Requests()) != requestsBefore {
			t.Fatal("目录后续跑重新评分或改写目录")
		}
		calls := fixture.traditional.snapshotCalls()
		if len(calls) != 2 || len(calls[0].Sources) != 1 || len(calls[1].Sources) != 1 ||
			calls[0].Sources[0].HighlightID != calls[1].Sources[0].HighlightID || calls[0].Sources[0].Seq != calls[1].Sources[0].Seq {
			t.Fatalf("续跑版本映射变化: %+v", calls)
		}
		if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 1 {
			t.Fatalf("幂等续跑复制了清单: %+v", manifest)
		}
	})

	t.Run("before_catalog_keeps_frozen_snapshot", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{holdTranscribe: true})
		task := fixture.createTask(t, 1)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), ctx)
		deadline := time.Now().Add(10 * time.Second)
		for len(fixture.centerRequests("highlight.transcribe")) == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if len(fixture.centerRequests("highlight.transcribe")) == 0 {
			t.Fatal("未进入转写取消点")
		}
		run.stop()
		cancel()
		if err := run.wait(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("转写取消错误不符合预期: %v", err)
		}
		stored := fixture.storedTask(t, task.ID)
		if stored.Status != store.TaskStopped {
			t.Fatalf("取消状态错误: %+v", stored)
		}
		if _, err := os.Stat(filepath.Join(stored.WorkDir, "highlight_catalog.json")); !os.IsNotExist(err) {
			t.Fatal("目录前取消仍写入目录")
		}
		frozen, err := config.CenterHighlightExecutionFromTask(stored.ParamsJSON)
		if err != nil || frozen == nil {
			t.Fatalf("目录前取消未保留冻结快照: %+v err=%v", frozen, err)
		}
		if len(fixture.centerRequests("highlight.score")) != 0 {
			t.Fatal("转写取消后仍领取评分工作")
		}
		fixture.setHoldTranscribe(false)
		if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
			t.Fatal(err)
		}
		after, err := config.CenterHighlightExecutionFromTask(fixture.storedTask(t, task.ID).ParamsJSON)
		if err != nil || !reflect.DeepEqual(frozen, after) {
			t.Fatalf("续跑改写了冻结身份: %+v -> %+v err=%v", frozen, after, err)
		}
	})
}

// 中心固定 4 个候选 worker,配置不再决定并发。这里守护的是 surviving 性质:
// 完成顺序不得改变永久记录。用假中心串行/乱序两种完成profile做对照。
func TestHighlightTaskSimulationCompletionOrderEquivalent(t *testing.T) {
	type result struct {
		selected []catalog.Selected
		manifest []finalize.Highlight
		events   []engine.Event
	}
	runProfile := func(t *testing.T, delays map[int]time.Duration, serialize bool) (result, []int) {
		scenarios := map[int]highlightSimScenario{}
		for index, delay := range delays {
			scenarios[index] = highlightSimScenario{preset: highlightSimPresetSingle, delay: delay}
		}
		fixture := newHighlightSimFixture(t, highlightSimOptions{
			duration: 180, boundaries: []float64{0, 60, 120, 180}, scenarios: scenarios, serialize: serialize,
		})
		task := fixture.createTask(t, 3)
		run := fixture.startTask(task, fixture.configForTask(t, task, "shuffle"), context.Background())
		if err := run.wait(t); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		value, _ := readHighlightSimCatalog(t, stored)
		selected := append([]catalog.Selected(nil), value.Selected...)
		for index := range selected {
			selected[index].SourcePath = ""
			selected[index].SourceSize = 0
			selected[index].SourceMTimeNS = 0
			// 两次 profile 各自建临时素材,源文件身份(大小:修改时间)天然不同;
			// 切点证据的其余字段必须逐字一致。
			if cut := selected[index].SourceCut; cut != nil {
				normalized := *cut
				normalized.SourceVersion = ""
				selected[index].SourceCut = &normalized
			}
		}
		return result{selected: selected, manifest: readHighlightSimManifest(t, stored).Highlights, events: run.snapshotEvents()}, fixture.scoreCompletions()
	}

	sequential, sequentialOrder := runProfile(t, map[int]time.Duration{0: 300 * time.Millisecond, 1: 200 * time.Millisecond, 2: 50 * time.Millisecond}, true)
	concurrent, concurrentOrder := runProfile(t, map[int]time.Duration{0: 300 * time.Millisecond, 1: 200 * time.Millisecond, 2: 50 * time.Millisecond}, false)
	if reflect.DeepEqual(sequentialOrder, concurrentOrder) {
		t.Fatalf("两种 profile 完成顺序相同,对照无效: %v", sequentialOrder)
	}
	if !reflect.DeepEqual(sequential.selected, concurrent.selected) || !reflect.DeepEqual(sequential.manifest, concurrent.manifest) {
		t.Fatalf("完成顺序改变了永久记录:\n序=%+v\n乱=%+v", sequential.selected, concurrent.selected)
	}
	for name, events := range map[string][]engine.Event{"sequential": sequential.events, "concurrent": concurrent.events} {
		last := -1.0
		for _, event := range events {
			if event.OverallPct == nil {
				continue
			}
			if *event.OverallPct < last {
				t.Fatalf("%s 总进度回退: %f -> %f", name, last, *event.OverallPct)
			}
			last = *event.OverallPct
		}
		if last != 1 {
			t.Fatalf("%s 没有完整全链进度: %f", name, last)
		}
	}
}

func TestHighlightTaskSimulationCancellation(t *testing.T) {
	t.Run("scoring_stops_new_candidates", func(t *testing.T) {
		// 中心固定 4 个候选 worker:5 个候选里恰好 4 个在取消前已在途,
		// 第 5 个必须留在队列里,取消后不得再被领取。
		fixture := newHighlightSimFixture(t, highlightSimOptions{
			duration: 300, boundaries: []float64{0, 60, 120, 180, 240, 300}, holdScore: true, workers: 4,
		})
		task := fixture.createTask(t, 2)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), ctx)
		deadline := time.Now().Add(10 * time.Second)
		for len(fixture.centerRequests("highlight.score")) < 4 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if len(fixture.centerRequests("highlight.score")) != 4 {
			t.Fatalf("未进入评分取消点: %d", len(fixture.centerRequests("highlight.score")))
		}
		run.stop()
		cancel()
		if err := run.wait(t); err == nil {
			t.Fatal("评分取消未返回错误")
		}
		if scores := len(fixture.centerRequests("highlight.score")); scores != 4 {
			t.Fatalf("取消后领取了新的候选: %d", scores)
		}
		stored := fixture.storedTask(t, task.ID)
		if stored.Status != store.TaskStopped || len(fixture.traditional.snapshotCalls()) != 0 {
			t.Fatalf("评分取消仍产出: %+v", stored)
		}
		fixture.setHoldScore(false)
		if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
			t.Fatalf("评分取消后续跑失败: %v", err)
		}
		stored = fixture.storedTask(t, task.ID)
		if stored.Status != store.TaskDone || stored.Done != 2 {
			t.Fatalf("评分取消后续跑状态错误: %+v", stored)
		}
		if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 2 {
			t.Fatalf("评分取消后续跑清单不完整: %+v", manifest)
		}
		assertHighlightSimSourcesRemoved(t, stored)
	})

	t.Run("compose_stops_new_versions_and_resumes", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{})
		started := make(chan struct{})
		fixture.traditional.composeStarted = started
		fixture.traditional.composeHook = func(ctx context.Context, _ int) error {
			<-ctx.Done()
			return ctx.Err()
		}
		task := fixture.createTask(t, 2)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), ctx)
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("未进入传统生成取消点")
		}
		run.stop()
		cancel()
		// 停止后中心链仍会按缺口报错,用户可见状态由「已暂停」承接,不是失败。
		_ = run.wait(t)
		stored := fixture.storedTask(t, task.ID)
		calls := fixture.traditional.snapshotCalls()
		if stored.Status != store.TaskStopped || len(calls) != 1 || !reflect.DeepEqual(calls[0].Composed, []int{1}) {
			t.Fatalf("传统生成取消后领取新版本: task=%+v calls=%+v", stored, calls)
		}
		assertHighlightSimSourcesRemoved(t, stored)
		requestsBefore := len(fixture.center.Requests())
		fixture.traditional.composeHook = nil
		if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
			t.Fatal(err)
		}
		if len(fixture.center.Requests()) != requestsBefore {
			t.Fatal("compose 取消后的目录续跑重新评分")
		}
		if manifest := readHighlightSimManifest(t, fixture.storedTask(t, task.ID)); len(manifest.Highlights) != 2 {
			t.Fatalf("compose 续跑清单不完整: %+v", manifest)
		}
		assertHighlightSimSourcesRemoved(t, fixture.storedTask(t, task.ID))
	})
}

func TestHighlightTaskSimulationFailedComposeCleansRawAndResumeReexports(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
	fixture.traditional.composeHook = func(context.Context, int) error {
		return errors.New("注入传统生成失败")
	}
	task := fixture.createTask(t, 1)
	run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
	if err := run.wait(t); err == nil || !strings.Contains(err.Error(), "注入传统生成失败") {
		t.Fatalf("传统生成故障未按预期返回: %v", err)
	}
	stored := fixture.storedTask(t, task.ID)
	_, before := readHighlightSimCatalog(t, stored)
	assertHighlightSimSourcesRemoved(t, stored)
	if fixture.media.exportCount() != 1 {
		t.Fatalf("首次 raw 导出次数=%d", fixture.media.exportCount())
	}

	fixture.traditional.composeHook = nil
	if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
		t.Fatalf("raw 清理后的目录续跑失败: %v", err)
	}
	stored = fixture.storedTask(t, task.ID)
	_, after := readHighlightSimCatalog(t, stored)
	if !bytes.Equal(before, after) || fixture.media.exportCount() != 2 {
		t.Fatalf("续跑未按原目录重导出 raw: exports=%d", fixture.media.exportCount())
	}
	if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 1 {
		t.Fatalf("失败后续跑清单不完整: %+v", manifest)
	}
	assertHighlightSimSourcesRemoved(t, stored)
}

// 同名字幕命中时完全跳过中心转写(字幕不是模型推理),但评分仍必须经中心。
// 这条用例守护 subtitle_enabled 真的有效:它曾被冻结进快照却无任何读取方。
func TestHighlightTaskSimulationSubtitleSidecarSkipsCenterTranscribe(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
	task := fixture.createTask(t, 1)
	fixture.writeHighlightSimSidecar(t)
	if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
		t.Fatal(err)
	}
	if requests := fixture.centerRequests("highlight.transcribe"); len(requests) != 0 {
		t.Fatalf("字幕命中仍调用中心转写: %+v", requests)
	}
	if requests := fixture.centerRequests("highlight.score"); len(requests) == 0 {
		t.Fatal("字幕命中后评分未经中心")
	}
	stored := fixture.storedTask(t, task.ID)
	if stored.Status != store.TaskDone || stored.Done != 1 {
		t.Fatalf("字幕短路任务状态错误: %+v", stored)
	}
	if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 1 {
		t.Fatalf("字幕短路未出片: %+v", manifest)
	}
	assertHighlightSimSourcesRemoved(t, stored)
}
