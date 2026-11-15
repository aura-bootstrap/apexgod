package devapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/finalize"
	highlightmedia "fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/scoring/scoringtest"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
)

type switchableHighlightMock struct {
	mu       sync.RWMutex
	current  *scoringtest.Server
	history  []*scoringtest.Server
	server   *httptest.Server
	requests chan struct{}
}

func newSwitchableHighlightMock(t *testing.T, options scoringtest.Options) *switchableHighlightMock {
	t.Helper()
	mock := &switchableHighlightMock{requests: make(chan struct{}, 128)}
	mock.current = scoringtest.New(options)
	mock.history = []*scoringtest.Server{mock.current}
	mock.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/chat/completions") {
			select {
			case mock.requests <- struct{}{}:
			default:
			}
		}
		mock.mu.RLock()
		current := mock.current
		mock.mu.RUnlock()
		current.ServeHTTP(writer, request)
	}))
	t.Cleanup(mock.server.Close)
	return mock
}

func (m *switchableHighlightMock) URL() string { return m.server.URL }

func (m *switchableHighlightMock) set(options scoringtest.Options) {
	next := scoringtest.New(options)
	m.mu.Lock()
	m.current = next
	m.history = append(m.history, next)
	m.mu.Unlock()
}

func (m *switchableHighlightMock) records() []scoringtest.RequestRecord {
	m.mu.RLock()
	history := append([]*scoringtest.Server(nil), m.history...)
	m.mu.RUnlock()
	var records []scoringtest.RequestRecord
	for _, current := range history {
		records = append(records, current.Records()...)
	}
	return records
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

func (m *fakeHighlightTaskMedia) exportCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.exports)
}

type fakeTraditionalInvocation struct {
	batch          string
	mode           string
	sourceCount    int
	configVersion  int64
	secretRevision string
}

type fakeTraditionalRunner struct {
	mu                    sync.Mutex
	invocations           []fakeTraditionalInvocation
	completed             []string
	failed                []string
	done                  map[string]bool
	failSeq               int
	interruptAfterPrepare bool
}

func newFakeTraditionalRunner() *fakeTraditionalRunner {
	return &fakeTraditionalRunner{done: map[string]bool{}}
}

func (r *fakeTraditionalRunner) run(ctx context.Context, cfg *config.Config, _ *ffmpeg.Runner, _, batch string, _ engine.Verifier, _ json.RawMessage, events chan<- engine.Event, sources []engine.SourceVersion, options engine.SourceOptions) error {
	r.mu.Lock()
	version, revision := int64(0), ""
	if len(cfg.Highlight) > 0 {
		var exec struct {
			Version        int64  `json:"version"`
			SecretRevision string `json:"secret_revision"`
		}
		if json.Unmarshal(cfg.Highlight, &exec) == nil {
			version, revision = exec.Version, exec.SecretRevision
		}
	}
	r.invocations = append(r.invocations, fakeTraditionalInvocation{
		batch: batch, mode: cfg.Clip.Cropping.Mode, sourceCount: len(sources),
		configVersion: version, secretRevision: revision,
	})
	r.mu.Unlock()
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
		r.mu.Unlock()
		if interrupt {
			return errors.New("传统生成在 raw 后模拟中断")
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
		r.mu.Lock()
		r.done[key] = true
		r.completed = append(r.completed, key)
		r.mu.Unlock()
		events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Pct: 1, Msg: "成功"}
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

type fakeHighlightAudioPreparer struct {
	mu       sync.Mutex
	requests []audio.AudioPrepareRequest
}

func (p *fakeHighlightAudioPreparer) Prepare(_ context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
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
	return audio.AudioAnalysis{
		EpisodeNumber: prepared.EpisodeNumber, DurationSec: prepared.DurationSec,
		VAD:      domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Coverage: audio.AnalysisCoverage{StartSec: 0, EndSec: prepared.DurationSec, Complete: true},
		Speech:   []domain.AudioInterval{{StartSec: 0, EndSec: prepared.DurationSec}},
		Silence:  []domain.AudioInterval{}, Pauses: []domain.AudioInterval{}, Overlaps: []domain.OverlapInterval{},
		SoundEvents: []domain.SoundEvent{}, Frames: frames,
	}, nil
}

type highlightTaskSimulation struct {
	server       *server
	mock         *switchableHighlightMock
	media        *fakeHighlightTaskMedia
	audio        *fakeHighlightAudioPreparer
	analyzer     *fakeHighlightAudioAnalyzer
	traditional  *fakeTraditionalRunner
	legacyConfig *localhighlight.Config
	responses    []string
	keys         []string
}

func newHighlightTaskSimulation(t *testing.T, options scoringtest.Options) *highlightTaskSimulation {
	t.Helper()
	s := newHighlightTestServer(t)
	s.runner = ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
	s.runner.Source = "local-simulation"
	media := newFakeHighlightTaskMedia()
	audioPreparer := &fakeHighlightAudioPreparer{}
	audioAnalyzer := &fakeHighlightAudioAnalyzer{}
	traditional := newFakeTraditionalRunner()
	s.highlightHooks = &highlightTaskHooks{
		newMedia: func(_, _ string, _ float64) highlightTaskMedia { return media },
		audio: func(_, _ string) (audio.AudioPreparer, audio.Analyzer) {
			return audioPreparer, audioAnalyzer
		},
		runSources: traditional.run,
	}
	if options.APIKey == "" {
		options.APIKey = scoringtest.TestAPIKey
	}
	return &highlightTaskSimulation{
		server: s, mock: newSwitchableHighlightMock(t, options), media: media,
		audio: audioPreparer, analyzer: audioAnalyzer, traditional: traditional,
	}
}

func (s *highlightTaskSimulation) saveConfig(t *testing.T, provider, model, key string, vision bool) localhighlight.Config {
	t.Helper()
	return s.saveConfigWith(t, provider, model, key, vision, nil)
}

// historicalLegacyAnalysis 钉住升级前的 legacy 候选分析值。模拟用例覆盖实施
// 前的完整 legacy 快照，公开身份须与升级前逐字一致，不随当前默认值对齐管理
// 版而漂移（新默认值由 dev/highlight 单元测试覆盖）。
func historicalLegacyAnalysis() localhighlight.AnalysisConfig {
	return localhighlight.AnalysisConfig{
		MinHighlightScore: 0.70, MinCompletenessScore: 0.80,
		CandidateMinSec: 20, CandidateTargetSec: 60, CandidateMaxSec: 120,
		LongShotStepSec: 30, MinCandidateStartGapSec: 20,
		StatementPauseSec: 0.6, MaxContextExpansionSec: 8,
		MaxEventDurationSec: 136, MaxLeadSec: 0.12, MaxTrailSec: 0.20,
		MinMeanWordProbability: 0.5, MinBoundaryWordProbability: 0.35,
		DuplicateOverlapRatio: 0.5, MinHighlightsPerEpisode: 1, MaxHighlightsPerEpisode: 3, CandidateWorkers: 2,
	}
}

func (s *highlightTaskSimulation) saveConfigWith(t *testing.T, provider, model, key string, vision bool, mutate func(*localhighlight.Config)) localhighlight.Config {
	t.Helper()
	existing, _, err := s.server.highlightManager().Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cfg := localhighlight.DefaultConfig()
	cfg.Version = existing.Version + 1
	cfg.AnalysisChain = ""
	cfg.AudioFeatureSchema = ""
	cfg.PromptVersion = ""
	cfg.ModelExecution = ""
	cfg.ScoreRoute = ""
	// legacy/批处理模拟不得携带流式默认值，保持与升级前完全一致的公开身份。
	cfg.Analysis = historicalLegacyAnalysis()
	cfg.Scoring.Provider = provider
	cfg.Scoring.Model = model
	cfg.Scoring.VisionEnabled = vision
	cfg.Scoring.BaseURL = s.mock.URL() + "/api/v3"
	if provider == localhighlight.ProviderDeepSeek {
		cfg.Scoring.BaseURL = s.mock.URL() + "/v1"
	}
	cfg.Analysis.CandidateWorkers = 1
	if mutate != nil {
		mutate(&cfg)
	}
	revision, err := localhighlight.NewSecretRevision()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.server.highlightSecrets.Put(context.Background(), revision, []byte(key)); err != nil {
		t.Fatal(err)
	}
	cfg.SecretRevision = revision
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	// 这些用例覆盖实施前的完整 legacy 快照，不能经过新任务保存门禁。
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	seedHighlightConfigJSON(t, s.server, body)
	s.legacyConfig = &cfg
	s.keys = append(s.keys, key)
	get := httptest.NewRecorder()
	s.server.routes().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/highlight-config", nil))
	s.responses = append(s.responses, get.Body.String())
	if get.Code != http.StatusOK || strings.Contains(get.Body.String(), key) {
		t.Fatalf("highlight config GET leaked key: %d %s", get.Code, get.Body.String())
	}
	var saved highlightConfigEnvelope
	if err := json.Unmarshal(get.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.APIKeySet || saved.APIKey != "" || saved.Config.Version < 1 || saved.Config.SecretRevision == "" {
		t.Fatalf("unsafe saved config: %+v", saved)
	}
	return saved.Config
}

func writeHighlightEpisode(t *testing.T, directory string, number int) string {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, fmt.Sprintf("第%d集.mp4", number))
	if err := os.WriteFile(path, []byte(fmt.Sprintf("episode-%d", number)), 0o600); err != nil {
		t.Fatal(err)
	}
	sidecar := "1\n00:00:02,000 --> 00:00:08,000\n第一句。\n\n2\n00:00:12,000 --> 00:00:18,000\n第二句。\n"
	if err := os.WriteFile(strings.TrimSuffix(path, ".mp4")+".srt", []byte(sidecar), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (s *highlightTaskSimulation) createTask(t *testing.T, name, mode string, target int, episodes ...string) *store.Task {
	t.Helper()
	return s.createTaskWith(t, name, mode, target, nil, episodes...)
}

func (s *highlightTaskSimulation) createTaskWith(t *testing.T, name, mode string, target int, mutate func(*config.Config), episodes ...string) *store.Task {
	t.Helper()
	cfg := config.Default()
	cfg.Clip.Cropping.Mode = mode
	cfg.Clip.ShuffleAlignShot = false
	cfg.Clip.AvoidBadFrames = false
	cfg.Encoding.AutomaticEncoding.Enabled = false
	cfg.Encoding.Encoder.Codec = "libx264"
	cfg.Encoding.GPUColorPipeline.Enabled = false
	cfg.Concurrency.AutomaticConcurrency.Enabled = false
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
	if mutate != nil {
		mutate(cfg)
	}
	// config.json 现承载 highlight 域;搭建七域全局配置时保留已登记的高光配置,
	// 否则后续 saveConfig 读到的版本会被清零(配置轮换断言依赖它存活)。
	if existing, _, loadErr := config.LoadLocalWithReport(s.server.cfgPath); loadErr == nil {
		cfg.Highlight = existing.Highlight
	}
	if err := cfg.Save(s.server.cfgPath); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(s.server.exeDir, "outputs", name)
	if s.legacyConfig == nil {
		t.Fatal("legacy simulation requires a fixed pre-feature highlight config")
	}
	cfg.Project = name
	cfg.SrcDir = filepath.Dir(episodes[0])
	cfg.EpisodeFiles = episodes
	cfg.MasterFile = ""
	cfg.OutDir = outDir
	cfg.OutName = config.OutNameFromProject(name)
	cfg.VersionsPerProcess = target
	execution := *s.legacyConfig
	executionRaw, err := json.Marshal(execution)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Highlight = executionRaw
	if errs := cfg.Validate(); len(errs) > 0 {
		t.Fatalf("legacy snapshot config: %v", errs)
	}
	snapshot, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	filesJSON, err := json.Marshal(episodes)
	if err != nil {
		t.Fatal(err)
	}
	task := &store.Task{
		Name: name, SrcDir: cfg.SrcDir, EpisodeRegex: cfg.EpisodeRegex, EpisodeFiles: string(filesJSON),
		OutDir: outDir, OutName: cfg.OutName, ParamsJSON: string(snapshot), Target: target,
		Band: cfg.Overlay.TopBand.Enabled || cfg.Overlay.BottomBand.Enabled, Mode: store.TaskModeHighlight,
	}
	if version, versionErr := s.server.taskDB.LatestConfigVersion(); versionErr == nil {
		task.ParamVersion = version
	}
	id, err := s.server.taskDB.CreateTask(task)
	if err != nil {
		t.Fatal(err)
	}
	task.ID = id
	task.WorkDir = filepath.Join(s.server.taskRoot(), fmt.Sprint(id))
	if err := os.MkdirAll(task.WorkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.server.taskDB.UpdateWorkDir(id, task.WorkDir); err != nil {
		t.Fatal(err)
	}
	if task.Mode != store.TaskModeHighlight || task.Target != target || task.WorkDir == "" {
		t.Fatalf("created task: %+v", task)
	}
	for _, key := range s.keys {
		if strings.Contains(task.ParamsJSON, key) {
			t.Fatalf("task snapshot leaked key: %s", task.ParamsJSON)
		}
	}
	return task
}

func (s *highlightTaskSimulation) run(ctx context.Context, task *store.Task) ([]engine.Event, error) {
	cfg, err := cfgFromTask(task)
	if err != nil {
		return nil, err
	}
	events := make(chan engine.Event, 4096)
	runErr := s.server.runHighlightTask(ctx, task, cfg, nil, nil, events)
	close(events)
	var collected []engine.Event
	for event := range events {
		collected = append(collected, event)
	}
	return collected, runErr
}

func assertHighlightSourcesRemoved(t *testing.T, task *store.Task) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(task.WorkDir, "highlight_sources")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned raw source directory remains: %v", err)
	}
}

func readHighlightCatalog(t *testing.T, task *store.Task) catalog.Catalog {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(task.WorkDir, "highlight_catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var value catalog.Catalog
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func readHighlightManifest(t *testing.T, task *store.Task) finalize.Manifest {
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

func readHighlightSummary(t *testing.T, task *store.Task, selected int) domain.AnalysisSummary {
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

func assertActualPlan(t *testing.T, s *highlightTaskSimulation, task *store.Task, target, actual int) {
	t.Helper()
	stored, err := s.server.taskDB.GetTask(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Target != target || stored.ActualPlanTotal == nil || *stored.ActualPlanTotal != actual {
		t.Fatalf("target/actual = %d/%v, want %d/%d", stored.Target, stored.ActualPlanTotal, target, actual)
	}
}

func assertNoHighlightSecrets(t *testing.T, s *highlightTaskSimulation) {
	t.Helper()
	for _, response := range s.responses {
		for _, key := range s.keys {
			if strings.Contains(response, key) {
				t.Fatalf("HTTP response leaked key %q", key)
			}
		}
	}
	err := filepath.WalkDir(s.server.exeDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		for _, key := range s.keys {
			if strings.Contains(string(data), key) {
				t.Errorf("%s leaked key %q", path, key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range s.mock.records() {
		encoded, _ := json.Marshal(record)
		for _, key := range s.keys {
			if strings.Contains(string(encoded), key) {
				t.Fatalf("mock request record leaked key: %s", encoded)
			}
		}
	}
}

func TestHighlightTaskCompleteLocalSimulationModesAndProtocols(t *testing.T) {
	providers := []struct {
		name    string
		model   string
		vision  bool
		message string
	}{
		{name: localhighlight.ProviderVolcano, model: "ep-local-vision", vision: true, message: "vision"},
		{name: localhighlight.ProviderDeepSeek, model: "deepseek-chat", vision: false, message: "text"},
	}
	for _, provider := range providers {
		for _, mode := range []string{"full", "window", "shuffle"} {
			t.Run(provider.name+"_"+mode, func(t *testing.T) {
				key := "sk-local-" + provider.name + "-" + mode
				sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
				saved := sim.saveConfig(t, provider.name, provider.model, key, provider.vision)
				episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
				task := sim.createTask(t, "complete", mode, 3, episode)
				_, err := sim.run(context.Background(), task)
				if err != nil {
					t.Fatal(err)
				}
				catalogValue := readHighlightCatalog(t, task)
				if len(catalogValue.Selected) != 1 || catalogValue.Selected[0].Seq != 1 || catalogValue.Execution.DevelopmentConfigVersion != saved.Version || catalogValue.Execution.SecretRevision != saved.SecretRevision {
					t.Fatalf("catalog execution/selection: %+v", catalogValue)
				}
				manifest := readHighlightManifest(t, task)
				if len(manifest.Highlights) != 1 || manifest.Highlights[0].Seq != 1 || manifest.Highlights[0].EpisodeNumber != 1 {
					t.Fatalf("manifest: %+v", manifest)
				}
				output := filepath.Join(task.OutDir, filepath.FromSlash(manifest.Highlights[0].Path))
				if info, err := os.Stat(output); err != nil || info.Size() == 0 {
					t.Fatalf("manifest output unavailable: %v", err)
				}
				assertHighlightSourcesRemoved(t, task)
				assertActualPlan(t, sim, task, 3, 1)
				summary := readHighlightSummary(t, task, 1)
				if summary.TargetShortfall != 2 || summary.ZeroOutput {
					t.Fatalf("target shortfall summary: %+v", summary)
				}
				records := sim.mock.records()
				if len(records) != 1 || records[0].Model != provider.model || records[0].MessageType != provider.message {
					t.Fatalf("local scoring records: %+v", records)
				}
				if sim.traditional.invocationCount() != 1 {
					t.Fatalf("traditional invocations=%d", sim.traditional.invocationCount())
				}
				invocation := sim.traditional.invocations[0]
				if invocation.mode != mode || invocation.sourceCount != 1 || invocation.configVersion != saved.Version || invocation.secretRevision != saved.SecretRevision {
					t.Fatalf("traditional snapshot/source mapping: %+v", invocation)
				}
				if len(sim.media.probes) != 1 || len(sim.media.verifies) == 0 {
					t.Fatalf("media verification missing: probes=%v verifies=%v", sim.media.probes, sim.media.verifies)
				}
				assertNoHighlightSecrets(t, sim)
			})
		}
	}
}

func TestHighlightAudioTextTaskSharesPreparedAudioAndSkipsVisualAnalysis(t *testing.T) {
	sim := newHighlightTaskSimulation(t, scoringtest.Options{Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	sim.saveConfigWith(t, localhighlight.ProviderLocal, "local-audio-text", scoringtest.TestAPIKey, false, func(cfg *localhighlight.Config) {
		cfg.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
		cfg.AudioFeatureSchema = domain.AudioFeatureSchemaV1
		cfg.PromptVersion = domain.AudioTextPromptV1
		cfg.ModelExecution = string(domain.ModelExecutionLocal)
		cfg.ScoreRoute = string(domain.ScoreRouteLoopback)
		cfg.Analysis.CandidateMinSec = 5
		cfg.Analysis.CandidateTargetSec = 10
		cfg.Analysis.CandidateMaxSec = 30
		cfg.Analysis.LongShotStepSec = 10
		cfg.Analysis.MinCandidateStartGapSec = 5
		cfg.Analysis.MaxEventDurationSec = 40
	})
	episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
	task := sim.createTask(t, "audio-text", "full", 1, episode)
	events, err := sim.run(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if len(sim.audio.requests) != 1 || len(sim.analyzer.prepared) != 1 || sim.media.sheetCalls != 0 {
		t.Fatalf("audio preparation/visual calls mismatch: prepare=%d analyze=%d sheets=%d", len(sim.audio.requests), len(sim.analyzer.prepared), sim.media.sheetCalls)
	}
	if sim.audio.requests[0].SourceVideoPath != episode || sim.analyzer.prepared[0].WAVPath != audio.AnalysisWAVPath(sim.audio.requests[0].TaskTempDir, 1) {
		t.Fatal("development task did not share the fixed per-episode WAV")
	}
	if len(sim.mock.records()) != 1 || sim.traditional.invocationCount() != 1 {
		diagnostics, _ := os.ReadFile(filepath.Join(task.WorkDir, "highlight_analysis_diagnostics.json"))
		t.Fatalf("audio-text scoring/traditional calls = %d/%d summary=%+v diagnostics=%s events=%+v", len(sim.mock.records()), sim.traditional.invocationCount(), readHighlightSummary(t, task, 0), diagnostics, events)
	}
	catalog := readHighlightCatalog(t, task)
	if catalog.Execution.AnalysisChain != domain.AnalysisChainAudioTextV1 || catalog.Execution.ScoreRoute != domain.ScoreRouteLoopback {
		t.Fatalf("audio-text execution identity mismatch: %+v", catalog.Execution)
	}
	assertHighlightScoreLogLines(t, events, catalog.AnalysisSummary.Candidates)
}

// assertHighlightScoreLogLines requires one info log line per candidate: scored
// ones carry the actual numbers, failed ones carry only the stable failure code.
func assertHighlightScoreLogLines(t *testing.T, events []engine.Event, candidates int) {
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
		if !strings.Contains(event.Msg, "高光 ") || !strings.Contains(event.Msg, "完整 ") || !strings.Contains(event.Msg, "入选 ") {
			t.Fatalf("评分日志缺少分数数字: %q", event.Msg)
		}
		scored++
	}
	if len(lines) != candidates || scored == 0 {
		t.Fatalf("评分日志行数 = %d（含分数 %d）, want %d: %v", len(lines), scored, candidates, lines)
	}
}

func TestHighlightAudioTextTaskUsesIndependentLocalVisionScorer(t *testing.T) {
	sim := newHighlightTaskSimulation(t, scoringtest.Options{Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	visionMock, visionServer := scoringtest.NewServer(scoringtest.Options{Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}, APIKey: "highlightmock-fixed-dev-vision"})
	t.Cleanup(visionServer.Close)
	visionRevision, err := localhighlight.NewSecretRevision()
	if err != nil {
		t.Fatal(err)
	}
	if err := sim.server.highlightSecrets.Put(context.Background(), visionRevision, []byte("highlightmock-fixed-dev-vision")); err != nil {
		t.Fatal(err)
	}
	saved := sim.saveConfigWith(t, localhighlight.ProviderLocal, "highlight-sim-model-v1", scoringtest.TestAPIKey, false, func(cfg *localhighlight.Config) {
		cfg.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
		cfg.AudioFeatureSchema = domain.AudioFeatureSchemaV1
		cfg.PromptVersion = domain.AudioTextPromptV1
		cfg.ModelExecution = string(domain.ModelExecutionLocal)
		cfg.ScoreRoute = string(domain.ScoreRouteLoopback)
		cfg.LocalVision.Enabled = true
		cfg.LocalVision.BaseURL = visionServer.URL + "/api/v3"
		cfg.LocalVision.Model = "highlight-sim-dev-vision-v1"
		cfg.LocalVision.SecretRevision = visionRevision
		cfg.Analysis.CandidateMinSec = 5
		cfg.Analysis.CandidateTargetSec = 10
		cfg.Analysis.CandidateMaxSec = 30
		cfg.Analysis.LongShotStepSec = 10
		cfg.Analysis.MinCandidateStartGapSec = 5
		cfg.Analysis.MaxEventDurationSec = 40
	})
	episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
	task := sim.createTask(t, "local-vision", "full", 1, episode)
	if _, err := sim.run(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if len(sim.mock.records()) == 0 || len(visionMock.Records()) == 0 || sim.media.sheetCalls == 0 {
		t.Fatalf("文本或本地视觉链路未执行: text=%d vision=%d sheets=%d", len(sim.mock.records()), len(visionMock.Records()), sim.media.sheetCalls)
	}
	for _, record := range visionMock.Records() {
		if record.MessageType != "vision" || record.ImageBytes == 0 || record.Model != saved.LocalVision.Model {
			t.Fatalf("开发版视觉请求不是独立多模态请求: %+v", record)
		}
	}
	catalogResult := readHighlightCatalog(t, task)
	identity := catalogResult.Execution.LocalVision
	if identity == nil || identity.ConfigVersion != saved.Version || identity.ConfigSHA256 != saved.LocalVision.PublicSHA256() || identity.SecretRevision != visionRevision || identity.Model != saved.LocalVision.Model {
		t.Fatalf("开发版目录视觉身份错误: %+v", identity)
	}
	manifest := readHighlightManifest(t, task)
	if len(manifest.Highlights) != 1 || len(sim.traditional.invocations) != 1 {
		t.Fatalf("本地视觉入选后未进入一次完整传统生成: highlights=%d calls=%d", len(manifest.Highlights), len(sim.traditional.invocations))
	}
}

func TestHighlightAudioTextTaskUsesDirectCloudScorer(t *testing.T) {
	sim := newHighlightTaskSimulation(t, scoringtest.Options{Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	sim.saveConfigWith(t, localhighlight.ProviderDeepSeek, "deepseek-chat", scoringtest.TestAPIKey, false, func(cfg *localhighlight.Config) {
		cfg.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
		cfg.AudioFeatureSchema = domain.AudioFeatureSchemaV1
		cfg.PromptVersion = domain.AudioTextPromptV1
		cfg.ModelExecution = string(domain.ModelExecutionCloud)
		cfg.ScoreRoute = string(domain.ScoreRouteDirect)
		cfg.Analysis.CandidateMinSec = 5
		cfg.Analysis.CandidateTargetSec = 10
		cfg.Analysis.CandidateMaxSec = 30
		cfg.Analysis.LongShotStepSec = 10
		cfg.Analysis.MinCandidateStartGapSec = 5
		cfg.Analysis.MaxEventDurationSec = 40
	})
	episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
	task := sim.createTask(t, "audio-text-direct", "full", 1, episode)
	if _, err := sim.run(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if len(sim.audio.requests) != 1 || len(sim.analyzer.prepared) != 1 || sim.media.sheetCalls != 0 {
		t.Fatalf("direct audio preparation/visual calls mismatch: prepare=%d analyze=%d sheets=%d", len(sim.audio.requests), len(sim.analyzer.prepared), sim.media.sheetCalls)
	}
	records := sim.mock.records()
	if len(records) != 1 || records[0].MessageType != "text" || records[0].ImageBytes != 0 || sim.traditional.invocationCount() != 1 {
		t.Fatalf("direct audio-text scoring/traditional calls mismatch: records=%+v traditional=%d", records, sim.traditional.invocationCount())
	}
	catalog := readHighlightCatalog(t, task)
	if catalog.Execution.AnalysisChain != domain.AnalysisChainAudioTextV1 || catalog.Execution.ScoreRoute != domain.ScoreRouteDirect || catalog.Execution.ModelExecution != domain.ModelExecutionCloud {
		t.Fatalf("direct audio-text execution identity mismatch: %+v", catalog.Execution)
	}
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
		return domain.Transcript{}, errors.New("whisper.cpp 转写模拟失败")
	}
	result, ok := transcript.LoadSidecar(episode)
	if !ok {
		return domain.Transcript{}, errors.New("测试字幕不可用")
	}
	return result, nil
}

func TestHighlightTaskResumeAcrossCatalogAndConfigRotation(t *testing.T) {
	oldKey, newKey := "sk-old-fixed-revision", "sk-new-current-revision"
	sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: oldKey, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	oldConfig := sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-old-fixed", oldKey, true)
	episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
	oldTask := sim.createTask(t, "old", "window", 1, episode)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sim.run(canceled, oldTask); err == nil {
		t.Fatal("pre-catalog cancellation unexpectedly succeeded")
	}
	if _, err := os.Stat(filepath.Join(oldTask.WorkDir, "highlight_catalog.json")); !os.IsNotExist(err) {
		t.Fatalf("pre-catalog interruption left catalog: %v", err)
	}

	newConfig := sim.saveConfig(t, localhighlight.ProviderDeepSeek, "ep-new-current", newKey, false)
	if newConfig.Version == oldConfig.Version || newConfig.SecretRevision == oldConfig.SecretRevision {
		t.Fatalf("config/key rotation did not create new versions: old=%+v new=%+v", oldConfig, newConfig)
	}
	sim.traditional.interruptAfterPrepare = true
	if _, err := sim.run(context.Background(), oldTask); err == nil || !strings.Contains(err.Error(), "raw 后模拟中断") {
		t.Fatalf("post-catalog interruption error=%v", err)
	}
	fixedCatalog := readHighlightCatalog(t, oldTask)
	if fixedCatalog.Execution.DevelopmentConfigVersion != oldConfig.Version || fixedCatalog.Execution.SecretRevision != oldConfig.SecretRevision {
		t.Fatalf("catalog did not use old fixed execution: %+v", fixedCatalog.Execution)
	}
	records := sim.mock.records()
	if len(records) != 1 || records[0].Model != "ep-old-fixed" {
		t.Fatalf("old task used edited global model: %+v", records)
	}
	if sim.media.exportCount() != 1 {
		t.Fatalf("raw exports before interruption=%d", sim.media.exportCount())
	}
	assertHighlightSourcesRemoved(t, oldTask)

	sim.mock.set(scoringtest.Options{APIKey: newKey, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	if _, err := sim.run(context.Background(), oldTask); err != nil {
		t.Fatalf("resume with rotated current key: %v", err)
	}
	if len(sim.mock.records()) != 1 {
		t.Fatalf("catalog resume rescored with current provider: %+v", sim.mock.records())
	}
	if sim.media.exportCount() != 2 {
		t.Fatalf("missing raw was not re-exported from fixed range: %d", sim.media.exportCount())
	}
	assertHighlightSourcesRemoved(t, oldTask)
	oldManifest := readHighlightManifest(t, oldTask)
	if len(oldManifest.Highlights) != 1 {
		t.Fatalf("old manifest: %+v", oldManifest)
	}
	catalogBytes, err := os.ReadFile(filepath.Join(oldTask.WorkDir, "highlight_catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sim.run(context.Background(), oldTask); err != nil {
		t.Fatal(err)
	}
	if len(sim.mock.records()) != 1 || sim.media.exportCount() != 2 {
		t.Fatal("completed resume repeated scoring or raw export")
	}
	afterResume, err := os.ReadFile(filepath.Join(oldTask.WorkDir, "highlight_catalog.json"))
	if err != nil || string(afterResume) != string(catalogBytes) {
		t.Fatalf("resume mutated immutable catalog: %v", err)
	}

	newTask := sim.createTask(t, "new", "shuffle", 1, episode)
	if _, err := sim.run(context.Background(), newTask); err != nil {
		t.Fatal(err)
	}
	records = sim.mock.records()
	if len(records) != 2 || records[1].Model != "ep-new-current" || records[1].MessageType != "text" {
		t.Fatalf("new task did not use new provider/model config: %+v", records)
	}
	newCatalog := readHighlightCatalog(t, newTask)
	if newCatalog.Execution.DevelopmentConfigVersion != newConfig.Version || newCatalog.Execution.SecretRevision != newConfig.SecretRevision {
		t.Fatalf("new task execution: %+v", newCatalog.Execution)
	}
	assertNoHighlightSecrets(t, sim)

	catalogPath := filepath.Join(oldTask.WorkDir, "highlight_catalog.json")
	if err := os.WriteFile(catalogPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.run(context.Background(), oldTask); err == nil || !strings.Contains(err.Error(), catalog.ErrInvalid.Error()) {
		t.Fatalf("corrupt catalog error=%v", err)
	}
	if len(sim.mock.records()) != 2 {
		t.Fatal("corrupt catalog triggered replacement scoring")
	}
}

func TestHighlightTaskEpisodeAndCandidateFailureIsolation(t *testing.T) {
	t.Run("transcription", func(t *testing.T) {
		key := "sk-transcription-isolation"
		sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
		sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-transcription", key, true)
		directory := filepath.Join(sim.server.exeDir, "episodes")
		first := writeHighlightEpisode(t, directory, 1)
		second := writeHighlightEpisode(t, directory, 2)
		transcriber := &fakeTaskTranscriber{failEpisodes: map[int]bool{1: true}}
		sim.server.highlightHooks.transcriber = func(localhighlight.Config, string, string) transcript.Transcriber { return transcriber }
		task := sim.createTask(t, "transcription", "full", 2, first, second)
		if _, err := sim.run(context.Background(), task); err != nil {
			t.Fatal(err)
		}
		manifest := readHighlightManifest(t, task)
		if len(manifest.Highlights) != 1 || manifest.Highlights[0].EpisodeNumber != 2 {
			t.Fatalf("episode failure was not isolated: %+v", manifest)
		}
		summary := readHighlightSummary(t, task, 1)
		if summary.EpisodeFailures != 1 || summary.ProcessedEpisodes != 1 || summary.SelectedEvents != 1 {
			t.Fatalf("episode summary: %+v", summary)
		}
		assertNoHighlightSecrets(t, sim)
	})

	t.Run("model", func(t *testing.T) {
		key := "sk-model-isolation"
		sim := newHighlightTaskSimulation(t, scoringtest.Options{
			APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle},
			Scenarios: map[string]scoringtest.Scenario{"0": {StatusCode: http.StatusBadRequest, Failures: 1}},
		})
		sim.saveConfigWith(t, localhighlight.ProviderVolcano, "ep-model-failure", key, true, func(cfg *localhighlight.Config) {
			cfg.Analysis.LongShotStepSec = 60
		})
		sim.media.duration = 120
		sim.media.boundaries = []float64{0, 60, 120}
		episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
		sidecar := "1\n00:00:02,000 --> 00:00:08,000\n第一句。\n\n2\n00:00:12,000 --> 00:00:18,000\n第二句。\n\n3\n00:01:02,000 --> 00:01:08,000\n第三句。\n\n4\n00:01:12,000 --> 00:01:18,000\n第四句。\n"
		if err := os.WriteFile(strings.TrimSuffix(episode, ".mp4")+".srt", []byte(sidecar), 0o600); err != nil {
			t.Fatal(err)
		}
		task := sim.createTask(t, "model", "full", 2, episode)
		if _, err := sim.run(context.Background(), task); err != nil {
			t.Fatal(err)
		}
		summary := readHighlightSummary(t, task, 1)
		manifest := readHighlightManifest(t, task)
		if len(manifest.Highlights) != 1 {
			t.Fatalf("candidate failure was not isolated: %+v", manifest)
		}
		if len(summary.CandidateFailures) == 0 || summary.Candidates != 2 || summary.SelectedEvents != 1 {
			t.Fatalf("candidate failure summary: %+v", summary)
		}
		if len(sim.mock.records()) != 2 {
			t.Fatalf("unexpected model attempts: %+v", sim.mock.records())
		}
		assertNoHighlightSecrets(t, sim)
	})
}

func TestHighlightTaskRawTraditionalAndOutputFailureIsolation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*highlightTaskSimulation, *store.Task)
	}{
		{name: "raw_export", setup: func(sim *highlightTaskSimulation, _ *store.Task) {
			sim.media.exportFailSubstring = "0001.mp4"
		}},
		{name: "traditional_compose", setup: func(sim *highlightTaskSimulation, _ *store.Task) {
			sim.traditional.failSeq = 1
		}},
		{name: "final_probe", setup: func(sim *highlightTaskSimulation, task *store.Task) {
			output := filepath.Join(task.OutDir, fmt.Sprintf("highlight-%d-001.mp4", task.ID))
			sim.media.probeErrors[output] = errors.New("最终媒体复查模拟失败")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := "sk-traditional-" + tc.name
			sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
			sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-two-events", key, true)
			directory := filepath.Join(sim.server.exeDir, "episodes")
			first := writeHighlightEpisode(t, directory, 1)
			second := writeHighlightEpisode(t, directory, 2)
			task := sim.createTask(t, "failure", "full", 2, first, second)
			tc.setup(sim, task)
			events, err := sim.run(context.Background(), task)
			if err != nil {
				t.Fatal(err)
			}
			assertHighlightSourcesRemoved(t, task)
			manifest := readHighlightManifest(t, task)
			if len(manifest.Highlights) != 1 || manifest.Highlights[0].Seq != 2 {
				t.Fatalf("single traditional failure contaminated manifest: %+v", manifest)
			}
			if len(sim.traditional.failed) != 1 || !strings.HasSuffix(sim.traditional.failed[0], "/1") || len(sim.traditional.completed) != 1 || !strings.HasSuffix(sim.traditional.completed[0], "/2") {
				t.Fatalf("failure isolation: failed=%v completed=%v", sim.traditional.failed, sim.traditional.completed)
			}
			failedOutput := filepath.Join(task.OutDir, fmt.Sprintf("highlight-%d-001.mp4", task.ID))
			if _, err := os.Stat(failedOutput); !os.IsNotExist(err) {
				t.Fatalf("failed final output remains: %v", err)
			}
			foundDiagnostic := false
			for _, event := range events {
				if strings.Contains(event.Msg, "失败") {
					foundDiagnostic = true
				}
			}
			if !foundDiagnostic {
				t.Fatal("traditional failure had no diagnostic event")
			}
			assertActualPlan(t, sim, task, 2, 2)
			assertNoHighlightSecrets(t, sim)
		})
	}
}

func TestHighlightTaskVisualFallbackZeroOutputAndCancellation(t *testing.T) {
	t.Run("visual_fallback", func(t *testing.T) {
		key := "sk-visual-fallback"
		sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
		sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-visual-fallback", key, true)
		sim.media.sheetErr = errors.New("Contact Sheet 模拟失败")
		episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
		task := sim.createTask(t, "visual", "full", 1, episode)
		if _, err := sim.run(context.Background(), task); err != nil {
			t.Fatal(err)
		}
		records := sim.mock.records()
		if len(records) != 1 || records[0].MessageType != "text" {
			t.Fatalf("contact sheet failure did not fall back to reviewed text: %+v", records)
		}
		if len(readHighlightManifest(t, task).Highlights) != 1 {
			t.Fatal("text fallback was not independently AI reviewed")
		}
		assertNoHighlightSecrets(t, sim)
	})

	t.Run("zero_output", func(t *testing.T) {
		key := "sk-zero-output"
		sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetZeroOutput}})
		sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-zero", key, false)
		episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
		task := sim.createTask(t, "zero", "full", 4, episode)
		if _, err := sim.run(context.Background(), task); err != nil {
			t.Fatal(err)
		}
		// 模型零事件时仍按每集保底直接截取候选窗口（不评分、不走安全切点规划），固定保底出内容。
		assertActualPlan(t, sim, task, 4, 1)
		summary := readHighlightSummary(t, task, 1)
		if summary.ZeroOutput || summary.TargetShortfall != 3 || summary.SelectedEvents != 1 || summary.CandidateFallbackEvents != 1 {
			t.Fatalf("candidate-guarantee summary: %+v", summary)
		}
		if sim.traditional.invocationCount() == 0 {
			t.Fatal("candidate guarantee did not enter traditional generation")
		}
		if _, err := os.Stat(task.OutDir); err != nil {
			t.Fatalf("candidate guarantee created no output directory: %v", err)
		}
		assertNoHighlightSecrets(t, sim)
	})

	t.Run("cancellation", func(t *testing.T) {
		key := "sk-cancellation"
		sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle, Delay: 30 * time.Second}})
		sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-cancel", key, true)
		episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
		task := sim.createTask(t, "cancel", "full", 1, episode)
		cfg, err := cfgFromTask(task)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		events := make(chan engine.Event, 4096)
		done := make(chan error, 1)
		go func() { done <- sim.server.runHighlightTask(ctx, task, cfg, nil, nil, events) }()
		select {
		case <-sim.mock.requests:
			cancel()
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("local model request did not start")
		}
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("canceled task succeeded")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancellation did not propagate to model request")
		}
		close(events)
		for range events {
		}
		if _, err := os.Stat(filepath.Join(task.WorkDir, "highlight_catalog.json")); !os.IsNotExist(err) {
			t.Fatalf("canceled scoring committed catalog: %v", err)
		}
		assertHighlightSourcesRemoved(t, task)
		if sim.traditional.invocationCount() != 0 {
			t.Fatal("canceled scoring entered traditional generation")
		}
		records := sim.mock.records()
		if len(records) != 1 || records[0].Outcome != "canceled" {
			t.Fatalf("model cancellation record: %+v", records)
		}
		assertNoHighlightSecrets(t, sim)
	})
}

type failingHighlightSecretStore struct {
	*localhighlight.MemorySecretStore
	mu     sync.Mutex
	getErr error
}

func (s *failingHighlightSecretStore) Get(ctx context.Context, revision string) ([]byte, error) {
	s.mu.Lock()
	err := s.getErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.MemorySecretStore.Get(ctx, revision)
}

func TestHighlightTaskInvalidLocalSnapshotStopsBeforeSecretsAndModel(t *testing.T) {
	key := "sk-invalid-local-snapshot"
	sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	secrets := &failingHighlightSecretStore{MemorySecretStore: localhighlight.NewMemorySecretStore()}
	sim.server.highlightSecrets = secrets
	sim.server.highlightConfig = localhighlight.NewConfigManager(sim.server.dataRoot, secrets)
	sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-invalid-local", key, true)
	episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
	task := sim.createTask(t, "invalid-local", "full", 1, episode)
	cfg, err := cfgFromTask(task)
	if err != nil {
		t.Fatal(err)
	}
	var exec localhighlight.Config
	if err := json.Unmarshal(cfg.Highlight, &exec); err != nil {
		t.Fatal(err)
	}
	exec.Local.SceneThreshold = 0
	corrupted, err := json.Marshal(exec)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Highlight = corrupted
	snapshot, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	task.ParamsJSON = string(snapshot)
	secrets.mu.Lock()
	secrets.getErr = errors.New("秘密后端不应被读取")
	secrets.mu.Unlock()
	_, err = sim.run(context.Background(), task)
	if err == nil || !strings.Contains(err.Error(), "local.scene_threshold") || strings.Contains(err.Error(), "秘密后端") || strings.Contains(err.Error(), key) {
		t.Fatalf("invalid local snapshot error=%v", err)
	}
	if len(sim.mock.records()) != 0 || sim.traditional.invocationCount() != 0 || sim.media.durationCalls != 0 {
		t.Fatal("invalid local snapshot started secret, media, model, or traditional work")
	}
	assertNoHighlightSecrets(t, sim)
}

func TestHighlightTaskSecretFailureStopsBeforeModel(t *testing.T) {
	key := "sk-secret-store-failure"
	sim := newHighlightTaskSimulation(t, scoringtest.Options{APIKey: key, Default: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
	secrets := &failingHighlightSecretStore{MemorySecretStore: localhighlight.NewMemorySecretStore()}
	sim.server.highlightSecrets = secrets
	sim.server.highlightConfig = localhighlight.NewConfigManager(sim.server.dataRoot, secrets)
	sim.saveConfig(t, localhighlight.ProviderVolcano, "ep-secret-failure", key, true)
	episode := writeHighlightEpisode(t, filepath.Join(sim.server.exeDir, "episodes"), 1)
	task := sim.createTask(t, "secret", "full", 1, episode)
	secrets.mu.Lock()
	secrets.getErr = errors.New("秘密后端模拟不可用")
	secrets.mu.Unlock()
	_, err := sim.run(context.Background(), task)
	if err == nil || !strings.Contains(err.Error(), "固定高光秘密修订") || strings.Contains(err.Error(), key) {
		t.Fatalf("secret failure error=%v", err)
	}
	if len(sim.mock.records()) != 0 || sim.traditional.invocationCount() != 0 || sim.media.durationCalls != 0 {
		t.Fatal("secret failure started media, model, or traditional work")
	}
	assertNoHighlightSecrets(t, sim)
}
