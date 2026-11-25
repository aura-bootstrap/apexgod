package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
)

type fakeMedia struct {
	duration float64
	mu       sync.Mutex
	sheets   []string
	exports  int
}

func (f *fakeMedia) Duration(context.Context, string) (float64, error) { return f.duration, nil }
func (f *fakeMedia) SceneBoundaries(_ context.Context, _ string, duration float64) ([]float64, error) {
	return []float64{0, duration}, nil
}
func (f *fakeMedia) ContactSheet(_ context.Context, request media.SheetRequest) error {
	if err := os.WriteFile(request.OutputPath, []byte("image"), 0o600); err != nil {
		return err
	}
	f.mu.Lock()
	f.sheets = append(f.sheets, request.OutputPath)
	f.mu.Unlock()
	return nil
}
func (f *fakeMedia) ExportClip(_ context.Context, request media.ExportRequest) error {
	f.exports++
	return os.WriteFile(request.OutputPath, []byte("video"), 0o600)
}

type fakeTranscriber struct {
	result domain.Transcript
	calls  int
}

func (f *fakeTranscriber) Transcribe(context.Context, domain.Episode, transcript.ProgressFunc) (domain.Transcript, error) {
	f.calls++
	return f.result, nil
}

type orderedScorer struct {
	workers int
	barrier *sync.WaitGroup
	mu      sync.Mutex
	active  int
	peak    int
	calls   int
}

func (s *orderedScorer) ScoreEvents(_ context.Context, request scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	s.mu.Lock()
	s.active++
	s.calls++
	if s.active > s.peak {
		s.peak = s.active
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	if s.workers == 2 && request.StartSec < 60 {
		s.barrier.Done()
		s.barrier.Wait()
	}
	if request.StartSec == 60 {
		return nil, errors.New("one candidate failed")
	}
	id := fmt.Sprintf("U%05d", int(request.StartSec/30)+1)
	return []*scoring.RawEvent{{
		HighlightScore: 0.95, ConflictScore: 0.9, EmotionScore: 0.9, ReversalScore: 0.9,
		VisualScore: 0.9, HookScore: 0.9, CompletenessScore: 0.9,
		StartUnitID: &id, EndUnitID: &id, Title: "完整台词", Reason: "通过审核",
		Tags: []string{}, IncludeInCompilation: true,
	}}, nil
}

func TestCandidateConcurrencyBoundedAndDeterministic(t *testing.T) {
	for _, workers := range []int{1, 2} {
		t.Run(fmt.Sprintf("workers_%d", workers), func(t *testing.T) {
			output := t.TempDir()
			mediaClient := &fakeMedia{duration: 150}
			transcriber := &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
				{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 35, EndSec: 45, Text: "第二句。"},
				{StartSec: 65, EndSec: 75, Text: "第三句。"}, {StartSec: 95, EndSec: 105, Text: "第四句。"},
			}}}
			barrier := &sync.WaitGroup{}
			barrier.Add(2)
			scorer := &orderedScorer{workers: workers, barrier: barrier}
			progress := []int{}
			stages := []Stage{}
			result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
				SourceFolder: t.TempDir(), OutputFolder: output, CandidateWorkers: workers,
			}, Dependencies{
				Scorer: scorer, VisionEnabled: true, Media: mediaClient, Transcriber: transcriber,
				Progress:      func(_ string, percent int) { progress = append(progress, percent) },
				StageProgress: func(stage Stage, _ string, _ int) { stages = append(stages, stage) },
			})
			if err != nil {
				t.Fatal(err)
			}
			if scorer.calls != 4 || scorer.peak != workers || transcriber.calls != 1 {
				t.Fatalf("并发或转写次数错误: calls=%d peak=%d transcribe=%d", scorer.calls, scorer.peak, transcriber.calls)
			}
			if len(result.Clips) != 3 {
				t.Fatalf("候选失败隔离错误: %+v summary=%+v", result.Clips, result.Summary)
			}
			starts := []float64{}
			for _, clip := range result.Clips {
				starts = append(starts, clip.StartSec)
			}
			if fmt.Sprint(starts) != "[4.88 34.88 94.88]" {
				t.Fatalf("结果顺序或切点不确定: %v", starts)
			}
			if !sort.IntsAreSorted(progress) || progress[len(progress)-1] != 100 {
				t.Fatalf("进度不是单调: %v", progress)
			}
			seenStages := make(map[Stage]bool, len(stages))
			for _, stage := range stages {
				seenStages[stage] = true
			}
			for _, stage := range []Stage{StagePrepare, StageTranscribe, StageRecall, StageScore, StageSelect, StageSourceExport} {
				if !seenStages[stage] {
					t.Fatalf("缺少阶段事件 %s: %v", stage, stages)
				}
			}
			entries, err := os.ReadDir(filepath.Join(output, ".myclip_work"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("工作目录未清理: %v", entries)
			}
			manifestData, err := os.ReadFile(result.ManifestPath)
			if err != nil {
				t.Fatal(err)
			}
			var manifest domain.HighlightManifest
			if err := json.Unmarshal(manifestData, &manifest); err != nil || len(manifest.Clips) != 3 {
				t.Fatalf("清单无效: %v %+v", err, manifest)
			}
		})
	}
}

func TestConcurrentRunsProduceEquivalentPermanentRecords(t *testing.T) {
	run := func(workers int) Result {
		transcriber := &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
			{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 35, EndSec: 45, Text: "第二句。"},
			{StartSec: 65, EndSec: 75, Text: "第三句。"}, {StartSec: 95, EndSec: 105, Text: "第四句。"},
		}}}
		scorer := &orderedScorer{workers: 1, barrier: &sync.WaitGroup{}}
		result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
			SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: workers,
		}, Dependencies{Scorer: scorer, Media: &fakeMedia{duration: 150}, Transcriber: transcriber})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	serial := run(1)
	parallel := run(2)
	normalize := func(records []domain.HighlightClipRecord) []domain.HighlightClipRecord {
		cloned := append([]domain.HighlightClipRecord(nil), records...)
		for index := range cloned {
			cloned[index].RelativePath = ""
		}
		return cloned
	}
	if !reflect.DeepEqual(normalize(serial.Clips), normalize(parallel.Clips)) || !reflect.DeepEqual(serial.Summary, parallel.Summary) || !reflect.DeepEqual(serial.Warnings, parallel.Warnings) {
		t.Fatalf("不同并发的永久产物不等价:\nserial=%+v\nparallel=%+v", serial, parallel)
	}
}

type capturingSaver struct {
	requests []catalog.SaveRequest
}

func (s *capturingSaver) Save(_ context.Context, request catalog.SaveRequest) (catalog.SaveResult, error) {
	s.requests = append(s.requests, request)
	summary := request.Summary
	summary.SavedEvents = len(request.Highlights)
	return catalog.SaveResult{Summary: summary, Warnings: request.Warnings}, nil
}

type failingSaver struct {
	err error
}

func (s failingSaver) Save(context.Context, catalog.SaveRequest) (catalog.SaveResult, error) {
	return catalog.SaveResult{}, s.err
}

func TestAnalysisWorkspaceCleanupOnSuccessFailureAndCancellation(t *testing.T) {
	failure := errors.New("permanent save failed")
	for _, testCase := range []struct {
		name    string
		run     func(context.Context, Options, Dependencies) error
		wantErr error
	}{
		{name: "success", run: func(ctx context.Context, options Options, dependencies Dependencies) error {
			_, err := Analyze(ctx, []domain.Episode{}, options, dependencies)
			return err
		}},
		{name: "failure", wantErr: failure, run: func(ctx context.Context, options Options, dependencies Dependencies) error {
			dependencies.Saver = failingSaver{err: failure}
			_, err := Run(ctx, []domain.Episode{}, options, dependencies)
			return err
		}},
		{name: "cancellation", wantErr: context.Canceled, run: func(ctx context.Context, options Options, dependencies Dependencies) error {
			_, err := Analyze(ctx, []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, options, dependencies)
			return err
		}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			output := t.TempDir()
			permanent := filepath.Join(output, "highlight_catalog.json")
			if err := os.WriteFile(permanent, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if testCase.name == "cancellation" {
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			err := testCase.run(ctx, Options{SourceFolder: t.TempDir(), OutputFolder: output}, Dependencies{
				Scorer: emptyScorer{}, Media: &fakeMedia{duration: 60}, Transcriber: &fakeTranscriber{},
			})
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("run error=%v want %v", err, testCase.wantErr)
			}
			entries, readErr := os.ReadDir(filepath.Join(output, ".myclip_work"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			if len(entries) != 0 {
				t.Fatalf("analysis workspace was not cleaned: %v", entries)
			}
			if contents, readErr := os.ReadFile(permanent); readErr != nil || string(contents) != "keep" {
				t.Fatalf("permanent catalog was modified: contents=%q err=%v", contents, readErr)
			}
		})
	}
}

func TestAnalysisWorkspaceCleanupRejectsMaliciousLink(t *testing.T) {
	output := t.TempDir()
	target := t.TempDir()
	keep := filepath.Join(target, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Analyze(context.Background(), []domain.Episode{}, Options{
		SourceFolder: t.TempDir(), OutputFolder: output,
	}, Dependencies{
		Scorer: emptyScorer{}, Media: &fakeMedia{duration: 60},
		OpenWorkspace: func(output string) (*workspace.Workspace, error) {
			work, err := workspace.Open(output)
			if err != nil {
				return nil, err
			}
			if err := os.Symlink(target, filepath.Join(work.Root(), strings.Repeat("f", 32))); err != nil {
				_ = work.Close()
				t.Skipf("symlinks unavailable: %v", err)
			}
			return work, nil
		},
	})
	if !errors.Is(err, workspace.ErrUnsafePath) {
		t.Fatalf("malicious workspace link was not reported: %v", err)
	}
	if contents, readErr := os.ReadFile(keep); readErr != nil || string(contents) != "keep" {
		t.Fatalf("workspace link target was modified: contents=%q err=%v", contents, readErr)
	}
}

func TestAnalyzeSelectsSourcesWithoutExportOrSave(t *testing.T) {
	mediaClient := &fakeMedia{duration: 150}
	saver := &capturingSaver{}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: 2,
	}, Dependencies{
		Scorer: &orderedScorer{workers: 1, barrier: &sync.WaitGroup{}}, Media: mediaClient, Saver: saver,
		Transcriber: &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
			{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 35, EndSec: 45, Text: "第二句。"},
			{StartSec: 65, EndSec: 75, Text: "第三句。"}, {StartSec: 95, EndSec: 105, Text: "第四句。"},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if mediaClient.exports != 0 || len(saver.requests) != 0 {
		t.Fatalf("pure analysis invoked output: exports=%d saves=%d", mediaClient.exports, len(saver.requests))
	}
	if len(result.Selected) != 3 || result.Summary.SelectedEvents != 3 {
		t.Fatalf("unexpected pure analysis selection: %+v", result)
	}
	for _, selected := range result.Selected {
		if selected.SourcePath != "E01.mp4" || selected.Highlight.ClipPath != "" {
			t.Fatalf("selected source contains exported clip state: %+v", selected)
		}
	}
}

func TestAnalyzeScoringSelectionDisabledRespectsTargetAndCaps(t *testing.T) {
	mediaClient := &fakeMedia{duration: 150}
	scorer := &orderedScorer{workers: 1, barrier: &sync.WaitGroup{}}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: 1,
		ScoringSelectionDisabled: true, Target: 1, MaxHighlightsPerEpisode: 1, MinHighlightsPerEpisode: 1,
	}, Dependencies{
		Scorer: scorer, Media: mediaClient,
		Transcriber: &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
			{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 35, EndSec: 45, Text: "第二句。"},
			{StartSec: 65, EndSec: 75, Text: "第三句。"}, {StartSec: 95, EndSec: 105, Text: "第四句。"},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if scorer.calls != 0 {
		t.Fatalf("关闭评分选择仍调用了评分器: calls=%d", scorer.calls)
	}
	if mediaClient.exports != 0 {
		t.Fatalf("纯分析不应出片: exports=%d", mediaClient.exports)
	}
	if len(result.Selected) != 1 {
		t.Fatalf("直裁未受目标/每集上限约束: %+v", result.Selected)
	}
	for _, selected := range result.Selected {
		if !selected.Highlight.CandidateFallback || selected.Highlight.SourceCut != nil || selected.Highlight.Title != "保底候选" {
			t.Fatalf("直裁候选标记/证据错误: %+v", selected.Highlight)
		}
	}
	summary := result.Summary
	if summary.SelectedEvents != len(result.Selected) || summary.CandidateFallbackEvents != len(result.Selected) {
		t.Fatalf("直裁候选汇总错误: %+v", summary)
	}
	if summary.TargetShortfall != 0 || summary.DuplicateEvents != 0 || summary.LimitedEvents != 3 {
		t.Fatalf("直裁应记上限裁剪且无缺口/去重: %+v", summary)
	}
}

func TestNormalizeOptionsCandidateLimitFollowsSelectionMode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		direct   bool
		expected int
	}{
		{name: "完整评分使用服务器候选上限", direct: false, expected: 1},
		{name: "快速直裁使用每集高光上限", direct: true, expected: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			normalized, err := NormalizeOptions(Options{
				SourceFolder: "src", OutputFolder: "out",
				MinHighlightsPerEpisode: 2, MaxHighlightsPerEpisode: 5,
				MaxCandidatesPerEpisode: 1, ScoringSelectionDisabled: tc.direct,
			})
			if err != nil {
				t.Fatal(err)
			}
			if normalized.MaxCandidatesPerEpisode != tc.expected {
				t.Fatalf("候选每集上限=%d，期望 %d", normalized.MaxCandidatesPerEpisode, tc.expected)
			}
		})
	}
}

func TestNormalizeOptionsDerivesCandidateWindowFromExportBounds(t *testing.T) {
	streamLike := analysis.DefaultOptions()
	streamLike.CandidateMinSec = 10
	streamLike.CandidateTargetSec = 12
	streamLike.CandidateMaxSec = 15
	streamLike.LongShotStepSec = 10
	streamLike.MinCandidateStartGapSec = 5
	shortEvent := analysis.DefaultOptions()
	shortEvent.MaxEventDurationSec = 30
	cases := []struct {
		name                         string
		analysis                     analysis.Options
		disabled                     bool
		min, max                     int
		wantMin, wantTarget, wantMax float64
		wantStep, wantGap            float64
		wantEvent                    float64
	}{
		{name: "评分路径按导出区间推算", analysis: streamLike, disabled: false, min: 3, max: 60, wantMin: 3, wantTarget: 60, wantMax: 60, wantStep: 10, wantGap: 5, wantEvent: 136},
		{name: "直裁路径同规则", analysis: streamLike, disabled: true, min: 20, max: 40, wantMin: 20, wantTarget: 40, wantMax: 40, wantStep: 10, wantGap: 5, wantEvent: 136},
		{name: "窄区间连带钳步长", analysis: streamLike, disabled: false, min: 3, max: 8, wantMin: 3, wantTarget: 8, wantMax: 8, wantStep: 8, wantGap: 5, wantEvent: 136},
		{name: "默认分析参数窄区间钳步长与间隔", analysis: analysis.DefaultOptions(), disabled: false, min: 3, max: 8, wantMin: 3, wantTarget: 8, wantMax: 8, wantStep: 8, wantGap: 8, wantEvent: 136},
		{name: "事件上限抬到导出上限", analysis: shortEvent, disabled: false, min: 3, max: 60, wantMin: 3, wantTarget: 60, wantMax: 60, wantStep: 30, wantGap: 20, wantEvent: 60},
		{name: "900 秒导出上限联动候选与事件", analysis: shortEvent, disabled: false, min: 3, max: 900, wantMin: 3, wantTarget: 900, wantMax: 900, wantStep: 30, wantGap: 20, wantEvent: 900},
		{name: "无导出区间保持配置值", analysis: streamLike, disabled: false, min: 0, max: 0, wantMin: 10, wantTarget: 12, wantMax: 15, wantStep: 10, wantGap: 5, wantEvent: 136},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := Options{
				SourceFolder: "src", OutputFolder: "out", Analysis: tc.analysis,
				AnalysisChain:            domain.AnalysisChainAudioTextV1,
				ScoringSelectionDisabled: tc.disabled, ExportMinDurationSec: tc.min, ExportMaxDurationSec: tc.max,
			}
			options.ExportFPS.Num, options.ExportFPS.Den = 30, 1
			normalized, err := NormalizeOptions(options)
			if err != nil {
				t.Fatal(err)
			}
			got := normalized.Analysis
			if got.CandidateMinSec != tc.wantMin || got.CandidateTargetSec != tc.wantTarget || got.CandidateMaxSec != tc.wantMax ||
				got.LongShotStepSec != tc.wantStep || got.MinCandidateStartGapSec != tc.wantGap || got.MaxEventDurationSec != tc.wantEvent {
				t.Fatalf("候选窗口推算结果错误: min=%g target=%g max=%g step=%g gap=%g event=%g", got.CandidateMinSec, got.CandidateTargetSec, got.CandidateMaxSec, got.LongShotStepSec, got.MinCandidateStartGapSec, got.MaxEventDurationSec)
			}
			again, err := NormalizeOptions(normalized)
			if err != nil || !reflect.DeepEqual(again, normalized) {
				t.Fatalf("推算后归一化不再幂等: err=%v", err)
			}
		})
	}
}

func TestAnalyzePropagatesAnalysisOptions(t *testing.T) {
	analysisOptions := analysis.DefaultOptions()
	analysisOptions.CandidateMinSec = 50
	analysisOptions.CandidateTargetSec = 50
	analysisOptions.CandidateMaxSec = 50
	analysisOptions.LongShotStepSec = 50
	analysisOptions.MinCandidateStartGapSec = 50
	analysisOptions.MaxLeadSec = 0
	analysisOptions.MaxTrailSec = 0
	scorer := &orderedScorer{workers: 1, barrier: &sync.WaitGroup{}}
	result, err := Analyze(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), CandidateWorkers: 1, Analysis: analysisOptions,
	}, Dependencies{
		Scorer: scorer, Media: &fakeMedia{duration: 150},
		Transcriber: &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
			{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 55, EndSec: 65, Text: "第二句。"},
			{StartSec: 85, EndSec: 90, Text: "上下文。"}, {StartSec: 105, EndSec: 115, Text: "第四句。"},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if scorer.calls != 3 || len(result.Selected) != 3 {
		t.Fatalf("非默认候选窗口未生效: calls=%d selected=%+v", scorer.calls, result.Selected)
	}
	for index, expected := range [][2]float64{{5, 15}, {55, 65}, {105, 115}} {
		highlight := result.Selected[index].Highlight
		if highlight.StartSec != expected[0] || highlight.EndSec != expected[1] {
			t.Fatalf("非默认安全余量未生效: index=%d highlight=%+v", index, highlight)
		}
	}
}

func TestScanWarningsReachPermanentSaver(t *testing.T) {
	saver := &capturingSaver{}
	scanWarnings := []string{"忽略无法识别集数的文件"}
	result, err := Run(context.Background(), nil, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(),
	}, Dependencies{
		Saver: saver,
		Scan: func(string) ([]domain.Episode, []string, error) {
			return []domain.Episode{}, scanWarnings, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(saver.requests) != 1 {
		t.Fatalf("保存次数错误: %d", len(saver.requests))
	}
	if len(saver.requests[0].Warnings) == 0 || saver.requests[0].Warnings[0] != scanWarnings[0] {
		t.Fatalf("扫描警告未传给永久保存器: %+v", saver.requests[0].Warnings)
	}
	if !reflect.DeepEqual(result.Warnings, saver.requests[0].Warnings) {
		t.Fatalf("返回警告与保存警告不一致: result=%v saved=%v", result.Warnings, saver.requests[0].Warnings)
	}
}

func TestPipelineWithoutAIDoesNotStartMediaOrTranscription(t *testing.T) {
	transcriber := &fakeTranscriber{}
	result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "missing.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(),
	}, Dependencies{Transcriber: transcriber})
	if err != nil {
		t.Fatal(err)
	}
	if transcriber.calls != 0 || result.Summary.PreparationFailure != "ai_unavailable" || result.Summary.UnprocessedEpisodes != 1 {
		t.Fatalf("AI 缺失预检失败: calls=%d result=%+v", transcriber.calls, result)
	}
	if _, err := os.Stat(result.SummaryPath); err != nil {
		t.Fatalf("准备诊断未保存: %v", err)
	}
}

func TestSingleEpisodeFailureDoesNotStopOthers(t *testing.T) {
	output := t.TempDir()
	mediaClient := &failingEpisodeMedia{fakeMedia: fakeMedia{duration: 60}}
	transcriber := &fakeTranscriber{result: domain.Transcript{
		Source: "sidecar:test", Items: []domain.TranscriptItem{{StartSec: 5, EndSec: 15, Text: "完整台词。"}},
	}}
	scorer := &orderedScorer{barrier: &sync.WaitGroup{}}
	episodes := []domain.Episode{{EpisodeNumber: 1, VideoPath: "bad.mp4"}, {EpisodeNumber: 2, VideoPath: "good.mp4"}}
	result, err := Run(context.Background(), episodes, Options{SourceFolder: t.TempDir(), OutputFolder: output, CandidateWorkers: 1}, Dependencies{
		Scorer: scorer, Media: mediaClient, Transcriber: transcriber,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.EpisodeFailures != 1 || result.Summary.ProcessedEpisodes != 1 || result.Summary.SavedEvents != 1 || len(result.EpisodeErrors) != 1 {
		t.Fatalf("单集故障隔离错误: %+v", result)
	}
}

type failingEpisodeMedia struct {
	fakeMedia
}

func (f *failingEpisodeMedia) Duration(_ context.Context, path string) (float64, error) {
	if path == "bad.mp4" {
		return 0, errors.New("broken video")
	}
	return f.duration, nil
}

func TestPipelineTargetLimitsExportsAndReportsShortfall(t *testing.T) {
	for _, tt := range []struct {
		name          string
		target        int
		wantSelected  int
		wantShortfall int
	}{
		{name: "global target limits export", target: 1, wantSelected: 1},
		{name: "insufficient qualified events", target: 5, wantSelected: 3, wantShortfall: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			saver := &capturingSaver{}
			transcriber := &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{
				{StartSec: 5, EndSec: 15, Text: "第一句。"}, {StartSec: 35, EndSec: 45, Text: "第二句。"},
				{StartSec: 65, EndSec: 75, Text: "第三句。"}, {StartSec: 95, EndSec: 105, Text: "第四句。"},
			}}}
			result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
				SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), Target: tt.target, CandidateWorkers: 1,
			}, Dependencies{
				Scorer: &orderedScorer{workers: 1, barrier: &sync.WaitGroup{}}, Media: &fakeMedia{duration: 150},
				Transcriber: transcriber, Saver: saver,
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Summary.SelectedEvents != tt.wantSelected || result.Summary.TargetShortfall != tt.wantShortfall || result.Summary.SavedEvents != tt.wantSelected {
				t.Fatalf("target summary = %+v", result.Summary)
			}
			if len(result.Highlights) != tt.wantSelected || len(saver.requests) != 1 || len(saver.requests[0].Highlights) != tt.wantSelected {
				t.Fatalf("exports were not globally limited: highlights=%d requests=%+v", len(result.Highlights), saver.requests)
			}
			if tt.wantShortfall > 0 && !strings.Contains(strings.Join(result.Warnings, "\n"), "缺少 2 个") {
				t.Fatalf("target shortfall warning missing: %v", result.Warnings)
			}
		})
	}
}

type emptyScorer struct{}

func (emptyScorer) ScoreEvents(context.Context, scoring.ScoringRequest) ([]*scoring.RawEvent, error) {
	return []*scoring.RawEvent{}, nil
}

func TestPipelineClassifiesReviewedZeroOutput(t *testing.T) {
	saver := &capturingSaver{}
	result, err := Run(context.Background(), []domain.Episode{{EpisodeNumber: 1, VideoPath: "E01.mp4"}}, Options{
		SourceFolder: t.TempDir(), OutputFolder: t.TempDir(), Target: 2, CandidateWorkers: 1,
	}, Dependencies{
		Scorer: emptyScorer{}, Media: &fakeMedia{duration: 30}, Saver: saver,
		Transcriber: &fakeTranscriber{result: domain.Transcript{Source: "sidecar:test", Items: []domain.TranscriptItem{{StartSec: 5, EndSec: 15, Text: "完整台词。"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Summary.ZeroOutput || result.Summary.PreparationFailure != "" || result.Summary.CandidatesWithoutEvents != 1 || result.Summary.TargetShortfall != 2 {
		t.Fatalf("zero-output summary = %+v", result.Summary)
	}
	if len(saver.requests) != 1 || len(saver.requests[0].Highlights) != 0 {
		t.Fatalf("zero output produced clips: %+v", saver.requests)
	}
}
