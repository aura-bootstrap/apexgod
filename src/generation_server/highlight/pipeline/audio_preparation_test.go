package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/scoring"
	"fengshen-slicer/generation_server/highlight/transcript"
)

type fakePipelineAudioPreparer struct {
	mu        sync.Mutex
	calls     []audio.AudioPrepareRequest
	err       error
	errByEp   map[int]error
	onPrepare func(context.Context, audio.AudioPrepareRequest) error
}

func (f *fakePipelineAudioPreparer) Prepare(ctx context.Context, request audio.AudioPrepareRequest) (audio.PreparedAudio, error) {
	f.mu.Lock()
	f.calls = append(f.calls, request)
	f.mu.Unlock()
	if f.onPrepare != nil {
		if err := f.onPrepare(ctx, request); err != nil {
			return audio.PreparedAudio{}, err
		}
	}
	if err := f.errByEp[request.EpisodeNumber]; err != nil {
		return audio.PreparedAudio{}, err
	}
	if f.err != nil {
		return audio.PreparedAudio{}, f.err
	}
	return audio.PreparedAudio{
		SourceVideoPath: request.SourceVideoPath,
		WAVPath:         audio.AnalysisWAVPath(request.TaskTempDir, request.EpisodeNumber),
		EpisodeNumber:   request.EpisodeNumber, DurationSec: request.MediaDurationSec,
		MediaDurationSec: request.MediaDurationSec,
		SampleCount:      int64(request.MediaDurationSec * audio.AnalysisSampleRate),
		Format:           request.Format,
		ContentSHA256:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}, nil
}

func (f *fakePipelineAudioPreparer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakePipelineAnalyzer struct {
	mu      sync.Mutex
	paths   []string
	errByEp map[int]error
}

func (f *fakePipelineAnalyzer) Analyze(_ context.Context, prepared audio.PreparedAudio) (audio.AudioAnalysis, error) {
	f.mu.Lock()
	f.paths = append(f.paths, prepared.WAVPath)
	f.mu.Unlock()
	if err := f.errByEp[prepared.EpisodeNumber]; err != nil {
		return audio.AudioAnalysis{}, err
	}
	return audio.AudioAnalysis{DurationSec: prepared.DurationSec}, nil
}

func (f *fakePipelineAnalyzer) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.paths)
}

type fakePreparedTranscriber struct {
	mu            sync.Mutex
	legacyCalls   int
	preparedCalls []audio.PreparedAudio
	transcript    domain.Transcript
	errByEp       map[int]error
}

func (f *fakePreparedTranscriber) Transcribe(context.Context, domain.Episode, transcript.ProgressFunc) (domain.Transcript, error) {
	f.mu.Lock()
	f.legacyCalls++
	f.mu.Unlock()
	return f.transcript, nil
}

func (f *fakePreparedTranscriber) TranscribeWithAudio(_ context.Context, _ domain.Episode, prepared audio.PreparedAudio, _ transcript.ProgressFunc) (domain.Transcript, error) {
	f.mu.Lock()
	f.preparedCalls = append(f.preparedCalls, prepared)
	f.mu.Unlock()
	if err := f.errByEp[prepared.EpisodeNumber]; err != nil {
		return domain.Transcript{}, err
	}
	return f.transcript, nil
}

type recordingEmptyScorer struct {
	mu       sync.Mutex
	calls    int
	payloads [][]byte
}

func (s *recordingEmptyScorer) ScoreEvents(_ context.Context, request scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.calls++
	s.payloads = append(s.payloads, payload)
	s.mu.Unlock()
	return []*scoring.RawEvent{}, nil
}

func (s *recordingEmptyScorer) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func fourUnitTranscript() domain.Transcript {
	return domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
		{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 35, EndSec: 45, Text: "第二句。"},
		{StartSec: 65, EndSec: 75, Text: "第三句。"}, {StartSec: 95, EndSec: 105, Text: "第四句。"},
	}}
}

func TestPipelineSharesOneAnalysisTrackAcrossConcurrentCandidates(t *testing.T) {
	preparer := &fakePipelineAudioPreparer{}
	analyzer := &fakePipelineAnalyzer{}
	transcriber := &fakePreparedTranscriber{transcript: fourUnitTranscript()}
	scorer := &recordingEmptyScorer{}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: 4,
	}, Dependencies{
		Scorer: scorer, Media: &fakeMedia{duration: 150}, AudioPreparer: preparer,
		AudioAnalyzer: analyzer, Transcriber: transcriber,
	})
	if err != nil {
		t.Fatal(err)
	}
	if preparer.callCount() != 1 || analyzer.callCount() != 1 || scorer.callCount() != 4 {
		t.Fatalf("per-episode sharing mismatch: prepare=%d analyze=%d score=%d", preparer.callCount(), analyzer.callCount(), scorer.callCount())
	}
	if len(transcriber.preparedCalls) != 1 || transcriber.legacyCalls != 0 {
		t.Fatalf("subtitle/transcript did not consume prepared WAV: %+v legacy=%d", transcriber.preparedCalls, transcriber.legacyCalls)
	}
	prepared := transcriber.preparedCalls[0]
	if analyzer.paths[0] != prepared.WAVPath || prepared.WAVPath != audio.AnalysisWAVPath(preparer.calls[0].TaskTempDir, 1) {
		t.Fatalf("Whisper and analyzer used different tracks: analyzer=%q transcript=%q", analyzer.paths[0], prepared.WAVPath)
	}
	for _, payload := range scorer.payloads {
		text := string(payload)
		if strings.Contains(text, prepared.WAVPath) || strings.Contains(text, prepared.ContentSHA256) || strings.Contains(text, "audio.wav") {
			t.Fatalf("local audio identity entered scoring JSON: %s", text)
		}
	}
	if result.Summary.EpisodeFailures != 0 {
		t.Fatalf("unexpected episode failure: %+v", result.Summary)
	}
}

func TestPipelineAudioFailureIsClassifiedAndIsolated(t *testing.T) {
	for _, kind := range []audio.FailureKind{audio.FailureExtraction, audio.FailureFormat, audio.FailureTimeline} {
		t.Run(string(kind), func(t *testing.T) {
			failure := &audio.PreparationError{EpisodeNumber: 1, Kind: kind, Err: fmt.Errorf("sensitive: %w", audio.ErrExtraction)}
			preparer := &fakePipelineAudioPreparer{errByEp: map[int]error{1: failure}}
			analyzer := &fakePipelineAnalyzer{}
			transcriber := &fakePreparedTranscriber{transcript: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{{StartSec: 5, EndSec: 15, Text: "完整台词。"}}}}
			scorer := &recordingEmptyScorer{}
			result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "bad.mp4"}, {EpisodeNumber: 2, VideoPath: "good.mp4"}}, Options{
				SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: 1,
			}, Dependencies{
				Scorer: scorer, Media: &fakeMedia{duration: 60}, AudioPreparer: preparer,
				AudioAnalyzer: analyzer, Transcriber: transcriber,
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Summary.EpisodeFailures != 1 || result.Summary.ProcessedEpisodes != 1 || len(result.EpisodeErrors) != 1 {
				t.Fatalf("episode isolation mismatch: %+v", result)
			}
			if !strings.Contains(result.EpisodeErrors[0], audio.DiagnosticCode) || strings.Contains(result.EpisodeErrors[0], "sensitive") {
				t.Fatalf("unstable or sensitive diagnostic: %v", result.EpisodeErrors)
			}
			if len(transcriber.preparedCalls) != 1 || transcriber.preparedCalls[0].EpisodeNumber != 2 || analyzer.callCount() != 1 {
				t.Fatalf("failed episode produced transcript/analysis: transcript=%+v analyze=%d", transcriber.preparedCalls, analyzer.callCount())
			}
			if transcriber.transcript.ConfirmedNoSpeech {
				t.Fatal("audio preparation failure confirmed no speech")
			}
		})
	}
}

func TestPipelineAnalyzerFailureDoesNotConfirmNoSpeech(t *testing.T) {
	preparer := &fakePipelineAudioPreparer{}
	analyzer := &fakePipelineAnalyzer{errByEp: map[int]error{1: errors.New("sensitive VAD failure")}}
	transcriber := &fakePreparedTranscriber{transcript: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{{StartSec: 5, EndSec: 15, Text: "完整台词。"}}}}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "bad.mp4"}, {EpisodeNumber: 2, VideoPath: "good.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(),
	}, Dependencies{
		Scorer: &recordingEmptyScorer{}, Media: &fakeMedia{duration: 60}, AudioPreparer: preparer,
		AudioAnalyzer: analyzer, Transcriber: transcriber,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.EpisodeFailures != 1 || result.Summary.ProcessedEpisodes != 1 || len(transcriber.preparedCalls) != 1 {
		t.Fatalf("analyzer failure was not isolated: %+v transcript=%+v", result, transcriber.preparedCalls)
	}
	if !strings.Contains(result.EpisodeErrors[0], audio.DiagnosticCode) || strings.Contains(result.EpisodeErrors[0], "sensitive") || transcriber.transcript.ConfirmedNoSpeech {
		t.Fatalf("analyzer failure became unsafe diagnostic/silence: %+v", result.EpisodeErrors)
	}
}

func TestPipelineKeepsAudioArtifactsOutOfPermanentJSON(t *testing.T) {
	output := t.TempDir()
	preparer := &fakePipelineAudioPreparer{}
	transcriber := &fakePreparedTranscriber{transcript: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{{StartSec: 5, EndSec: 15, Text: "完整台词。"}}}}
	result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: output, CandidateWorkers: 1,
	}, Dependencies{
		Scorer: &orderedScorer{barrier: &sync.WaitGroup{}}, Media: &fakeMedia{duration: 30},
		AudioPreparer: preparer, AudioAnalyzer: &fakePipelineAnalyzer{}, Transcriber: transcriber,
	})
	if err != nil {
		t.Fatal(err)
	}
	prepared := transcriber.preparedCalls[0]
	jsonFiles := 0
	err = filepath.WalkDir(output, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || strings.ToLower(filepath.Ext(entry.Name())) != ".json" {
			return nil
		}
		jsonFiles++
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		text := string(data)
		for _, forbidden := range []string{prepared.WAVPath, prepared.ContentSHA256, "audio.wav", "ContentSHA256", "WAVPath"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("local audio identity %q entered %s: %s", forbidden, path, text)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonFiles < 2 || result.ManifestPath == "" {
		t.Fatalf("permanent JSON scan did not cover catalog and manifest: files=%d result=%+v", jsonFiles, result)
	}
}

type cancelingProbeMedia struct {
	*audioTextMedia
	cancel context.CancelFunc
}

func (m *cancelingProbeMedia) Duration(ctx context.Context, _ string) (float64, error) {
	m.cancel()
	return 0, fmt.Errorf("sensitive ffprobe stderr: %w", ctx.Err())
}

func TestPipelineCancellationDuringMediaProbeStopsAudioPreparation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	preparer := &fakePipelineAudioPreparer{}
	analyzer := &fakePipelineAnalyzer{}
	transcriber := &fakePreparedTranscriber{transcript: fourUnitTranscript()}
	scorer := &recordingEmptyScorer{}
	_, err := Analyze(ctx, []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, audioTextOptions(t, 1), Dependencies{
		Scorer: scorer, Media: &cancelingProbeMedia{audioTextMedia: &audioTextMedia{}, cancel: cancel},
		AudioPreparer: preparer, AudioAnalyzer: analyzer, Transcriber: transcriber,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("media probe cancellation error = %v", err)
	}
	if preparer.callCount() != 0 || analyzer.callCount() != 0 || len(transcriber.preparedCalls) != 0 || scorer.callCount() != 0 {
		t.Fatalf("probe cancellation produced new work: prepare=%d analyze=%d transcribe=%d score=%d",
			preparer.callCount(), analyzer.callCount(), len(transcriber.preparedCalls), scorer.callCount())
	}
}

func TestPipelineCancellationDuringAudioStopsNewCandidates(t *testing.T) {
	output := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	preparer := &fakePipelineAudioPreparer{}
	preparer.onPrepare = func(ctx context.Context, _ audio.AudioPrepareRequest) error {
		cancel()
		return &audio.PreparationError{EpisodeNumber: 1, Kind: audio.FailureExtraction, Err: ctx.Err()}
	}
	transcriber := &fakePreparedTranscriber{transcript: fourUnitTranscript()}
	scorer := &recordingEmptyScorer{}
	_, err := Analyze(ctx, []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: output,
	}, Dependencies{
		Scorer: scorer, Media: &fakeMedia{duration: 150}, AudioPreparer: preparer,
		AudioAnalyzer: &fakePipelineAnalyzer{}, Transcriber: transcriber,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("pipeline cancellation error = %v", err)
	}
	if scorer.callCount() != 0 || len(transcriber.preparedCalls) != 0 {
		t.Fatalf("cancellation produced new work: score=%d transcribe=%d", scorer.callCount(), len(transcriber.preparedCalls))
	}
	entries, readErr := os.ReadDir(filepath.Join(output, ".myclip_work"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("canceled audio left task state: %v", entries)
	}
}

type cancelDuringScore struct {
	mu     sync.Mutex
	calls  int
	cancel context.CancelFunc
}

func (s *cancelDuringScore) ScoreEvents(ctx context.Context, _ scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	s.mu.Lock()
	s.calls++
	first := s.calls == 1
	s.mu.Unlock()
	if first {
		s.cancel()
	}
	return nil, ctx.Err()
}

func (s *cancelDuringScore) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func TestPipelineCancellationDuringScoringStopsNewCandidates(t *testing.T) {
	output := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	transcript := audioTextTranscript(5, 35, 65, 95)
	scorer := &cancelDuringScore{cancel: cancel}
	_, err := Analyze(ctx, []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: output, CandidateWorkers: 1,
		Analysis: audioTextOptions(t, 1).Analysis, AnalysisChain: domain.AnalysisChainAudioTextV1,
	}, Dependencies{
		Scorer: scorer, Media: &audioTextMedia{duration: 150}, AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 150, transcript)}},
		Transcriber:   &fakePreparedTranscriber{transcript: transcript},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("scoring cancellation error = %v", err)
	}
	if scorer.callCount() != 1 {
		t.Fatalf("cancellation did not stop the candidate queue: scores=%d", scorer.callCount())
	}
	entries, readErr := os.ReadDir(filepath.Join(output, ".myclip_work"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("canceled scoring left task state: %v", entries)
	}
}

type cancelDuringExportMedia struct {
	*fakeMedia
	mu     sync.Mutex
	calls  int
	cancel context.CancelFunc
}

func (m *cancelDuringExportMedia) ExportClip(ctx context.Context, _ media.ExportRequest) error {
	m.mu.Lock()
	m.calls++
	m.mu.Unlock()
	m.cancel()
	return ctx.Err()
}

func (m *cancelDuringExportMedia) exportCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func TestPipelineCancellationDuringExportStopsNewExportsAndPermanentSave(t *testing.T) {
	output := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	mediaClient := &cancelDuringExportMedia{fakeMedia: &fakeMedia{duration: 150}, cancel: cancel}
	saver := &capturingSaver{}
	_, err := Run(ctx, []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: output, CandidateWorkers: 1,
	}, Dependencies{
		Scorer: &orderedScorer{barrier: &sync.WaitGroup{}}, VisionEnabled: true,
		Media: mediaClient, Transcriber: &fakeTranscriber{result: fourUnitTranscript()}, Saver: saver,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("export cancellation error = %v", err)
	}
	if mediaClient.exportCount() != 1 {
		t.Fatalf("cancellation did not stop the export queue: exports=%d", mediaClient.exportCount())
	}
	if len(saver.requests) != 0 {
		t.Fatalf("canceled export produced a permanent save: %+v", saver.requests)
	}
	entries, readErr := os.ReadDir(filepath.Join(output, ".myclip_work"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("canceled export left task state: %v", entries)
	}
}

type exportScriptMedia struct {
	*audioTextMedia
	mu        sync.Mutex
	calls     int
	failFirst error
}

func (m *exportScriptMedia) ExportClip(_ context.Context, request media.ExportRequest) error {
	m.mu.Lock()
	m.calls++
	call := m.calls
	m.mu.Unlock()
	if call == 1 && m.failFirst != nil {
		return m.failFirst
	}
	return os.WriteFile(request.OutputPath, []byte("video"), 0o600)
}

func TestAudioTextPipelineTranscriptFailureIsIsolatedAndPermanentlySanitized(t *testing.T) {
	transcript := audioTextTranscript(5)
	transcriber := &fakePreparedTranscriber{
		transcript: transcript,
		errByEp:    map[int]error{1: errors.New("whisper stderr sk-test-secret 台词正文 C:\\private\\episode.wav")},
	}
	result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "bad.mp4"}, {EpisodeNumber: 2, VideoPath: "good.mp4"}}, audioTextOptions(t, 1), Dependencies{
		Scorer: &audioTextScorer{}, Media: &exportScriptMedia{audioTextMedia: &audioTextMedia{duration: 30}},
		AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{
			1: audioTextAnalysis(1, 30, transcript), 2: audioTextAnalysis(2, 30, transcript),
		}},
		Transcriber: transcriber,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.EpisodeFailures != 1 || result.Summary.ProcessedEpisodes != 1 || result.Summary.SavedEvents != 1 ||
		len(result.Clips) != 1 || result.Clips[0].EpisodeNumber != 2 || len(transcriber.preparedCalls) != 2 {
		t.Fatalf("transcript failure was not isolated: %+v transcript=%+v", result, transcriber.preparedCalls)
	}
	if transcriber.transcript.ConfirmedNoSpeech {
		t.Fatal("transcript failure confirmed no speech")
	}
	manifest, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(manifest)
	if !strings.Contains(text, scoring.CodeTranscriptFailed) {
		t.Fatalf("permanent diagnostic lost the transcript classification: %s", text)
	}
	for _, forbidden := range []string{"sk-test-secret", "台词正文", "C:\\private\\episode.wav", "whisper stderr"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("permanent diagnostic leaked %q: %s", forbidden, text)
		}
	}
}

func TestPipelineExportFailureIsIsolatedAndPermanentlySanitized(t *testing.T) {
	transcript := audioTextTranscript(5, 35)
	mediaClient := &exportScriptMedia{
		audioTextMedia: &audioTextMedia{duration: 60},
		failFirst:      errors.New("ffmpeg stderr sk-test-secret C:\\private\\episode.mp4"),
	}
	result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, audioTextOptions(t, 1), Dependencies{
		Scorer: &audioTextScorer{}, Media: mediaClient, AudioPreparer: &fakePipelineAudioPreparer{},
		AudioAnalyzer: &audioTextAnalyzer{analysis: map[int]audio.AudioAnalysis{1: audioTextAnalysis(1, 60, transcript)}},
		Transcriber:   &fakePreparedTranscriber{transcript: transcript},
	})
	if err != nil {
		t.Fatal(err)
	}
	if mediaClient.calls != 2 || result.Summary.ExportFailedEvents != 1 || result.Summary.SavedEvents != 1 || len(result.Clips) != 1 {
		t.Fatalf("export failure was not isolated: calls=%d result=%+v", mediaClient.calls, result)
	}
	if len(result.Warnings) != 1 || result.Warnings[0] != "第 1 集片段导出失败：已跳过该候选" {
		t.Fatalf("export diagnostic is not stable: %v", result.Warnings)
	}
	manifest, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(manifest)
	for _, forbidden := range []string{"sk-test-secret", "C:\\private\\episode.mp4", "ffmpeg stderr"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("permanent export diagnostic leaked %q: %s", forbidden, text)
		}
	}
}
