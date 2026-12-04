package devapp

import (
	"bytes"
	"context"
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
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/modelcentertest"
)

// 全链仿真只替换四个外部边界:模型中心(HTTP 假中心)、媒体工具链、本地参数库
// 与传统合成。任务创建、冻结、会话、日志、目录、清单与完成状态都走生产代码路径。
// 开发版与用户版的差别只在授权判据(development.key 本地绑定)与参数来源
// (本地参数库 + 本地策略签发),中心执行契约逐字同构。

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
	serialize      bool
	holdTranscribe bool
	holdScore      bool
	// failTranscribe 让指定剧集的转写 job 以中心错误码终态失败,用于剧集级隔离。
	failTranscribe map[int]string
	stream         bool
	// clipMutator/modelMutator 供真实 ffmpeg 集成用例收窄裁剪与候选参数,
	// 仿真用例不传,保持默认档。
	clipMutator  func(*config.Config)
	modelMutator func(*localhighlight.Config)
}

type highlightSimFixture struct {
	server      *server
	center      *modelcentertest.Center
	verifier    *fakeHighlightVerifier
	media       *fakeHighlightTaskMedia
	audio       *fakeHighlightAudioPreparer
	analyzer    *fakeHighlightAudioAnalyzer
	traditional *fakeTraditionalRunner
	policyRef   domain.ExportPolicyRef
	srcDir      string

	clipMutator  func(*config.Config)
	modelMutator func(*localhighlight.Config)

	mu              sync.Mutex
	defaultScenario highlightSimScenario
	scenarios       map[int]highlightSimScenario
	serialize       bool
	holdTranscribe  bool
	holdScore       bool
	failTranscribe  map[int]string
	stream          bool
	scoreCond       *sync.Cond
	scoreTurn       int
	scoreOrder      []int
}

func (f *highlightSimFixture) scenarioFor(index int) highlightSimScenario {
	f.mu.Lock()
	defer f.mu.Unlock()
	if scenario, ok := f.scenarios[index]; ok {
		return scenario
	}
	return f.defaultScenario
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
		duration := 0.0
		if request.Body.Transcribe != nil {
			if code := f.failTranscribe[request.Body.Transcribe.EpisodeNumber]; code != "" {
				return modelcentertest.Response{Code: code}
			}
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

// seedHighlightSimModel 把批处理音频文本执行档固化进本机 config.json 的 highlight 域。
// plan.Run 对流式链返回 ErrAmbiguousStreamingExecution,完整管线模拟固定用 audio_text_v1。
func seedHighlightSimModel(t *testing.T, s *server, mutate func(*localhighlight.Config)) localhighlight.Config {
	t.Helper()
	cfg := localhighlight.DefaultConfig()
	cfg.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	cfg.AudioFeatureSchema = domain.AudioFeatureSchemaV1
	cfg.PromptVersion = domain.AudioTextPromptV1
	cfg.HighlightAnalysisCfg = localhighlight.LegacyAnalysisDefaults()
	cfg.Export = &localhighlight.ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 60, Default: 60}}
	if mutate != nil {
		mutate(&cfg)
	}
	saved, _, err := s.highlightManager().Save(context.Background(), cfg, "")
	if err != nil {
		t.Fatalf("保存高光执行档失败: %v", err)
	}
	return saved
}

// seedHighlightSimClipMode 在创建任务之前落裁剪模式,让冻结快照与实跑配置一致。
func seedHighlightSimClipMode(t *testing.T, s *server, mode string, mutate func(*config.Config)) {
	t.Helper()
	cfg := config.DefaultLocal()
	if existing, _, err := config.LoadLocalWithReport(s.cfgPath); err == nil {
		cfg = existing
	}
	cfg.Master.Cropping.Mode = mode
	cfg.Master.ShotAlignment.ShuffleAlignShot = false
	cfg.Master.BadFrameAvoidance.AvoidBadFrames = false
	cfg.Encoding.AutomaticEncoding.Enabled = false
	cfg.Encoding.GPUColorPipeline.Enabled = false
	cfg.Concurrency.AutomaticConcurrency.Enabled = false
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
	if mutate != nil {
		mutate(cfg)
	}
	if err := cfg.Save(s.cfgPath); err != nil {
		t.Fatal(err)
	}
}

func newHighlightSimFixture(t *testing.T, options highlightSimOptions) *highlightSimFixture {
	t.Helper()
	if options.duration == 0 {
		options.duration = 120
	}
	if options.boundaries == nil {
		options.boundaries = []float64{0, options.duration}
	}
	fixture := &highlightSimFixture{
		defaultScenario: options.defaultScenario, scenarios: options.scenarios,
		serialize: options.serialize, holdTranscribe: options.holdTranscribe, holdScore: options.holdScore,
		failTranscribe: options.failTranscribe, stream: options.stream,
		clipMutator: options.clipMutator, modelMutator: options.modelMutator,
	}
	fixture.scoreCond = sync.NewCond(&fixture.mu)
	fixture.center = modelcentertest.New(modelcentertest.Options{Handler: fixture.handle})
	t.Cleanup(fixture.center.Close)

	s := newHighlightTestServer(t)
	s.runs = map[int64]*taskRunState{}
	s.runner = ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
	s.runner.Source = "highlight-simulation"
	fixture.server = s
	grantLocalAuthForTest(t, s, s.dataRoot)
	seedHighlightSimModel(t, s, options.modelMutator)
	seedHighlightSimClipMode(t, s, "full", options.clipMutator)

	policy, recorder := getCenterExportPolicy(t, s)
	if recorder.Code != http.StatusOK {
		t.Fatalf("本地导出策略签发失败: %d %s", recorder.Code, recorder.Body.String())
	}
	fixture.policyRef = policy.PolicyRef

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
	fixture.verifier = &fakeHighlightVerifier{}
	// 创建期冻结与运行期校验读同一份本地参数库:音色漂移门禁比较的就是这两次读取,
	// 分别写死会让门禁恒假或恒真。
	s.centerTimbreReader = func(ctx context.Context, info json.RawMessage) (domain.CenterTimbreConfig, error) {
		core, _, err := fixture.verifier.Fetch(ctx, info)
		if err != nil {
			return domain.CenterTimbreConfig{}, err
		}
		defer func() { *core = config.CoreProfile{} }()
		return centerTimbreSelection(core.Dedup), nil
	}
	shared, err := integration.New(fixture.center.URL)
	if err != nil {
		t.Fatal(err)
	}
	s.modelCenterClient = shared

	fixture.media = newFakeHighlightTaskMedia()
	fixture.media.duration = options.duration
	fixture.media.boundaries = options.boundaries
	fixture.audio = &fakeHighlightAudioPreparer{}
	fixture.analyzer = &fakeHighlightAudioAnalyzer{}
	fixture.traditional = newFakeTraditionalRunner()
	s.highlightHooks = &highlightTaskHooks{
		newMedia: func(_, _ string, _ float64) highlightTaskMedia { return fixture.media },
		audio: func(_, _ string) (audio.AudioPreparer, audio.Analyzer) {
			if options.stream {
				return fixture.audio, &streamProjectionAnalyzer{analyzer: fixture.analyzer}
			}
			return fixture.audio, fixture.analyzer
		},
		runSources: fixture.traditional.run,
	}
	fixture.srcDir = filepath.Join(s.exeDir, "episodes")
	return fixture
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

func (f *highlightSimFixture) writeEpisode(t *testing.T, number int) string {
	t.Helper()
	if err := os.MkdirAll(f.srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.srcDir, fmt.Sprintf("第%d集.mp4", number))
	if err := os.WriteFile(path, []byte(highlightSimRawMediaMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeHighlightSimSidecar 落一份与假音频分析同栅格的同名字幕。默认夹具不写字幕,
// 以便全链仿真真的走中心转写;只有字幕短路用例才调用它。
func (f *highlightSimFixture) writeHighlightSimSidecar(t *testing.T, number int) {
	t.Helper()
	var subtitle strings.Builder
	for index, start := 1, 0.0; start+10 <= f.media.duration; index, start = index+1, start+10 {
		fmt.Fprintf(&subtitle, "%d\n%s --> %s\n第 %d 句%s。\n\n", index,
			highlightSimSRTTimestamp(start+0.5), highlightSimSRTTimestamp(start+9.5), index, highlightSimDialogueMarker)
	}
	path := filepath.Join(f.srcDir, fmt.Sprintf("第%d集.srt", number))
	if err := os.WriteFile(path, []byte(subtitle.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// createTask 走真实 POST /api/tasks 中心创建链:策略引用、能力门禁与 schema2 冻结
// 全部由生产代码完成,夹具只补素材与输出目录。
func (f *highlightSimFixture) createTask(t *testing.T, name, mode string, target int, episodes ...string) *store.Task {
	t.Helper()
	if len(episodes) == 0 {
		episodes = []string{f.writeEpisode(t, 1)}
	}
	seedHighlightSimClipMode(t, f.server, mode, f.clipMutator)
	body, err := json.Marshal(map[string]any{
		"task_mode": "highlight", "model_execution": "center", "name": name,
		"src_dir": f.srcDir, "episode_files": episodes, "target": target,
		"out_dir": filepath.Join(f.server.exeDir, "outputs", name), "export_policy_ref": f.policyRef,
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
	return f.storedTask(t, created.Task.ID)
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

func (f *highlightSimFixture) configForTask(t *testing.T, task *store.Task) *config.Config {
	t.Helper()
	cfg, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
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

func (f *highlightSimFixture) runTask(t *testing.T, task *store.Task) error {
	t.Helper()
	return f.startTask(task, f.configForTask(t, task), context.Background()).wait(t)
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
		t.Fatalf("自有 raw 素材目录残留: %v", err)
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

func readHighlightSimSummary(t *testing.T, task *store.Task, selected int) domain.AnalysisSummary {
	t.Helper()
	directory := task.OutDir
	if selected == 0 {
		directory = task.WorkDir
	}
	data, err := os.ReadFile(filepath.Join(directory, "analysis_summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var summary domain.AnalysisSummary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatal(err)
	}
	return summary
}

func assertHighlightSimPlannedTotal(t *testing.T, f *highlightSimFixture, task *store.Task, target, actual int) {
	t.Helper()
	stored := f.storedTask(t, task.ID)
	if stored.Target != target || stored.PlannedTotal == nil || *stored.PlannedTotal != actual {
		t.Fatalf("目标/实际计划 = %d/%v, want %d/%d", stored.Target, stored.PlannedTotal, target, actual)
	}
}

// assertHighlightSimMediaOnlyDomain 守护两条执行契约的互斥:中心任务交给传统合成的
// 高光域只允许媒体投影,不得携带执行身份、评分提供方或本机 whisper 路径。
func assertHighlightSimMediaOnlyDomain(t *testing.T, task *store.Task, calls []fakeTraditionalInvocation) {
	t.Helper()
	raw, err := config.CenterHighlightExecutionFromTask(task.ParamsJSON)
	if err != nil || raw == nil {
		t.Fatalf("中心执行快照缺失: %v", err)
	}
	frozen, err := localhighlight.DecodeFrozenCenterExecution(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range calls {
		var projection struct {
			Media config.CenterMediaProjection `json:"media"`
		}
		decoder := json.NewDecoder(bytes.NewReader(call.highlightDomain))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&projection); err != nil {
			t.Fatalf("传统合成收到非媒体投影的高光域: %s (%v)", call.highlightDomain, err)
		}
		if projection.Media.SubtitleEnabled != frozen.Media.SubtitleEnabled || projection.Media.SceneThreshold != frozen.Media.SceneThreshold {
			t.Fatalf("媒体投影与冻结快照不一致: %+v vs %+v", projection.Media, frozen.Media)
		}
	}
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

// assertHighlightSimScoreLogLines 要求每候选一行 info 日志:成功行带事件结论
// (达标或指标实际值与标准),失败行只带稳定失败码。
func assertHighlightSimScoreLogLines(t *testing.T, events []engine.Event, candidates int) {
	t.Helper()
	var lines []string
	scored := 0
	for _, event := range events {
		if event.Type != engine.EvLog || !strings.Contains(event.Msg, "评分 [") {
			continue
		}
		lines = append(lines, event.Msg)
		if strings.Contains(event.Msg, "失败（") {
			continue
		}
		if !strings.Contains(event.Msg, "事件") || !strings.Contains(event.Msg, "入选 ") {
			t.Fatalf("评分日志缺少事件结论: %q", event.Msg)
		}
		scored++
	}
	if len(lines) != candidates || scored == 0 {
		t.Fatalf("评分日志行数 = %d（含结论 %d）, want %d: %v", len(lines), scored, candidates, lines)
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

func TestHighlightSimFullChain(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
	task := fixture.createTask(t, "complete", "full", 2)
	run := fixture.startTask(task, fixture.configForTask(t, task), context.Background())
	if err := run.wait(t); err != nil {
		t.Fatal(err)
	}
	stored := fixture.storedTask(t, task.ID)
	if stored.Status != store.TaskDone || stored.Done != 2 || stored.Failed != 0 || stored.PlannedTotal == nil || *stored.PlannedTotal != 2 {
		t.Fatalf("完整任务状态错误: %+v", stored)
	}
	raw, err := config.CenterHighlightExecutionFromTask(stored.ParamsJSON)
	if err != nil || raw == nil {
		t.Fatalf("中心执行快照缺失: %v", err)
	}
	frozen, err := localhighlight.DecodeFrozenCenterExecution(raw)
	if err != nil || frozen.ModelExecution != "center" || frozen.ScoreRoute != "center" {
		t.Fatalf("中心执行快照未固定: %+v err=%v", frozen, err)
	}
	value, _ := readHighlightSimCatalog(t, stored)
	if len(value.Selected) != 2 || value.AnalysisSummary.ZeroOutput || value.AnalysisSummary.TargetShortfall != 0 {
		t.Fatalf("目录选择错误: %+v", value)
	}
	if value.Execution.ModelExecution != domain.ModelExecutionCenter || value.Execution.ScoreRoute != domain.ScoreRouteCenter || value.Execution.Center == nil {
		t.Fatalf("目录执行身份不是中心单值: %+v", value.Execution)
	}
	calls := fixture.traditional.snapshotCalls()
	if len(calls) != 1 || calls[0].sourceCount != 2 || !reflect.DeepEqual(calls[0].composed, []int{1, 2}) {
		t.Fatalf("传统生成调用错误: %+v", calls)
	}
	assertHighlightSimMediaOnlyDomain(t, stored, calls)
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
	// 音频文本链共享同一份每集 WAV,且不做任何视觉分析。
	if fixture.audio.callCount() != 1 || fixture.analyzer.callCount() != 1 || fixture.media.sheetCalls != 0 {
		t.Fatalf("共享音频/视觉调用错误: prepare=%d analyze=%d sheets=%d", fixture.audio.callCount(), fixture.analyzer.callCount(), fixture.media.sheetCalls)
	}
	if len(fixture.media.probes) == 0 || len(fixture.media.verifies) == 0 {
		t.Fatalf("媒体复查缺失: probes=%v verifies=%v", fixture.media.probes, fixture.media.verifies)
	}
	assertHighlightSimPlannedTotal(t, fixture, stored, 2, 2)
	assertHighlightSimSourcesRemoved(t, stored)
	assertHighlightSimSecurity(t, fixture, stored, run.snapshotEvents())
	assertHighlightSimSingleSummary(t, run.snapshotEvents(), engine.EvAllDone, "高光任务总结：处理成功 1 集，失败 0 集，成片 2/2 条")
	assertHighlightSimScoreLogLines(t, run.snapshotEvents(), value.AnalysisSummary.Candidates)
	requestsBefore := len(fixture.center.Requests())
	fixture.createStandardTask(t)
	if len(fixture.center.Requests()) != requestsBefore {
		t.Fatal("普通任务创建触发了中心模型调用")
	}
}

func TestHighlightSimPreservesCroppingModes(t *testing.T) {
	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
			task := fixture.createTask(t, "mode-"+mode, mode, 1)
			if err := fixture.runTask(t, task); err != nil {
				t.Fatal(err)
			}
			stored := fixture.storedTask(t, task.ID)
			calls := fixture.traditional.snapshotCalls()
			if len(calls) != 1 || calls[0].mode != mode || calls[0].sourceCount != 1 {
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
			assertHighlightSimSecurity(t, fixture, stored, nil)
		})
	}
}

func TestHighlightSimShortfallAndZeroOutput(t *testing.T) {
	// 中心链把有产出的目标缺口记为部分完成,零产出仍失败,两端同构;
	// 目录/清单仍须如实记录已出片数,不得用重复或未审核事件补足。
	t.Run("target_shortfall", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
		task := fixture.createTask(t, "shortfall", "full", 4)
		run := fixture.startTask(task, fixture.configForTask(t, task), context.Background())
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
		task := fixture.createTask(t, "duplicate", "full", 3)
		err := fixture.runTask(t, task)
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
		task := fixture.createTask(t, "zero", "full", 2)
		err := fixture.runTask(t, task)
		if err != nil {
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
			task := fixture.createTask(t, "guarantee-"+preset, "full", 2)
			err := fixture.runTask(t, task)
			if err != nil {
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
		})
	}
}

func TestHighlightSimCandidateLimitFromConfig(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		duration: 120, boundaries: []float64{0, 60, 120},
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle},
		modelMutator: func(cfg *localhighlight.Config) {
			cfg.Quality.MaxCandidatesPerEpisode = 1
		},
	})
	task := fixture.createTask(t, "candidate-limit", "full", 4)
	if err := fixture.runTask(t, task); err != nil {
		t.Fatalf("候选上限生效后的部分完成失败: %v", err)
	}
	stored := fixture.storedTask(t, task.ID)
	value, _ := readHighlightSimCatalog(t, stored)
	if value.AnalysisSummary.Candidates != 1 || len(value.Selected) != 1 || stored.Status != store.TaskPartial {
		t.Fatalf("每集候选上限未生效: summary=%+v selected=%d status=%s", value.AnalysisSummary, len(value.Selected), stored.Status)
	}
}

func TestHighlightSimDirectCutCandidateLimitUsesHighlightCap(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		duration: 120, boundaries: []float64{0, 60, 120},
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle},
		modelMutator: func(cfg *localhighlight.Config) {
			cfg.Quality.MinHighlightsPerEpisode = 0
			cfg.Quality.MaxHighlightsPerEpisode = 2
			cfg.Quality.MaxCandidatesPerEpisode = 1
			cfg.Quality.ScoringSelectionDisabled = true
		},
	})
	task := fixture.createTask(t, "direct-candidate-limit", "full", 4)
	if err := fixture.runTask(t, task); err != nil {
		t.Fatalf("快速直裁按每集高光上限召回失败: %v", err)
	}
	stored := fixture.storedTask(t, task.ID)
	value, _ := readHighlightSimCatalog(t, stored)
	if value.AnalysisSummary.Candidates != 2 || len(value.Selected) != 2 || stored.Status != store.TaskPartial {
		t.Fatalf("快速直裁误用服务器候选上限: summary=%+v selected=%d status=%s", value.AnalysisSummary, len(value.Selected), stored.Status)
	}
}

func TestHighlightSimModelFailureIsolation(t *testing.T) {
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
			task := fixture.createTask(t, "candidate-failure", "full", 1)
			if err := fixture.runTask(t, task); err != nil {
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
			if calls := fixture.traditional.snapshotCalls(); len(calls) != 1 || calls[0].sourceCount != 1 {
				t.Fatalf("未审核候选进入传统生成: %+v", calls)
			}
			assertHighlightSimSecurity(t, fixture, stored, nil)
		})
	}
}

// 剧集级失败隔离:第 1 集转写在中心终态失败,第 2 集必须照常出片。
func TestHighlightSimEpisodeFailureIsolation(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle},
		failTranscribe:  map[int]string{1: "center_whisper_failed"},
	})
	first := fixture.writeEpisode(t, 1)
	second := fixture.writeEpisode(t, 2)
	task := fixture.createTask(t, "episode-failure", "full", 1, first, second)
	run := fixture.startTask(task, fixture.configForTask(t, task), context.Background())
	if err := run.wait(t); err != nil {
		t.Fatal(err)
	}
	stored := fixture.storedTask(t, task.ID)
	manifest := readHighlightSimManifest(t, stored)
	if len(manifest.Highlights) != 1 || manifest.Highlights[0].EpisodeNumber != 2 {
		t.Fatalf("剧集失败未隔离: %+v", manifest)
	}
	summary := readHighlightSimSummary(t, stored, 1)
	if summary.EpisodeFailures != 1 || summary.ProcessedEpisodes != 1 || summary.SelectedEvents != 1 {
		t.Fatalf("剧集失败诊断错误: %+v", summary)
	}
	if transcribes := fixture.centerRequests("highlight.transcribe"); len(transcribes) != 2 {
		t.Fatalf("中心转写次数错误: %+v", transcribes)
	}
	for _, request := range fixture.centerRequests("highlight.score") {
		if request.Body.Score == nil || request.Body.Score.EpisodeNumber != 2 {
			t.Fatalf("失败剧集仍领取评分: %+v", request.Body.Score)
		}
	}
	assertHighlightSimSourcesRemoved(t, stored)
	assertHighlightSimSecurity(t, fixture, stored, run.snapshotEvents())
}

func TestHighlightSimConsecutiveNativeFailuresStopBackend(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{
		defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}, stream: true,
		modelMutator: func(cfg *localhighlight.Config) {
			cfg.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
			cfg.HighlightAnalysisCfg = localhighlight.StreamAnalysisDefaults()
			cfg.ModelExecution = string(domain.ModelExecutionCenter)
			cfg.ScoreRoute = string(domain.ScoreRouteCenter)
		},
		failTranscribe: map[int]string{
			1: "center_result_invalid/model_load", 2: "center_result_invalid/model_load", 3: "center_result_invalid/model_load",
		},
	})
	first := fixture.writeEpisode(t, 1)
	second := fixture.writeEpisode(t, 2)
	third := fixture.writeEpisode(t, 3)
	task := fixture.createTask(t, "consecutive-native-failures", "full", 4, first, second, third)
	run := fixture.startTask(task, fixture.configForTask(t, task), context.Background())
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
				t.Fatalf("开发版可见日志缺少 %q: %s", message, joined)
			}
		}
	}
}

func TestHighlightSimGlobalAuthorizationFailures(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		check error
		fetch error
	}{
		{name: "local_auth_check", check: errors.New("本地授权失败")},
		{name: "params_fetch", fetch: errors.New("本地参数库读取失败")},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{})
			task := fixture.createTask(t, "auth-"+testCase.name, "full", 1)
			// 授权/参数故障注入在冻结之后:创建期也要读本地参数库取音色选择,
			// 提前注入会把运行期门禁用例变成创建期失败用例。
			fixture.verifier.checkErr = testCase.check
			fixture.verifier.fetchErr = testCase.fetch
			if err := fixture.runTask(t, task); err == nil {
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

	// 开发版特有:冻结后本地音色选择漂移必须 fail-closed,不得按新选择重新冻结。
	t.Run("timbre_selection_changed", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{})
		task := fixture.createTask(t, "timbre-drift", "full", 1)
		fixture.verifier.timbre = &config.DedupCfg{
			AudioTimbre:    config.AudioTimbreCfg{Enabled: true},
			StemSeparation: config.StemSeparationCfg{Enabled: true},
		}
		err := fixture.runTask(t, task)
		if err == nil || !strings.Contains(err.Error(), "center_timbre_configuration_changed") {
			t.Fatalf("音色选择漂移未 fail-closed: %v", err)
		}
		stored := fixture.storedTask(t, task.ID)
		if len(fixture.center.Requests()) != 0 || len(fixture.traditional.snapshotCalls()) != 0 {
			t.Fatalf("音色漂移后仍执行推理: %+v", fixture.center.Requests())
		}
		if _, err := os.Stat(filepath.Join(stored.WorkDir, "highlight_catalog.json")); !os.IsNotExist(err) {
			t.Fatal("音色漂移仍写入目录")
		}
	})
}

func TestHighlightSimResumeKeepsFrozenIdentity(t *testing.T) {
	t.Run("after_catalog_zero_scoring", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
		task := fixture.createTask(t, "resume", "window", 1)
		if err := fixture.runTask(t, task); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		_, before := readHighlightSimCatalog(t, stored)
		frozenBefore, err := config.CenterHighlightExecutionFromTask(stored.ParamsJSON)
		if err != nil || frozenBefore == nil {
			t.Fatalf("冻结快照缺失: %v", err)
		}
		requestsBefore := len(fixture.center.Requests())
		// 轮换本机高光执行档不得影响已冻结任务:续跑只读目录,不重新冻结、不重新评分。
		rotated := localhighlight.DefaultConfig()
		rotated.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
		rotated.HighlightAnalysisCfg = localhighlight.LegacyAnalysisDefaults()
		rotated.HighlightAnalysisCfg.Quality.MinHighlightScore = 0.99
		rotated.Export = &localhighlight.ExportConfig{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 30, Default: 30}}
		if _, _, err := fixture.server.highlightManager().Save(context.Background(), rotated, ""); err != nil {
			t.Fatal(err)
		}
		if err := fixture.runTask(t, stored); err != nil {
			t.Fatal(err)
		}
		stored = fixture.storedTask(t, task.ID)
		_, after := readHighlightSimCatalog(t, stored)
		frozenAfter, err := config.CenterHighlightExecutionFromTask(stored.ParamsJSON)
		if err != nil || !reflect.DeepEqual(frozenBefore, frozenAfter) {
			t.Fatalf("续跑改写了冻结身份: %+v -> %+v err=%v", frozenBefore, frozenAfter, err)
		}
		if !bytes.Equal(before, after) || len(fixture.center.Requests()) != requestsBefore {
			t.Fatal("目录后续跑重新评分或改写目录")
		}
		calls := fixture.traditional.snapshotCalls()
		if len(calls) != 2 || calls[0].sourceCount != 1 || calls[1].sourceCount != 1 {
			t.Fatalf("续跑版本映射变化: %+v", calls)
		}
		if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 1 {
			t.Fatalf("幂等续跑复制了清单: %+v", manifest)
		}
	})

	t.Run("before_catalog_keeps_frozen_snapshot", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{holdTranscribe: true})
		task := fixture.createTask(t, "cancel-before-catalog", "full", 1)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task), ctx)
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
		if err := fixture.runTask(t, stored); err != nil {
			t.Fatal(err)
		}
		after, err := config.CenterHighlightExecutionFromTask(fixture.storedTask(t, task.ID).ParamsJSON)
		if err != nil || !reflect.DeepEqual(frozen, after) {
			t.Fatalf("续跑改写了冻结身份: %+v -> %+v err=%v", frozen, after, err)
		}
	})

	t.Run("interrupt_after_raw_reexports_on_resume", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
		task := fixture.createTask(t, "interrupt", "window", 1)
		fixture.traditional.interruptAfterPrepare = true
		err := fixture.runTask(t, task)
		if err == nil || !strings.Contains(err.Error(), "raw 后模拟中断") {
			t.Fatalf("raw 后中断错误不符合预期: %v", err)
		}
		stored := fixture.storedTask(t, task.ID)
		if fixture.media.exportCount() != 1 {
			t.Fatalf("中断前 raw 导出次数=%d", fixture.media.exportCount())
		}
		assertHighlightSimSourcesRemoved(t, stored)
		_, before := readHighlightSimCatalog(t, stored)
		requestsBefore := len(fixture.center.Requests())
		if err := fixture.runTask(t, stored); err != nil {
			t.Fatal(err)
		}
		stored = fixture.storedTask(t, task.ID)
		_, after := readHighlightSimCatalog(t, stored)
		if !bytes.Equal(before, after) || len(fixture.center.Requests()) != requestsBefore {
			t.Fatal("中断续跑重新评分或改写目录")
		}
		if fixture.media.exportCount() != 2 {
			t.Fatalf("缺失的 raw 未按固定区间重导出: %d", fixture.media.exportCount())
		}
		assertHighlightSimSourcesRemoved(t, stored)
		if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 1 {
			t.Fatalf("中断续跑清单不完整: %+v", manifest)
		}
	})

	t.Run("corrupt_catalog_rejected_without_rescoring", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
		task := fixture.createTask(t, "corrupt", "full", 1)
		if err := fixture.runTask(t, task); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		requestsBefore := len(fixture.center.Requests())
		catalogPath := filepath.Join(stored.WorkDir, "highlight_catalog.json")
		if err := os.WriteFile(catalogPath, []byte("{broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := fixture.runTask(t, stored)
		if err == nil || !strings.Contains(err.Error(), catalog.ErrInvalid.Error()) {
			t.Fatalf("损坏目录错误不符合预期: %v", err)
		}
		if len(fixture.center.Requests()) != requestsBefore {
			t.Fatal("损坏目录触发了替代评分")
		}
	})
}

// 中心固定 4 个候选 worker,配置不再决定并发。这里守护的是 surviving 性质:
// 完成顺序不得改变永久记录。用假中心串行/乱序两种完成 profile 做对照。
func TestHighlightSimCompletionOrderEquivalent(t *testing.T) {
	type result struct {
		selected []catalog.Selected
		manifest []finalize.Highlight
		events   []engine.Event
	}
	runProfile := func(t *testing.T, serialize bool) (result, []int) {
		delays := map[int]time.Duration{0: 300 * time.Millisecond, 1: 200 * time.Millisecond, 2: 50 * time.Millisecond}
		scenarios := map[int]highlightSimScenario{}
		for index, delay := range delays {
			scenarios[index] = highlightSimScenario{preset: highlightSimPresetSingle, delay: delay}
		}
		fixture := newHighlightSimFixture(t, highlightSimOptions{
			duration: 180, boundaries: []float64{0, 60, 120, 180}, scenarios: scenarios, serialize: serialize,
		})
		task := fixture.createTask(t, fmt.Sprintf("order-%v", serialize), "shuffle", 3)
		run := fixture.startTask(task, fixture.configForTask(t, task), context.Background())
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

	sequential, sequentialOrder := runProfile(t, true)
	concurrent, concurrentOrder := runProfile(t, false)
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

func TestHighlightSimCancellation(t *testing.T) {
	t.Run("scoring_stops_new_candidates", func(t *testing.T) {
		// 中心固定 4 个候选 worker:5 个候选里恰好 4 个在取消前已在途,
		// 第 5 个必须留在队列里,取消后不得再被领取。
		fixture := newHighlightSimFixture(t, highlightSimOptions{
			duration: 300, boundaries: []float64{0, 60, 120, 180, 240, 300}, holdScore: true,
			modelMutator: func(cfg *localhighlight.Config) {
				cfg.Quality.CandidateWorkers = 4
			},
		})
		task := fixture.createTask(t, "cancel-scoring", "full", 2)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task), ctx)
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
		assertHighlightSimSourcesRemoved(t, stored)
		fixture.setHoldScore(false)
		if err := fixture.runTask(t, stored); err != nil {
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
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
		started := make(chan struct{})
		fixture.traditional.composeStarted = started
		fixture.traditional.composeHook = func(ctx context.Context, _ int) error {
			<-ctx.Done()
			return ctx.Err()
		}
		task := fixture.createTask(t, "cancel-compose", "full", 2)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task), ctx)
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
		if stored.Status != store.TaskStopped || len(calls) != 1 || !reflect.DeepEqual(calls[0].composed, []int{1}) {
			t.Fatalf("传统生成取消后领取新版本: task=%+v calls=%+v", stored, calls)
		}
		assertHighlightSimSourcesRemoved(t, stored)
		requestsBefore := len(fixture.center.Requests())
		fixture.traditional.composeHook = nil
		if err := fixture.runTask(t, stored); err != nil {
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

// 传统合成/raw 导出/最终复查三类故障都必须逐版本隔离:失败版本不留成片,
// 其余版本照常出片,目录与计划数如实记录。
func TestHighlightSimOutputFailureIsolation(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		setup func(*highlightSimFixture, *store.Task)
	}{
		{name: "raw_export", setup: func(f *highlightSimFixture, _ *store.Task) {
			f.media.exportFailSubstring = "0001.mp4"
		}},
		{name: "traditional_compose", setup: func(f *highlightSimFixture, _ *store.Task) {
			f.traditional.failSeq = 1
		}},
		{name: "final_probe", setup: func(f *highlightSimFixture, task *store.Task) {
			output := filepath.Join(task.OutDir, fmt.Sprintf("highlight-%d-001.mp4", task.ID))
			f.media.probeErrors[output] = errors.New("最终媒体复查模拟失败")
		}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
			first := fixture.writeEpisode(t, 1)
			second := fixture.writeEpisode(t, 2)
			task := fixture.createTask(t, "output-"+testCase.name, "full", 2, first, second)
			testCase.setup(fixture, task)
			run := fixture.startTask(task, fixture.configForTask(t, task), context.Background())
			err := run.wait(t)
			if err != nil {
				t.Fatalf("有真实产出的单版本失败不应失败整任务: %v", err)
			}
			stored := fixture.storedTask(t, task.ID)
			if stored.Status != store.TaskPartial {
				t.Fatalf("单版本失败未按部分完成收口: %+v", stored)
			}
			assertHighlightSimSourcesRemoved(t, stored)
			manifest := readHighlightSimManifest(t, stored)
			if len(manifest.Highlights) != 1 || manifest.Highlights[0].Seq != 2 {
				t.Fatalf("单版本失败污染了清单: %+v", manifest)
			}
			if len(fixture.traditional.failed) != 1 || !strings.HasSuffix(fixture.traditional.failed[0], "/1") ||
				len(fixture.traditional.completed) != 1 || !strings.HasSuffix(fixture.traditional.completed[0], "/2") {
				t.Fatalf("失败隔离: failed=%v completed=%v", fixture.traditional.failed, fixture.traditional.completed)
			}
			failedOutput := filepath.Join(stored.OutDir, fmt.Sprintf("highlight-%d-001.mp4", stored.ID))
			if _, err := os.Stat(failedOutput); !os.IsNotExist(err) {
				t.Fatalf("失败的最终成片残留: %v", err)
			}
			foundDiagnostic, foundPartial := false, false
			for _, event := range run.snapshotEvents() {
				if strings.Contains(event.Msg, "失败") {
					foundDiagnostic = true
				}
				if event.Type == engine.EvPartialDone {
					foundPartial = true
				}
			}
			if !foundDiagnostic || !foundPartial {
				t.Fatalf("传统失败诊断或部分完成事件缺失: diagnostic=%t partial=%t", foundDiagnostic, foundPartial)
			}
			assertHighlightSimPlannedTotal(t, fixture, stored, 2, 2)
			assertHighlightSimSecurity(t, fixture, stored, run.snapshotEvents())
		})
	}
}

func TestHighlightSimFailedComposeCleansRawAndResumeReexports(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
	fixture.traditional.composeHook = func(context.Context, int) error {
		return errors.New("注入传统生成失败")
	}
	task := fixture.createTask(t, "compose-failure", "full", 1)
	err := fixture.runTask(t, task)
	if err == nil || !strings.Contains(err.Error(), "注入传统生成失败") {
		t.Fatalf("传统生成故障未按预期返回: %v", err)
	}
	stored := fixture.storedTask(t, task.ID)
	_, before := readHighlightSimCatalog(t, stored)
	assertHighlightSimSourcesRemoved(t, stored)
	if fixture.media.exportCount() != 1 {
		t.Fatalf("首次 raw 导出次数=%d", fixture.media.exportCount())
	}
	fixture.traditional.composeHook = nil
	if err := fixture.runTask(t, stored); err != nil {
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
func TestHighlightSimSubtitleSidecarSkipsCenterTranscribe(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: highlightSimScenario{preset: highlightSimPresetSingle}})
	task := fixture.createTask(t, "sidecar", "full", 1)
	fixture.writeHighlightSimSidecar(t, 1)
	if err := fixture.runTask(t, task); err != nil {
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
