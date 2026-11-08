package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/pipeline"
	"fengshen-slicer/generation_server/highlight/scoring"
	"fengshen-slicer/generation_server/highlight/transcript"
)

type spyScorer struct {
	mu       sync.Mutex
	calls    int
	noEvents bool
}

func (s *spyScorer) ScoreEvents(_ context.Context, request scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if s.noEvents {
		return nil, nil
	}
	id := fmt.Sprintf("U%05d", int(request.StartSec/30)+1)
	return []*scoring.RawEvent{{
		HighlightScore: 0.95, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
		VisualScore: 0.9, HookScore: 0.9, CompletenessScore: 0.9,
		StartUnitID: &id, EndUnitID: &id, Title: "完整台词", Reason: "通过审核",
		Tags: []string{}, IncludeInCompilation: true,
	}}, nil
}

func (s *spyScorer) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

type failingAudioPreparer struct{ err error }

func (p failingAudioPreparer) Prepare(context.Context, audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
	return audio.PreparedAudio{}, p.err
}

type spyTranscriber struct {
	calls int
}

func (s *spyTranscriber) Transcribe(context.Context, domain.Episode, transcript.ProgressFunc) (domain.Transcript, error) {
	s.calls++
	return domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
		{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 35, EndSec: 45, Text: "第二句。"},
		{StartSec: 65, EndSec: 75, Text: "第三句。"}, {StartSec: 95, EndSec: 105, Text: "第四句。"},
	}}, nil
}

type spyMedia struct {
	mu           sync.Mutex
	calls        int
	exports      int
	duration     float64
	durationErr  error
	beforeExport func()
}

func (s *spyMedia) record() {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
}

func (s *spyMedia) Duration(context.Context, string) (float64, error) {
	s.record()
	return s.duration, s.durationErr
}

func (s *spyMedia) SceneBoundaries(_ context.Context, _ string, duration float64) ([]float64, error) {
	s.record()
	return []float64{0, duration}, nil
}

func (s *spyMedia) ContactSheet(context.Context, media.SheetRequest) error {
	s.record()
	return nil
}

func (s *spyMedia) ExportClip(context.Context, media.ExportRequest) error {
	s.record()
	s.mu.Lock()
	s.exports++
	before := s.beforeExport
	s.mu.Unlock()
	if before != nil {
		before()
	}
	return nil
}

func (s *spyMedia) callCounts() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.exports
}

type spySaver struct {
	calls      int
	beforeSave func()
}

func (s *spySaver) Save(_ context.Context, request catalog.SaveRequest) (catalog.SaveResult, error) {
	s.calls++
	if s.beforeSave != nil {
		s.beforeSave()
	}
	return catalog.SaveResult{Summary: request.Summary}, nil
}

type testSpies struct {
	scorer      *spyScorer
	media       *spyMedia
	transcriber *spyTranscriber
	saver       *spySaver
}

func (s *testSpies) dependencies() pipeline.Dependencies {
	return pipeline.Dependencies{
		Scorer: s.scorer, Media: s.media, Transcriber: s.transcriber, Saver: s.saver,
	}
}

func newSpies() *testSpies {
	return &testSpies{
		scorer: &spyScorer{}, media: &spyMedia{duration: 150},
		transcriber: &spyTranscriber{}, saver: &spySaver{},
	}
}

func (s *testSpies) assertZero(t *testing.T) {
	t.Helper()
	mediaCalls, exports := s.media.callCounts()
	if s.scorer.callCount() != 0 || s.transcriber.calls != 0 || mediaCalls != 0 || exports != 0 || s.saver.calls != 0 {
		t.Fatalf("resume or rejection invoked analysis/output: scorer=%d transcriber=%d media=%d exports=%d saver=%d",
			s.scorer.callCount(), s.transcriber.calls, mediaCalls, exports, s.saver.calls)
	}
}

func newTestRequest(t *testing.T) (Request, *testSpies) {
	t.Helper()
	sourceFolder := t.TempDir()
	sourcePath := filepath.Join(sourceFolder, "E01.mp4")
	if err := os.WriteFile(sourcePath, []byte("source-video"), 0o600); err != nil {
		t.Fatal(err)
	}
	mtime := time.Unix(1700000000, 123456789)
	if err := os.Chtimes(sourcePath, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	spies := newSpies()
	return Request{
		TaskID: "task-1", WorkDir: t.TempDir(), SourceFolder: sourceFolder,
		Execution: catalog.Execution{DevelopmentConfigVersion: 7, SecretRevision: "revision-7"},
		Episodes:  []domain.Episode{{EpisodeNumber: 1, VideoPath: sourcePath}},
		Options:   pipeline.Options{CandidateWorkers: 1}, Dependencies: spies.dependencies(),
		HasOutputState: func(context.Context) (bool, error) { return false, nil },
	}, spies
}

func TestBuildCatalogSelectsLegacyOrAudioTextSchema(t *testing.T) {
	request, _ := newTestRequest(t)
	fingerprint := strings.Repeat("a", 64)
	analyzed := pipeline.AnalysisResult{Summary: domain.NewAnalysisSummary(1, 0.7, 0.8)}
	legacy, err := buildCatalog(request.TaskID, fingerprint, request.Execution, analyzed)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.SchemaVersion != catalog.LegacySchemaVersion {
		t.Fatalf("legacy execution produced schema %d", legacy.SchemaVersion)
	}
	execution := request.Execution
	execution.AnalysisChain = domain.AnalysisChainAudioTextV1
	execution.AudioFeatureSchema = domain.AudioFeatureSchemaV1
	execution.PromptVersion = domain.AudioTextPromptV1
	execution.ModelExecution = domain.ModelExecutionLocal
	execution.ScoreRoute = domain.ScoreRouteLoopback
	execution.LocalConfigVersion = execution.DevelopmentConfigVersion
	execution.LocalConfigSHA256 = strings.Repeat("b", 64)
	audioText, err := buildCatalog(request.TaskID, fingerprint, execution, analyzed)
	if err != nil {
		t.Fatal(err)
	}
	if audioText.SchemaVersion != catalog.SchemaVersion {
		t.Fatalf("audio-text execution produced schema %d", audioText.SchemaVersion)
	}
}

func TestCatalogCommittedWithoutRawExportSaverOrFinalOutput(t *testing.T) {
	request, spies := newTestRequest(t)
	request.Target = 1
	store := catalog.NewStore(request.WorkDir)
	assertCatalogExists := func() {
		t.Helper()
		if _, err := os.Stat(store.Path); err != nil {
			t.Errorf("catalog must be committed before raw export or save: %v", err)
		}
	}
	spies.media.beforeExport = assertCatalogExists
	spies.saver.beforeSave = assertCatalogExists

	result, err := Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Resumed || len(result.Selected) != 1 {
		t.Fatalf("unexpected initial plan: %+v", result)
	}
	_, exports := spies.media.callCounts()
	if exports != 0 || spies.saver.calls != 0 {
		t.Fatalf("plan invoked legacy output: exports=%d saver=%d", exports, spies.saver.calls)
	}
	if _, err := store.Resume(request.TaskID, result.Catalog.InputFingerprint, request.Execution); err != nil {
		t.Fatalf("returned selection was not committed first: %v", err)
	}

	selected := result.Selected[0]
	info, err := os.Stat(request.Episodes[0].VideoPath)
	if err != nil {
		t.Fatal(err)
	}
	if selected.RawRelativePath != "highlight_sources/E001_0001.mp4" || selected.HighlightID != "E001-0001" ||
		selected.SourceSize != info.Size() || selected.SourceMTimeNS != info.ModTime().UnixNano() {
		t.Fatalf("selected source identity is invalid: %+v", selected)
	}
	for _, path := range []string{
		filepath.Join(request.WorkDir, "highlight_sources"), filepath.Join(request.WorkDir, "高光片段"),
		filepath.Join(request.WorkDir, "分析诊断"), filepath.Join(request.WorkDir, "highlights.json"),
	} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("plan created final output %q", path)
		}
	}
}

func TestResumeDoesNotCallScorerTranscriberMediaOrOutputProbe(t *testing.T) {
	request, _ := newTestRequest(t)
	initial, err := Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	zero := newSpies()
	request.Dependencies = zero.dependencies()
	request.HasOutputState = func(context.Context) (bool, error) {
		t.Fatal("output-state probe must not run when a catalog exists")
		return false, nil
	}
	resumed, err := Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	zero.assertZero(t)
	if !resumed.Resumed || !reflect.DeepEqual(initial.Selected, resumed.Selected) {
		t.Fatalf("resume changed selection: initial=%+v resumed=%+v", initial, resumed)
	}
}

func TestMissingCatalogWithOutputFailsWithoutScoring(t *testing.T) {
	request, spies := newTestRequest(t)
	request.HasOutputState = func(context.Context) (bool, error) { return true, nil }
	_, err := Run(context.Background(), request)
	if !errors.Is(err, catalog.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
	spies.assertZero(t)
}

func TestExistingInvalidCatalogFailsWithoutScoring(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*testing.T, *Request)
	}{
		{name: "malformed", mutate: func(t *testing.T, request *Request) {
			if err := os.WriteFile(catalog.NewStore(request.WorkDir).Path, []byte(`{"broken"`), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "task identity", mutate: func(_ *testing.T, request *Request) { request.TaskID = "another-task" }},
		{name: "execution identity", mutate: func(_ *testing.T, request *Request) { request.Execution.DevelopmentConfigVersion++ }},
		{name: "input identity", mutate: func(t *testing.T, request *Request) {
			file, err := os.OpenFile(request.Episodes[0].VideoPath, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteString("changed"); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unsafe raw path", mutate: func(t *testing.T, request *Request) {
			store := catalog.NewStore(request.WorkDir)
			value, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			value.Selected[0].RawRelativePath = "../raw.mp4"
			data, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(store.Path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, _ := newTestRequest(t)
			if _, err := Run(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			test.mutate(t, &request)
			zero := newSpies()
			request.Dependencies = zero.dependencies()
			request.HasOutputState = func(context.Context) (bool, error) {
				t.Fatal("invalid existing catalog must fail before output-state probe")
				return false, nil
			}
			_, err := Run(context.Background(), request)
			if !errors.Is(err, catalog.ErrInvalid) {
				t.Fatalf("expected ErrInvalid, got %v", err)
			}
			zero.assertZero(t)
		})
	}
}

func TestAmbiguousNewRequestFailsBeforeOutputProbeOrAnalysis(t *testing.T) {
	request, _ := newTestRequest(t)
	request.Execution.AnalysisChain = domain.AnalysisChainAudioTextV1
	zero := newSpies()
	request.Dependencies = zero.dependencies()
	request.HasOutputState = func(context.Context) (bool, error) {
		t.Fatal("ambiguous request must fail before output-state probe")
		return false, nil
	}
	_, err := Run(context.Background(), request)
	if !errors.Is(err, catalog.ErrAmbiguousExecution) {
		t.Fatalf("expected ambiguous execution, got %v", err)
	}
	zero.assertZero(t)
	if _, statErr := os.Lstat(catalog.NewStore(request.WorkDir).Path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("ambiguous request created a catalog: %v", statErr)
	}
}

func TestAmbiguousCatalogFailsBeforeAnalysisOrModelCalls(t *testing.T) {
	request, _ := newTestRequest(t)
	if _, err := Run(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	store := catalog.NewStore(request.WorkDir)
	value, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	value.SchemaVersion = catalog.SchemaVersion
	value.Execution.AnalysisChain = domain.AnalysisChainAudioTextV1
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	zero := newSpies()
	request.Dependencies = zero.dependencies()
	request.HasOutputState = func(context.Context) (bool, error) {
		t.Fatal("ambiguous catalog must fail before output-state probe")
		return false, nil
	}
	_, err = Run(context.Background(), request)
	if !errors.Is(err, catalog.ErrAmbiguousExecution) {
		t.Fatalf("expected ambiguous execution, got %v", err)
	}
	zero.assertZero(t)
}

func TestAllEpisodesFailedReturnsStableErrorWithoutCatalogOrOutput(t *testing.T) {
	request, spies := newTestRequest(t)
	spies.media.durationErr = errors.New("broken video")

	result, err := Run(context.Background(), request)
	if !errors.Is(err, ErrPreparationFailed) || err.Error() != "HIGHLIGHT_PREPARATION_FAILED: all_episodes_failed" {
		t.Fatalf("expected stable all-episodes-failed error, got result=%+v error=%v", result, err)
	}
	if !reflect.DeepEqual(result, Result{}) {
		t.Fatalf("failed preparation returned a selection: %+v", result)
	}
	if _, statErr := os.Lstat(catalog.NewStore(request.WorkDir).Path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed preparation committed a catalog: %v", statErr)
	}
	for _, path := range []string{
		filepath.Join(request.WorkDir, "highlight_sources"), filepath.Join(request.WorkDir, "高光片段"),
		filepath.Join(request.WorkDir, "分析诊断"), filepath.Join(request.WorkDir, "highlights.json"),
	} {
		if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("failed preparation created output %q: %v", path, statErr)
		}
	}
	_, exports := spies.media.callCounts()
	if spies.scorer.callCount() != 0 || spies.transcriber.calls != 0 || exports != 0 || spies.saver.calls != 0 {
		t.Fatalf("technical failure invoked scoring or output: scorer=%d transcriber=%d exports=%d saver=%d",
			spies.scorer.callCount(), spies.transcriber.calls, exports, spies.saver.calls)
	}
}

func TestAudioTextFailurePersistsSanitizedDiagnosticsWithoutCatalog(t *testing.T) {
	request, _ := newTestRequest(t)
	request.Execution = catalog.Execution{
		DevelopmentConfigVersion: 7, AnalysisChain: domain.AnalysisChainAudioTextV1,
		AudioFeatureSchema: domain.AudioFeatureSchemaV1, PromptVersion: domain.AudioTextPromptV1,
		ModelExecution: domain.ModelExecutionLocal, ScoreRoute: domain.ScoreRouteLoopback,
		LocalConfigVersion: 7, LocalConfigSHA256: strings.Repeat("b", 64),
	}
	request.Dependencies.AudioPreparer = failingAudioPreparer{err: errors.New("sk-test-secret 台词正文 C:\\private\\episode.wav")}
	request.Dependencies.AudioAnalyzer = audio.NewSignalAnalyzer()

	_, err := Run(context.Background(), request)
	if !errors.Is(err, ErrPreparationFailed) {
		t.Fatalf("expected preparation failure, got %v", err)
	}
	data, err := os.ReadFile(filepath.Join(request.WorkDir, "highlight_analysis_diagnostics.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{audio.DiagnosticCode, "第 1 集", "all_episodes_failed"} {
		if !strings.Contains(string(data), wanted) {
			t.Errorf("permanent diagnostics missing %q: %s", wanted, data)
		}
	}
	for _, forbidden := range []string{"sk-test-secret", "台词正文", "episode.wav", request.Episodes[0].VideoPath} {
		if strings.Contains(string(data), forbidden) {
			t.Errorf("permanent diagnostics leaked %q: %s", forbidden, data)
		}
	}
	if _, statErr := os.Lstat(catalog.NewStore(request.WorkDir).Path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed preparation committed a catalog: %v", statErr)
	}
}

func TestAudioTextMediaProbeFailurePersistsSanitizedDiagnostics(t *testing.T) {
	request, spies := newTestRequest(t)
	request.Execution = catalog.Execution{
		DevelopmentConfigVersion: 7, AnalysisChain: domain.AnalysisChainAudioTextV1,
		AudioFeatureSchema: domain.AudioFeatureSchemaV1, PromptVersion: domain.AudioTextPromptV1,
		ModelExecution: domain.ModelExecutionLocal, ScoreRoute: domain.ScoreRouteLoopback,
		LocalConfigVersion: 7, LocalConfigSHA256: strings.Repeat("b", 64),
	}
	spies.media.durationErr = fmt.Errorf("ffprobe %s stderr sk-probe-secret 台词正文 C:\\private\\ffmpeg.exe: probe failed", request.Episodes[0].VideoPath)
	request.Dependencies.AudioPreparer = failingAudioPreparer{err: errors.New("audio preparation must not run")}
	request.Dependencies.AudioAnalyzer = audio.NewSignalAnalyzer()

	_, err := Run(context.Background(), request)
	if !errors.Is(err, ErrPreparationFailed) {
		t.Fatalf("expected preparation failure, got %v", err)
	}
	data, err := os.ReadFile(filepath.Join(request.WorkDir, "highlight_analysis_diagnostics.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, wanted := range []string{audio.DiagnosticCode, "第 1 集", "媒体时长探测失败", "all_episodes_failed"} {
		if !strings.Contains(string(data), wanted) {
			t.Errorf("permanent diagnostics missing %q: %s", wanted, data)
		}
	}
	for _, forbidden := range []string{"sk-probe-secret", "台词正文", "ffprobe", "ffmpeg.exe", "probe failed", request.Episodes[0].VideoPath} {
		if strings.Contains(string(data), forbidden) {
			t.Errorf("permanent diagnostics leaked %q: %s", forbidden, data)
		}
	}
	if _, statErr := os.Lstat(catalog.NewStore(request.WorkDir).Path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed preparation committed a catalog: %v", statErr)
	}
	_, exports := spies.media.callCounts()
	if spies.scorer.callCount() != 0 || spies.transcriber.calls != 0 || exports != 0 || spies.saver.calls != 0 {
		t.Fatalf("probe failure invoked scoring or output: scorer=%d transcriber=%d exports=%d saver=%d",
			spies.scorer.callCount(), spies.transcriber.calls, exports, spies.saver.calls)
	}
}

func TestZeroSelectionCatalogResumesWithoutAnalysis(t *testing.T) {
	request, spies := newTestRequest(t)
	spies.scorer.noEvents = true
	initial, err := Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if len(initial.Selected) != 0 || !initial.Catalog.AnalysisSummary.ZeroOutput || initial.Catalog.AnalysisSummary.PreparationFailure != "" {
		t.Fatalf("expected a valid zero-output catalog: %+v", initial)
	}
	data, err := os.ReadFile(catalog.NewStore(request.WorkDir).Path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if selected, ok := decoded["selected"].([]any); !ok || len(selected) != 0 {
		t.Fatalf("zero selection was not persisted as an array: %s", data)
	}

	zero := newSpies()
	request.Dependencies = zero.dependencies()
	resumed, err := Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	zero.assertZero(t)
	if !resumed.Resumed || len(resumed.Selected) != 0 {
		t.Fatalf("zero-selection resume failed: %+v", resumed)
	}
}

func TestWorkerCountsProduceIdenticalSelectionAndSequences(t *testing.T) {
	serialRequest, _ := newTestRequest(t)
	serialRequest.Target = 3
	serial, err := Run(context.Background(), serialRequest)
	if err != nil {
		t.Fatal(err)
	}

	parallelRequest := serialRequest
	parallelRequest.WorkDir = t.TempDir()
	parallelRequest.Options.CandidateWorkers = 2
	parallelRequest.Dependencies = newSpies().dependencies()
	parallel, err := Run(context.Background(), parallelRequest)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(serial.Selected, parallel.Selected) || !reflect.DeepEqual(serial.Catalog.AnalysisSummary, parallel.Catalog.AnalysisSummary) {
		t.Fatalf("worker counts changed plan:\nserial=%+v\nparallel=%+v", serial, parallel)
	}
	for index, selected := range parallel.Selected {
		expectedSeq := index + 1
		expectedRaw := fmt.Sprintf("highlight_sources/E001_%04d.mp4", expectedSeq)
		if selected.Seq != expectedSeq || selected.RawRelativePath != expectedRaw || selected.HighlightID != fmt.Sprintf("E001-%04d", expectedSeq) {
			t.Fatalf("unstable sequence at %d: %+v", index, selected)
		}
	}
}
