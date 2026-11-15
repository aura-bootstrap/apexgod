package userapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/scoring/scoringtest"
	"fengshen-slicer/engine/highlight/secret"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlightapi"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
)

const (
	highlightSimRawMediaMarker   = "PRIVATE-RAW-EPISODE-MEDIA-MARKER"
	highlightSimWhisperMarker    = "PRIVATE-WHISPER-MODEL-MARKER"
	highlightSimWhisperCLIMarker = "PRIVATE-WHISPER-CLI-MARKER"
	highlightSimRotatedKey       = "highlightmock-rotated-test-credential"
)

type highlightSimOptions struct {
	defaultScenario scoringtest.Scenario
	scenarios       map[string]scoringtest.Scenario
	workers         int
	vision          bool
	timeoutSec      int
	duration        float64
	boundaries      []float64
	transcriber     transcript.Transcriber
	whisperModel    bool
}

type highlightSimAudit struct {
	Purpose       highlightapi.AuthorizationPurpose `json:"purpose"`
	TaskID        string                            `json:"task_id"`
	DeviceID      string                            `json:"device_id"`
	RequestID     string                            `json:"request_id,omitempty"`
	ConfigVersion int64                             `json:"config_version"`
	Usage         *highlightapi.Usage               `json:"usage,omitempty"`
}

type highlightSimAuth struct {
	mu           sync.Mutex
	current      int64
	configs      map[int64]highlightapi.PublicConfig
	refs         map[int64]highlightapi.ConfigRef
	resolveErr   *highlightapi.Error
	scoreErr     *highlightapi.Error
	audits       []highlightSimAudit
	scoreStarted chan struct{}
}

func (a *highlightSimAuth) AuthorizeHighlight(_ context.Context, request highlightapi.AuthorizationRequest) (highlightapi.Authorization, error) {
	return a.authorizeHighlight(request, true)
}

func (a *highlightSimAuth) RecordHighlightUsage(_ context.Context, request highlightapi.AuthorizationRequest, usage highlightapi.Usage) error {
	authorized, err := a.authorizeHighlight(request, false)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for index := len(a.audits) - 1; index >= 0; index-- {
		audit := &a.audits[index]
		if audit.Purpose == highlightapi.PurposeScore && audit.TaskID == request.TaskID && audit.DeviceID == authorized.Principal &&
			audit.RequestID == request.RequestID && audit.ConfigVersion == authorized.ConfigRef.Version {
			if audit.Usage == nil {
				audit.Usage = &usage
			}
			return nil
		}
	}
	return errors.New("highlight score authorization audit not found")
}

func (a *highlightSimAuth) authorizeHighlight(request highlightapi.AuthorizationRequest, recordAudit bool) (highlightapi.Authorization, error) {
	var envelope struct {
		Action   string `json:"action"`
		TaskInfo struct {
			TaskID    string `json:"task_id"`
			RequestID string `json:"request_id"`
		} `json:"task_info"`
		Auth struct {
			DeviceID        string `json:"device_id"`
			DeviceSignature string `json:"device_signature"`
		} `json:"auth"`
	}
	if err := json.Unmarshal(request.SignedEnvelope, &envelope); err != nil || envelope.Action != "verify-task" ||
		envelope.Auth.DeviceID == "" || envelope.Auth.DeviceSignature == "" || envelope.TaskInfo.TaskID != request.TaskID {
		return highlightapi.Authorization{}, &highlightapi.Error{Code: highlightapi.CodeUnauthorized, Status: http.StatusForbidden}
	}
	if request.Purpose == highlightapi.PurposeScore && envelope.TaskInfo.RequestID != request.RequestID {
		return highlightapi.Authorization{}, &highlightapi.Error{Code: highlightapi.CodeUnauthorized, Status: http.StatusForbidden}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if request.Purpose == highlightapi.PurposeResolve && a.resolveErr != nil {
		return highlightapi.Authorization{}, a.resolveErr
	}
	if request.Purpose == highlightapi.PurposeScore && a.scoreErr != nil {
		return highlightapi.Authorization{}, a.scoreErr
	}
	version := a.current
	if request.ConfigRef != nil {
		version = request.ConfigRef.Version
		ref, ok := a.refs[version]
		if !ok || ref != *request.ConfigRef {
			return highlightapi.Authorization{}, &highlightapi.Error{Code: highlightapi.CodeConfigChanged, Status: http.StatusConflict}
		}
	}
	public, ok := a.configs[version]
	ref, refOK := a.refs[version]
	if !ok || !refOK {
		return highlightapi.Authorization{}, &highlightapi.Error{Code: highlightapi.CodeConfigNotFound, Status: http.StatusNotFound}
	}
	if recordAudit {
		a.audits = append(a.audits, highlightSimAudit{
			Purpose: request.Purpose, TaskID: request.TaskID, DeviceID: envelope.Auth.DeviceID,
			RequestID: request.RequestID, ConfigVersion: version,
		})
	}
	if recordAudit && request.Purpose == highlightapi.PurposeScore && a.scoreStarted != nil {
		select {
		case a.scoreStarted <- struct{}{}:
		default:
		}
	}
	return highlightapi.Authorization{
		Principal: envelope.Auth.DeviceID, ConfigRef: ref, Config: public,
		SecretARN:       "private-secret-arn-" + ref.SecretRevision,
		SecretVersionID: "private-secret-version-" + ref.SecretRevision,
		ExpiresAt:       time.Now().Add(time.Hour),
	}, nil
}

func (a *highlightSimAuth) rotate(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.current = 2
	public := a.configs[1]
	public.Model = model
	a.configs[2] = public
	a.refs[2] = highlightapi.ConfigRef{
		Track: highlightapi.TrackTraditional, Version: 2,
		SHA256: strings.Repeat("b", 64), SecretRevision: "secret-rev-2",
	}
}

func (a *highlightSimAuth) count(purpose highlightapi.AuthorizationPurpose) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	count := 0
	for _, audit := range a.audits {
		if audit.Purpose == purpose {
			count++
		}
	}
	return count
}

func (a *highlightSimAuth) snapshotAudits() []highlightSimAudit {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]highlightSimAudit(nil), a.audits...)
}

type highlightSimSecrets struct {
	mu    sync.Mutex
	keys  map[string]string
	calls []string
}

func (s *highlightSimSecrets) ResolveSecret(_ context.Context, arn, version string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	revision := strings.TrimPrefix(arn, "private-secret-arn-")
	if arn != "private-secret-arn-"+revision || version != "private-secret-version-"+revision {
		return "", errors.New("invalid private secret identity")
	}
	key, ok := s.keys[revision]
	if !ok {
		return "", errors.New("private test credential unavailable")
	}
	s.calls = append(s.calls, revision)
	return key, nil
}

type highlightSimCaptureEntry struct {
	Path string `json:"path"`
	Body string `json:"body"`
}

type highlightSimCapture struct {
	mu        sync.Mutex
	requests  []highlightSimCaptureEntry
	responses []highlightSimCaptureEntry
}

func (c *highlightSimCapture) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, "read failed", http.StatusBadRequest)
			return
		}
		request.Body = io.NopCloser(bytes.NewReader(body))
		recorder := httptest.NewRecorder()
		next.ServeHTTP(recorder, request)
		c.mu.Lock()
		c.requests = append(c.requests, highlightSimCaptureEntry{Path: request.URL.Path, Body: string(body)})
		c.responses = append(c.responses, highlightSimCaptureEntry{Path: request.URL.Path, Body: recorder.Body.String()})
		c.mu.Unlock()
		for key, values := range recorder.Header() {
			writer.Header()[key] = append([]string(nil), values...)
		}
		writer.WriteHeader(recorder.Code)
		_, _ = writer.Write(recorder.Body.Bytes())
	})
}

func (c *highlightSimCapture) bodies(entries bool) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	source := c.requests
	if !entries {
		source = c.responses
	}
	result := make([]string, len(source))
	for index, entry := range source {
		result[index] = entry.Path + "\n" + entry.Body
	}
	return result
}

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

func (r *highlightSimTraditional) run(ctx context.Context, cfg *config.Config, _ *ffmpeg.Runner, _ string, _ string, _ engine.Verifier, _ json.RawMessage, events chan<- engine.Event, sources []engine.SourceVersion, opts engine.SourceOptions) error {
	call := highlightSimTraditionalCall{Mode: cfg.Clip.Cropping.Mode, Sources: append([]engine.SourceVersion(nil), sources...)}
	r.mu.Lock()
	r.calls = append(r.calls, call)
	callIndex := len(r.calls) - 1
	r.mu.Unlock()
	completed := 0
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
		completed++
		events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Pct: 1, Msg: "成功"}
	}
	if ctx.Err() != nil {
		for _, source := range sources {
			found := false
			for _, seq := range call.Composed {
				if seq == source.Seq {
					found = true
					break
				}
			}
			if found {
				events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Msg: "中断"}
				break
			}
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
	return audio.AudioAnalysis{
		EpisodeNumber: prepared.EpisodeNumber, DurationSec: prepared.DurationSec,
		VAD:      domain.VADStatus{Backend: "energy_v1", Reliable: true},
		Coverage: audio.AnalysisCoverage{StartSec: 0, EndSec: prepared.DurationSec, Complete: true},
		Speech:   []domain.AudioInterval{{StartSec: 0, EndSec: prepared.DurationSec}},
		Silence:  []domain.AudioInterval{}, Pauses: []domain.AudioInterval{}, Overlaps: []domain.OverlapInterval{},
		SoundEvents: []domain.SoundEvent{}, Frames: frames,
	}, nil
}

func (a *highlightSimAudioAnalyzer) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.prepared)
}

type highlightSimFixture struct {
	server      *server
	auth        *highlightSimAuth
	secrets     *highlightSimSecrets
	mock        *scoringtest.Server
	capture     *highlightSimCapture
	media       *highlightSimMedia
	audio       *highlightSimAudioPreparer
	analyzer    *highlightSimAudioAnalyzer
	traditional *highlightSimTraditional
	srcDir      string
	episodePath string
	legacy      bool
	legacyCfg   config.HighlightCfg
	legacyRef   config.HighlightConfigRef
}

func newHighlightSimFixture(t *testing.T, options highlightSimOptions) *highlightSimFixture {
	t.Helper()
	if options.workers == 0 {
		options.workers = 2
	}
	if options.timeoutSec == 0 {
		options.timeoutSec = 5
	}
	if options.duration == 0 {
		options.duration = 120
	}
	if options.boundaries == nil {
		options.boundaries = []float64{0, options.duration}
	}
	mock, provider := scoringtest.NewServer(scoringtest.Options{Default: options.defaultScenario, Scenarios: options.scenarios})
	t.Cleanup(mock.Close)
	_ = provider
	public := highlightapi.DefaultPublicConfig()
	public.BaseURL = mock.URL() + "/api/v3"
	public.Model = "highlight-sim-model-v1"
	public.CandidateWorkers = options.workers
	public.VisionEnabled = options.vision
	public.TimeoutSec = options.timeoutSec
	if options.vision {
		// 视觉覆盖只能来自已固化的 legacy 快照，不能伪装成新 audio_text 配置。
		public.AnalysisChain = ""
		public.AudioFeatureSchema = ""
		public.Provider = scoring.ProviderVolcano
	}
	auth := &highlightSimAuth{
		current: 1,
		configs: map[int64]highlightapi.PublicConfig{1: public},
		refs: map[int64]highlightapi.ConfigRef{1: {
			Track: highlightapi.TrackTraditional, Version: 1,
			SHA256: strings.Repeat("a", 64), SecretRevision: "secret-rev-1",
		}},
		scoreStarted: make(chan struct{}, 64),
	}
	secrets := &highlightSimSecrets{keys: map[string]string{
		"secret-rev-1": scoringtest.TestAPIKey,
		"secret-rev-2": highlightSimRotatedKey,
	}}
	apiServer, err := highlightapi.NewServer(auth, secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	capture := &highlightSimCapture{}
	apiHTTP := httptest.NewServer(capture.wrap(apiServer))
	t.Cleanup(apiHTTP.Close)

	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	t.Setenv(highlightURLEnv, apiHTTP.URL)
	oldVersion := appVersion
	appVersion = "highlight-simulation-test"
	t.Cleanup(func() { appVersion = oldVersion })
	s := newGatedServer(t, map[string]any{"ok": true})
	localSecrets := secret.NewMemorySecretStore()
	s.highlightSecrets = localSecrets
	s.highlightConfig = config.NewHighlightConfigManager(s.exeDir, localSecrets)
	modelPublic, err := publicHighlightConfig(public)
	if err != nil {
		t.Fatal(err)
	}
	modelPublic.Local = config.DefaultHighlightLocal()
	if !options.vision {
		modelPublic.Version = 1
		seedHighlightModel(t, s.highlightConfig, modelPublic)
	}
	s.runner.Source = "highlight-simulation"
	mediaFake := &highlightSimMedia{duration: options.duration, boundaries: options.boundaries}
	s.highlightMediaFactory = func(_, _ string, _ float64) highlightTaskMedia { return mediaFake }
	audioPreparer := &highlightSimAudioPreparer{}
	audioAnalyzer := &highlightSimAudioAnalyzer{}
	s.highlightAudioFactory = func(_, _ string) (audio.AudioPreparer, audio.Analyzer) {
		return audioPreparer, audioAnalyzer
	}
	if options.transcriber != nil {
		s.highlightTranscriberFactory = func(config.HighlightLocalCfg, string, string) transcript.Transcriber {
			return options.transcriber
		}
	}
	traditional := &highlightSimTraditional{composeStarted: make(chan struct{})}
	s.highlightRunSources = traditional.run
	if options.whisperModel {
		// 保留已固化的 highlight.model,只补本机 Whisper 路径真值源。
		local, loadErr := config.Load(s.cfgPath)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		local.Highlight.Local.WhisperModelPath = highlightSimWhisperMarker
		local.Highlight.Local.WhisperCLIPath = highlightSimWhisperCLIMarker
		encoded, marshalErr := config.MarshalLocal(local)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if writeErr := os.WriteFile(s.cfgPath, encoded, 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	return &highlightSimFixture{
		server: s, auth: auth, secrets: secrets, mock: mock, capture: capture,
		media: mediaFake, audio: audioPreparer, analyzer: audioAnalyzer, traditional: traditional,
		srcDir: filepath.Join(s.exeDir, "episodes"), episodePath: filepath.Join(s.exeDir, "episodes", "第1集.mp4"),
		legacy: options.vision, legacyCfg: modelPublic.Public(), legacyRef: config.HighlightConfigRef(auth.refs[1]),
	}
}

func (f *highlightSimFixture) createTask(t *testing.T, target int) *store.Task {
	t.Helper()
	if err := os.MkdirAll(f.srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.episodePath, []byte(highlightSimRawMediaMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	var subtitle strings.Builder
	for index, start := 1, 1.0; start+2 < f.media.duration; index, start = index+1, start+10 {
		fmt.Fprintf(&subtitle, "%d\n%s --> %s\n第 %d 句完整对白。\n\n", index, highlightSimSRTTimestamp(start), highlightSimSRTTimestamp(start+1.5), index)
	}
	if err := os.WriteFile(strings.TrimSuffix(f.episodePath, filepath.Ext(f.episodePath))+".srt", []byte(subtitle.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	public, err := f.server.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	if customHighlightRoute(public) || f.legacy {
		local := config.DefaultLocal()
		local.SrcDir, local.EpisodeFiles, local.OutDir = f.srcDir, []string{f.episodePath}, filepath.Join(f.srcDir, "切片")
		params, err := config.MarshalTaskSnapshot(local, store.TaskModeHighlight, target)
		if err != nil {
			t.Fatal(err)
		}
		paramsJSON := string(params)
		if f.legacy {
			paramsJSON, err = config.WithHighlightExecution(paramsJSON, f.legacyCfg, f.legacyRef)
		}
		if err != nil {
			t.Fatal(err)
		}
		files, _ := json.Marshal(local.EpisodeFiles)
		task := &store.Task{Name: "历史高光", Mode: store.TaskModeHighlight, SrcDir: f.srcDir, EpisodeFiles: string(files), OutDir: local.OutDir, Target: target, ParamsJSON: paramsJSON}
		id, err := f.server.taskDB.CreateTask(task)
		if err != nil {
			t.Fatal(err)
		}
		task.ID, task.WorkDir = id, filepath.Join(f.server.taskRoot(), fmt.Sprint(id))
		if err := os.MkdirAll(task.WorkDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := f.server.taskDB.UpdateWorkDir(id, task.WorkDir); err != nil {
			t.Fatal(err)
		}
		return task
	}

	body, _ := json.Marshal(map[string]any{
		"task_mode": "highlight", "name": "用户高光模拟", "src_dir": f.srcDir,
		"episode_files": []string{f.episodePath}, "target": target,
	})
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
	if f.legacy {
		updated, err := config.WithHighlightExecution(task.ParamsJSON, f.legacyCfg, f.legacyRef)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.server.taskDB.UpdateParamsJSON(task.ID, updated); err != nil {
			t.Fatal(err)
		}
		task.ParamsJSON = updated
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
		cfg.Clip.Cropping.Mode = mode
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
		err := f.server.runHighlightTask(ctx, task, cfg, nil, taskInfo, events)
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
	case <-time.After(20 * time.Second):
		t.Fatal("高光模拟运行超时")
	}
	select {
	case <-r.consumerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("高光模拟事件消费者未结束")
	}
	r.fixture.server.hub.mu.Lock()
	delete(r.fixture.server.hub.clients, r.published)
	r.fixture.server.hub.mu.Unlock()
	close(r.published)
	<-r.collectorDone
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

func assertHighlightSimSecurity(t *testing.T, fixture *highlightSimFixture, task *store.Task, events []engine.Event) {
	t.Helper()
	catalogData, err := os.ReadFile(filepath.Join(task.WorkDir, "highlight_catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	summaryData, err := os.ReadFile(filepath.Join(task.OutDir, "analysis_summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifestData, err := os.ReadFile(filepath.Join(task.OutDir, "highlights.json"))
	if err != nil {
		t.Fatal(err)
	}
	audits, _ := json.Marshal(fixture.auth.snapshotAudits())
	records, _ := json.Marshal(fixture.mock.Records())
	encodedTask, _ := json.Marshal(task)
	encodedEvents, _ := json.Marshal(events)
	var eventText strings.Builder
	for _, event := range events {
		eventText.WriteString(event.Msg)
		eventText.WriteByte('\n')
	}
	metadata := []string{
		string(encodedTask), string(catalogData), string(summaryData), string(manifestData),
		eventText.String(), string(encodedEvents), string(audits), string(records),
	}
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
			metadata = append(metadata, path+"\n"+string(data))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	metadata = append(metadata, fixture.capture.bodies(true)...)
	metadata = append(metadata, fixture.capture.bodies(false)...)
	for _, forbidden := range []string{
		scoringtest.TestAPIKey, highlightSimRotatedKey, "private-secret-arn-", "private-secret-version-", highlightSimRawMediaMarker,
	} {
		for index, value := range metadata {
			if strings.Contains(value, forbidden) {
				t.Fatalf("安全扫描发现 %q 泄漏到元数据[%d]: %s", forbidden, index, value)
			}
		}
	}
	for _, request := range fixture.capture.bodies(true) {
		for _, marker := range []string{highlightSimWhisperMarker, highlightSimWhisperCLIMarker} {
			if strings.Contains(request, marker) {
				t.Fatalf("评分请求泄漏了本机 Whisper 路径: %s", marker)
			}
		}
	}
	for _, audit := range fixture.auth.snapshotAudits() {
		if audit.TaskID != fmt.Sprint(task.ID) || audit.DeviceID == "" || audit.ConfigVersion != 1 {
			t.Fatalf("评分审计未关联任务/设备/固定配置: %+v", audit)
		}
	}
	encodedAudits, _ := json.Marshal(fixture.auth.snapshotAudits())
	if strings.Contains(string(encodedAudits), "完整对白") || strings.Contains(string(encodedAudits), "data:image") {
		t.Fatalf("审计包含台词或图片: %s", encodedAudits)
	}
	for _, response := range fixture.capture.bodies(false) {
		if !strings.HasPrefix(response, "/v1/highlight-scores\n") {
			continue
		}
		body := strings.TrimPrefix(response, "/v1/highlight-scores\n")
		var scored highlightapi.ScoreResponse
		if err := json.Unmarshal([]byte(body), &scored); err != nil {
			t.Fatal(err)
		}
		if scored.RequestID == "" || scored.Usage.Provider == "" || scored.Usage.Model == "" || scored.Usage.Attempts < 1 {
			t.Fatalf("评分响应缺少 request/usage 安全元数据: %+v", scored)
		}
	}
}

func TestHighlightTaskSimulationTextAndVisualFullChain(t *testing.T) {
	for _, visual := range []bool{false, true} {
		name := "text"
		if visual {
			name = "visual"
		}
		t.Run(name, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{vision: visual, whisperModel: visual})
			task := fixture.createTask(t, 2)
			run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
			if err := run.wait(t); err != nil {
				t.Fatal(err)
			}
			t.Logf("highlight API requests: %q", fixture.capture.bodies(true))
			t.Logf("highlight API responses: %q", fixture.capture.bodies(false))
			stored := fixture.storedTask(t, task.ID)
			if stored.Status != store.TaskDone || stored.Done != 2 || stored.Failed != 0 || stored.PlannedTotal == nil || *stored.PlannedTotal != 2 {
				t.Fatalf("完整任务状态错误: %+v", stored)
			}
			execution, err := config.HighlightExecutionFromTask(stored.ParamsJSON)
			if err != nil || execution == nil || execution.ConfigRef.Version != 1 || execution.ConfigRef.SecretRevision != "secret-rev-1" {
				t.Fatalf("首次 Resolve 未固定执行快照: %+v err=%v", execution, err)
			}
			wantResolve, wantScores := 1, 2
			if visual {
				wantResolve = 0 // 完整 legacy 快照只续跑，不重新解析当前配置。
				if !config.IsLegacyHighlightExecution(*execution) {
					t.Fatal("视觉用例必须使用 legacy 完整快照")
				}
			}
			if fixture.auth.count(highlightapi.PurposeResolve) != wantResolve || fixture.auth.count(highlightapi.PurposeScore) != wantScores {
				t.Fatalf("Resolve/评分次数错误: %+v", fixture.auth.snapshotAudits())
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
			records := fixture.mock.Records()
			if len(records) != wantScores {
				t.Fatalf("模型请求数错误: %+v", records)
			}
			for _, record := range records {
				if visual && (record.MessageType != "vision" || record.ImageBytes == 0) {
					t.Fatalf("视觉评分未上传 Contact Sheet: %+v", record)
				}
				if !visual && (record.MessageType != "text" || record.ImageBytes != 0) {
					t.Fatalf("文本评分意外上传图片: %+v", record)
				}
			}
			assertHighlightSimSourcesRemoved(t, stored)
			assertHighlightSimSecurity(t, fixture, stored, run.snapshotEvents())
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
				if !strings.Contains(event.Msg, "高光 ") || !strings.Contains(event.Msg, "完整 ") || !strings.Contains(event.Msg, "入选 ") {
					t.Fatalf("评分日志缺少分数数字: %q", event.Msg)
				}
				scored++
			}
			if len(scoreLines) != value.AnalysisSummary.Candidates || scored == 0 {
				t.Fatalf("评分日志行数 = %d（含分数 %d）, want %d: %v", len(scoreLines), scored, value.AnalysisSummary.Candidates, scoreLines)
			}
			auditCount := len(fixture.auth.snapshotAudits())
			fixture.createStandardTask(t)
			if len(fixture.auth.snapshotAudits()) != auditCount || len(fixture.mock.Records()) != wantScores {
				t.Fatal("普通任务创建触发了高光授权、Resolve 或模型调用")
			}
		})
	}
}

func TestHighlightTaskSimulationPreservesCroppingModes(t *testing.T) {
	for _, mode := range []string{"full", "window", "shuffle"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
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
	t.Run("target_shortfall", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
		task := fixture.createTask(t, 4)
		if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		value, _ := readHighlightSimCatalog(t, stored)
		if stored.Status != store.TaskDone || stored.Done != 2 || *stored.PlannedTotal != 2 || len(value.Selected) != 2 || value.AnalysisSummary.TargetShortfall != 2 {
			t.Fatalf("目标不足状态错误: task=%+v summary=%+v", stored, value.AnalysisSummary)
		}
	})

	t.Run("duplicate_shortfall", func(t *testing.T) {
		events := scoring.ContractEvents()
		events[1].StartUnitID, events[1].EndUnitID = events[0].StartUnitID, events[0].EndUnitID
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Events: events}})
		task := fixture.createTask(t, 2)
		if err := fixture.runTask(t, task, fixture.configForTask(t, task, "full")); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		value, _ := readHighlightSimCatalog(t, stored)
		if len(value.Selected) != 1 || value.AnalysisSummary.DuplicateEvents != 1 || value.AnalysisSummary.TargetShortfall != 1 || stored.Done != 1 {
			t.Fatalf("重复事件被用于补足目标: %+v task=%+v", value.AnalysisSummary, stored)
		}
	})

	// 模型零事件时仍按每集保底直接截取候选窗口（不评分、不走安全切点规划），固定保底出内容。
	t.Run(scoringtest.PresetZeroOutput, func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetZeroOutput}})
		task := fixture.createTask(t, 2)
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
		if err := run.wait(t); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		value, _ := readHighlightSimCatalog(t, stored)
		if stored.Status != store.TaskDone || stored.Done != 1 || stored.Failed != 0 || stored.PlannedTotal == nil || *stored.PlannedTotal != 1 || len(value.Selected) != 1 {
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

	// 每集硬保底：低分/不完整事件虽被阈值拒绝，仍按每集保底数补足；安全切点与时长上限不放宽，
	// 补足只到保底数为止，不越过保底去凑全局目标。
	for _, preset := range []string{scoringtest.PresetLowScore, scoringtest.PresetIncomplete} {
		t.Run(preset, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: preset}})
			task := fixture.createTask(t, 2)
			run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
			if err := run.wait(t); err != nil {
				t.Fatal(err)
			}
			stored := fixture.storedTask(t, task.ID)
			value, _ := readHighlightSimCatalog(t, stored)
			if stored.Status != store.TaskDone || stored.Done != 1 || stored.Failed != 0 || stored.PlannedTotal == nil || *stored.PlannedTotal != 1 || len(value.Selected) != 1 {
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

func TestHighlightTaskSimulationModelFailureIsolation(t *testing.T) {
	cases := []struct {
		name     string
		scenario scoringtest.Scenario
		timeout  int
	}{
		{name: "rate_limit_429", scenario: scoringtest.Scenario{StatusCode: http.StatusTooManyRequests, Failures: 99}},
		{name: "server_500", scenario: scoringtest.Scenario{StatusCode: http.StatusInternalServerError, Failures: 99}},
		{name: "timeout", scenario: scoringtest.Scenario{Delay: 1100 * time.Millisecond}, timeout: 1},
		{name: "invalid_json", scenario: scoringtest.Scenario{InvalidJSON: true}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{
				duration: 120, boundaries: []float64{0, 60, 120}, workers: 1, timeoutSec: testCase.timeout,
				scenarios: map[string]scoringtest.Scenario{
					"0": testCase.scenario,
					"1": {Preset: scoringtest.PresetSingle},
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
	cases := []struct {
		name string
		code highlightapi.ErrorCode
	}{
		{name: "unauthorized", code: highlightapi.CodeUnauthorized},
		{name: "quota", code: highlightapi.CodeQuotaExceeded},
		{name: "config", code: highlightapi.CodeConfigInvalid},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newHighlightSimFixture(t, highlightSimOptions{})
			fixture.auth.resolveErr = &highlightapi.Error{Code: testCase.code, Message: scoringtest.TestAPIKey, Status: http.StatusForbidden}
			task := fixture.createTask(t, 1)
			run := fixture.startTask(task, fixture.configForTask(t, task, "full"), context.Background())
			if err := run.wait(t); err == nil {
				t.Fatal("全局授权/配置失败仍被当作成功")
			}
			stored := fixture.storedTask(t, task.ID)
			if stored.Status != store.TaskFailed || stored.Done != 0 || len(fixture.mock.Records()) != 0 || len(fixture.traditional.snapshotCalls()) != 0 {
				t.Fatalf("全局失败未隔离: %+v records=%+v", stored, fixture.mock.Records())
			}
			if _, err := os.Stat(filepath.Join(stored.WorkDir, "highlight_catalog.json")); !os.IsNotExist(err) {
				t.Fatal("全局失败仍写入目录")
			}
			for _, event := range run.snapshotEvents() {
				if strings.Contains(event.Msg, scoringtest.TestAPIKey) {
					t.Fatal("授权错误回显了模型密钥")
				}
			}
		})
	}
}

func TestHighlightTaskSimulationResumeAndConfigRotation(t *testing.T) {
	t.Run("after_catalog_zero_scoring", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
		task := fixture.createTask(t, 1)
		cfg := fixture.configForTask(t, task, "window")
		if err := fixture.runTask(t, task, cfg); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		_, before := readHighlightSimCatalog(t, stored)
		modelCalls := len(fixture.mock.Records())
		fixture.auth.rotate("highlight-sim-model-v2")
		if err := fixture.runTask(t, stored, cfg); err != nil {
			t.Fatal(err)
		}
		stored = fixture.storedTask(t, task.ID)
		_, after := readHighlightSimCatalog(t, stored)
		if !bytes.Equal(before, after) || len(fixture.mock.Records()) != modelCalls || fixture.auth.count(highlightapi.PurposeResolve) != 1 {
			t.Fatal("目录后续跑重新评分、重新 Resolve 或改写目录")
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

	t.Run("before_catalog_keeps_original_ref", func(t *testing.T) {
		entered := make(chan struct{})
		var once sync.Once
		blocking := preparedTranscriberFunc(func(ctx context.Context, _ domain.Episode, _ audio.PreparedAudio, _ transcript.ProgressFunc) (domain.Transcript, error) {
			once.Do(func() { close(entered) })
			<-ctx.Done()
			return domain.Transcript{}, ctx.Err()
		})
		fixture := newHighlightSimFixture(t, highlightSimOptions{transcriber: blocking})
		task := fixture.createTask(t, 1)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), ctx)
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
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
		execution, err := config.HighlightExecutionFromTask(stored.ParamsJSON)
		if err != nil || execution == nil || execution.ConfigRef.Version != 1 {
			t.Fatalf("目录前取消未保留首次 Resolve ref: %+v err=%v", execution, err)
		}
		if fixture.auth.count(highlightapi.PurposeScore) != 0 {
			t.Fatal("转写取消后仍领取评分工作")
		}
		fixture.auth.rotate("highlight-sim-model-v2")
		fixture.server.highlightTranscriberFactory = nil
		if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
			t.Fatal(err)
		}
		if fixture.auth.count(highlightapi.PurposeResolve) != 1 {
			t.Fatal("目录前续跑错误地重新 Resolve 当前配置")
		}
		for _, record := range fixture.mock.Records() {
			if record.Model != "highlight-sim-model-v1" {
				t.Fatalf("配置轮换污染了已开始任务: %+v", record)
			}
		}
		for _, audit := range fixture.auth.snapshotAudits() {
			if audit.ConfigVersion != 1 {
				t.Fatalf("续跑使用了新配置版本: %+v", audit)
			}
		}
	})
}

func TestHighlightTaskSimulationWorkersEquivalent(t *testing.T) {
	type result struct {
		selected   []catalog.Selected
		manifest   []finalize.Highlight
		events     []engine.Event
		completion []string
	}
	runWorkers := func(t *testing.T, workers int) (result, int) {
		scenarios := map[string]scoringtest.Scenario{
			"0": {Preset: scoringtest.PresetSingle, Delay: 400 * time.Millisecond},
			"1": {Preset: scoringtest.PresetSingle, Delay: 250 * time.Millisecond},
			"2": {Preset: scoringtest.PresetSingle, Delay: 50 * time.Millisecond},
		}
		fixture := newHighlightSimFixture(t, highlightSimOptions{
			duration: 180, boundaries: []float64{0, 60, 120, 180}, workers: workers, scenarios: scenarios,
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
		}
		manifest := readHighlightSimManifest(t, stored)
		records := fixture.mock.Records()
		completion := make([]string, 0, len(records))
		for _, record := range records {
			completion = append(completion, record.CandidateID)
		}
		return result{selected: selected, manifest: manifest.Highlights, events: run.snapshotEvents(), completion: completion}, fixture.mock.PeakConcurrency()
	}

	sequential, sequentialPeak := runWorkers(t, 1)
	concurrent, concurrentPeak := runWorkers(t, 2)
	if sequentialPeak != 1 || concurrentPeak != 2 {
		t.Fatalf("候选并发未受配置限制: workers1=%d workers2=%d", sequentialPeak, concurrentPeak)
	}
	if !reflect.DeepEqual(sequential.completion, []string{"0", "1", "2"}) || !reflect.DeepEqual(concurrent.completion, []string{"1", "2", "0"}) {
		t.Fatalf("未按预期注入顺序/逆序完成: workers1=%v workers2=%v", sequential.completion, concurrent.completion)
	}
	if !reflect.DeepEqual(sequential.selected, concurrent.selected) || !reflect.DeepEqual(sequential.manifest, concurrent.manifest) {
		t.Fatalf("workers=1/2 永久记录不等价:\n1=%+v\n2=%+v", sequential.selected, concurrent.selected)
	}
	for workers, events := range map[int][]engine.Event{1: sequential.events, 2: concurrent.events} {
		last := -1.0
		for _, event := range events {
			if event.OverallPct == nil {
				continue
			}
			if *event.OverallPct < last {
				t.Fatalf("workers=%d 总进度回退: %f -> %f", workers, last, *event.OverallPct)
			}
			last = *event.OverallPct
		}
		if last != 1 {
			t.Fatalf("workers=%d 没有完整全链进度: %f", workers, last)
		}
	}
}

func TestHighlightTaskSimulationCancellation(t *testing.T) {
	t.Run("scoring_stops_new_candidates", func(t *testing.T) {
		fixture := newHighlightSimFixture(t, highlightSimOptions{
			duration: 120, boundaries: []float64{0, 60, 120}, workers: 1,
			defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetSingle, Delay: 10 * time.Second},
		})
		task := fixture.createTask(t, 2)
		ctx, cancel := context.WithCancel(context.Background())
		run := fixture.startTask(task, fixture.configForTask(t, task, "full"), ctx)
		select {
		case <-fixture.auth.scoreStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("未进入评分取消点")
		}
		run.stop()
		cancel()
		if err := run.wait(t); err == nil {
			t.Fatal("评分取消未返回错误")
		}
		if fixture.auth.count(highlightapi.PurposeScore) != 1 {
			t.Fatalf("取消后领取了新的候选: %+v", fixture.auth.snapshotAudits())
		}
		stored := fixture.storedTask(t, task.ID)
		if stored.Status != store.TaskStopped || len(fixture.traditional.snapshotCalls()) != 0 {
			t.Fatalf("评分取消仍产出: %+v", stored)
		}
		fixture.mock.SetDefault(scoringtest.Scenario{Preset: scoringtest.PresetSingle})
		fixture.auth.rotate("highlight-sim-model-v2")
		if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
			t.Fatalf("评分取消后续跑失败: %v", err)
		}
		stored = fixture.storedTask(t, task.ID)
		if stored.Status != store.TaskDone || stored.Done != 2 || fixture.auth.count(highlightapi.PurposeResolve) != 1 {
			t.Fatalf("评分取消后续跑状态或配置解析错误: %+v", stored)
		}
		for _, record := range fixture.mock.Records() {
			if record.Model != "highlight-sim-model-v1" {
				t.Fatalf("评分取消后续跑发生配置 fallback: %+v", record)
			}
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
		case <-time.After(5 * time.Second):
			t.Fatal("未进入传统生成取消点")
		}
		run.stop()
		cancel()
		if err := run.wait(t); err != nil {
			t.Fatal(err)
		}
		stored := fixture.storedTask(t, task.ID)
		calls := fixture.traditional.snapshotCalls()
		if stored.Status != store.TaskStopped || len(calls) != 1 || !reflect.DeepEqual(calls[0].Composed, []int{1}) {
			t.Fatalf("传统生成取消后领取新版本: task=%+v calls=%+v", stored, calls)
		}
		assertHighlightSimSourcesRemoved(t, stored)
		modelCalls := len(fixture.mock.Records())
		fixture.traditional.composeHook = nil
		if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
			t.Fatal(err)
		}
		if len(fixture.mock.Records()) != modelCalls {
			t.Fatal("compose 取消后的目录续跑重新评分")
		}
		if manifest := readHighlightSimManifest(t, fixture.storedTask(t, task.ID)); len(manifest.Highlights) != 2 {
			t.Fatalf("compose 续跑清单不完整: %+v", manifest)
		}
		assertHighlightSimSourcesRemoved(t, fixture.storedTask(t, task.ID))
	})
}

func TestHighlightTaskSimulationFailedComposeCleansRawAndResumeReexports(t *testing.T) {
	fixture := newHighlightSimFixture(t, highlightSimOptions{defaultScenario: scoringtest.Scenario{Preset: scoringtest.PresetSingle}})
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
	if len(fixture.media.exports) != 1 {
		t.Fatalf("首次 raw 导出次数=%d", len(fixture.media.exports))
	}

	fixture.traditional.composeHook = nil
	if err := fixture.runTask(t, stored, fixture.configForTask(t, stored, "full")); err != nil {
		t.Fatalf("raw 清理后的目录续跑失败: %v", err)
	}
	stored = fixture.storedTask(t, task.ID)
	_, after := readHighlightSimCatalog(t, stored)
	if !bytes.Equal(before, after) || len(fixture.media.exports) != 2 {
		t.Fatalf("续跑未按原目录重导出 raw: exports=%d", len(fixture.media.exports))
	}
	if manifest := readHighlightSimManifest(t, stored); len(manifest.Highlights) != 1 {
		t.Fatalf("失败后续跑清单不完整: %+v", manifest)
	}
	assertHighlightSimSourcesRemoved(t, stored)
}

type transcriberFunc func(context.Context, domain.Episode, transcript.ProgressFunc) (domain.Transcript, error)

func (f transcriberFunc) Transcribe(ctx context.Context, episode domain.Episode, progress transcript.ProgressFunc) (domain.Transcript, error) {
	return f(ctx, episode, progress)
}

type preparedTranscriberFunc func(context.Context, domain.Episode, audio.PreparedAudio, transcript.ProgressFunc) (domain.Transcript, error)

func (f preparedTranscriberFunc) Transcribe(ctx context.Context, episode domain.Episode, progress transcript.ProgressFunc) (domain.Transcript, error) {
	return f(ctx, episode, audio.PreparedAudio{}, progress)
}

func (f preparedTranscriberFunc) TranscribeWithAudio(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, progress transcript.ProgressFunc) (domain.Transcript, error) {
	return f(ctx, episode, prepared, progress)
}
