package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/duration"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
)

type Options struct {
	TaskID                  string
	SourceFolder            string
	OutputFolder            string
	Target                  int
	CandidateWorkers        int
	MinHighlightScore       float64
	MinCompletenessScore    float64
	MinHighlightsPerEpisode int
	MaxHighlightsPerEpisode int
	// MaxCandidatesPerEpisode is the server recall cap for scored selection.
	// Direct-cut selection instead uses MaxHighlightsPerEpisode because every
	// recalled candidate is also a final highlight; its minimum stays governed
	// by MinHighlightsPerEpisode and the shared episode-floor policy.
	MaxCandidatesPerEpisode int
	// ScoringSelectionDisabled skips llama scoring and admits every candidate
	// window as an unscored direct-cut highlight. Transcription still runs to
	// generate candidates. The global target, per-episode limits and dedup remain
	// active. The zero value keeps the normal scoring-selection route.
	ScoringSelectionDisabled bool
	Analysis                 analysis.Options
	// Stream tunes stable-prefix publication for audio_text_stream_v1 only.
	// The zero value selects transcript.DefaultStreamOptions via WithDefaults.
	Stream transcript.StreamOptions
	// AudioAnalysis tunes deterministic local signal analysis for versioned
	// chains. The zero value selects audio.DefaultAnalysisOptions.
	AudioAnalysis audio.AnalysisOptions
	// AnalysisChain is explicit for new snapshots. The zero value retains the
	// legacy contact-sheet path for existing callers and complete old snapshots.
	AnalysisChain        domain.AnalysisChain
	LocalVisionAvailable bool
	// RequireLocalVision rejects visual review failures instead of retaining text-only events.
	RequireLocalVision bool
	// ExportDurationSec opts into fixed-duration planning; zero preserves legacy review.
	ExportDurationSec    int
	ExportMinDurationSec int
	ExportMaxDurationSec int
	ExportFPS            duration.FrameRate
}

type ProgressFunc func(message string, percent int)

type Stage string

const (
	StagePrepare      Stage = "highlight_prepare"
	StageTranscribe   Stage = "highlight_transcribe"
	StageRecall       Stage = "highlight_recall"
	StageScore        Stage = "highlight_score"
	StageSelect       Stage = "highlight_select"
	StageSourceExport Stage = "highlight_source_export"
)

type StageProgressFunc func(stage Stage, message string, percent int)

// LogFunc receives one info-level line per scored candidate; direct-cut candidates carry no score and emit none.
type LogFunc func(message string)

type ClipSaver interface {
	Save(context.Context, catalog.SaveRequest) (catalog.SaveResult, error)
}

type Dependencies struct {
	Scorer             scoring.Scorer
	LocalVision        scoring.Scorer
	VisionEnabled      bool
	Media              media.Client
	AudioPreparer      audio.AudioPreparer
	AudioAnalyzer      audio.Analyzer
	Transcriber        transcript.Transcriber
	TranscriberFactory func(workDir string) transcript.Transcriber
	// StreamingTranscriberFactory creates one native streaming transcriber per
	// episode working directory. It is required by audio_text_stream_v1 only.
	StreamingTranscriberFactory func(episodeDir string) transcript.StreamingTranscriber
	// RecoverStreaming verifies the center and replaces the task session without changing frozen bindings.
	RecoverStreaming func(context.Context) error
	// Zero selects the VRAM-bounded worker count; positive values are test overrides.
	StreamTranscriptionWorkers int
	Saver                      ClipSaver
	Scan                       func(string) ([]domain.Episode, []string, error)
	OpenWorkspace              func(string) (*workspace.Workspace, error)
	Progress                   ProgressFunc
	StageProgress              StageProgressFunc
	Log                        LogFunc
}

// SelectedSource associates a globally selected highlight with its original
// episode file. It describes analysis only; no clip has been exported.
type SelectedSource struct {
	Highlight  domain.HighlightSegment
	SourcePath string
}

// AnalysisResult is the output of selection without raw export or permanent
// saves. Temporary transcription and contact-sheet files are removed before return.
type AnalysisResult struct {
	Selected      []SelectedSource
	Warnings      []string
	EpisodeErrors []string
	Summary       domain.AnalysisSummary
}

type Result struct {
	Highlights         []domain.HighlightSegment
	Clips              []domain.HighlightClipRecord
	Warnings           []string
	EpisodeErrors      []string
	Summary            domain.AnalysisSummary
	ManifestPath       string
	SummaryPath        string
	HighlightSetFolder string
}

type candidateResult struct {
	evaluation  domain.CandidateEvaluation
	diagnostics []string
}

// candidateScoreMessage takes a 1-based candidateNumber so the line matches the
// "候选 N 审核中" progress message the user already sees. 逐事件明细只留在 summary
// JSON，运行日志给结论。
func candidateScoreMessage(episodeNumber, candidateNumber int, candidate domain.CandidateSegment, evaluation domain.CandidateEvaluation) string {
	prefix := fmt.Sprintf("第 %d 集候选 %d 评分 [%.1f-%.1fs]", episodeNumber, candidateNumber, candidate.StartSec, candidate.EndSec)
	if evaluation.Failure != "" {
		text := candidateFailureText(evaluation.Failure)
		if evaluation.FailureDiagnostic != nil && evaluation.FailureDiagnostic.Code != "" {
			text += "：" + evaluation.FailureDiagnostic.Code
		}
		return prefix + "：失败（" + text + "）"
	}
	var parts []string
	if len(evaluation.Decisions) == 0 {
		parts = append(parts, "AI 未返回事件")
	} else {
		var labels []string
		counts := make(map[string]int)
		for _, decision := range evaluation.Decisions {
			label := candidateOutcomeText(decision.Outcome)
			if counts[label] == 0 {
				labels = append(labels, label)
			}
			counts[label]++
		}
		verdicts := make([]string, 0, len(labels))
		for _, label := range labels {
			verdicts = append(verdicts, fmt.Sprintf("%s %d", label, counts[label]))
		}
		parts = append(parts, fmt.Sprintf("%d 事件（%s）", len(evaluation.Decisions), strings.Join(verdicts, "，")))
	}
	accepted := fmt.Sprintf("入选 %d 条", len(evaluation.Highlights))
	if len(evaluation.FallbackHighlights) > 0 {
		accepted += fmt.Sprintf("，保底备选 %d 条", len(evaluation.FallbackHighlights))
	}
	parts = append(parts, accepted)
	return prefix + "：" + strings.Join(parts, "；")
}

func candidateOutcomeText(outcome string) string {
	switch outcome {
	case "accepted":
		return "达标"
	case "low_score":
		return "高光分不足"
	case "incomplete":
		return "完整度不足"
	case "ai_excluded":
		return "AI 排除"
	case "invalid_event":
		return "事件无效"
	case "boundary_error":
		return "边界不安全"
	case "highlight_export_unachievable":
		return "无可行导出区间"
	default:
		return outcome
	}
}

func candidateFailureText(failure string) string {
	switch failure {
	case "ai_error":
		return "AI 精评失败"
	case "ai_unavailable":
		return "AI 不可用"
	case "local_vision_unavailable":
		return "本地视觉不可用"
	case "local_vision_failed":
		return "本地视觉失败"
	case "audio_features_invalid":
		return "音频特征无效"
	case "invalid_scoring_request":
		return "评分请求无效"
	case "invalid_options":
		return "配置无效"
	case "missing_transcript":
		return "缺少转写"
	default:
		return failure
	}
}

type pendingExport struct {
	highlight  domain.HighlightSegment
	sourcePath string
}

type analysisState struct {
	result   AnalysisResult
	pending  []pendingExport
	work     *workspace.Workspace
	task     *workspace.Task
	progress *progressTracker
}

func (s *analysisState) close() error {
	if s.work == nil {
		return nil
	}
	err := s.work.Close()
	s.work = nil
	return err
}

// Analyze scans, transcribes, reviews, deduplicates and selects highlights
// without exporting raw clips or invoking a permanent saver.
func Analyze(ctx context.Context, episodes []domain.Episode, options Options, dependencies Dependencies) (result AnalysisResult, returnErr error) {
	options, episodes, warnings, err := prepareAnalysis(episodes, options, dependencies)
	if err != nil {
		return AnalysisResult{}, err
	}
	state, err := analyze(ctx, episodes, options, dependencies, warnings)
	if err != nil {
		return AnalysisResult{}, err
	}
	defer func() {
		returnErr = errors.Join(returnErr, state.close())
	}()
	if state.result.Summary.PreparationFailure == "" {
		state.progress.report(StageSelect, "分析完成", 100)
	}
	return state.result, nil
}

// Run retains the legacy behavior: analysis is followed by temporary raw clip
// export and permanent Saver output. New task executors should use plan instead.
func Run(ctx context.Context, episodes []domain.Episode, options Options, dependencies Dependencies) (returnResult Result, returnErr error) {
	options, episodes, warnings, err := prepareAnalysis(episodes, options, dependencies)
	if err != nil {
		return Result{}, err
	}
	saver, err := dependencies.saver(options.OutputFolder)
	if err != nil {
		return Result{}, err
	}
	state, err := analyze(ctx, episodes, options, dependencies, warnings)
	if err != nil {
		return Result{}, err
	}
	defer func() {
		returnErr = errors.Join(returnErr, state.close())
	}()

	analysisResult := state.result
	result := Result{
		Warnings: analysisResult.Warnings, EpisodeErrors: analysisResult.EpisodeErrors,
		Summary: analysisResult.Summary,
	}
	if state.task == nil {
		state.progress.report(StageSelect, "分析完成", 100)
		saved, saveErr := saver.Save(ctx, catalog.SaveRequest{
			SourceFolder: options.SourceFolder, Warnings: result.Warnings, Summary: result.Summary,
		})
		if saveErr != nil {
			return Result{}, saveErr
		}
		return resultFromSave(result, saved), nil
	}

	summary := analysisResult.Summary
	exported := make([]domain.HighlightSegment, 0, len(analysisResult.Selected))
	used := make([]bool, len(analysisResult.Selected))
	selectedIndex := 0
	for _, current := range state.pending {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		match := -1
		for index, candidate := range analysisResult.Selected {
			if !used[index] && reflect.DeepEqual(candidate.Highlight, current.highlight) {
				match = index
				break
			}
		}
		if match < 0 {
			continue
		}
		used[match] = true
		selectedIndex++
		exportPercent := 96
		if len(state.pending) > 0 {
			exportPercent += selectedIndex * 4 / len(state.pending)
		}
		state.progress.report(StageSourceExport, fmt.Sprintf("正在导出第 %d 个高光母版", selectedIndex), exportPercent)
		episodeDir := filepath.Join(state.task.Dir(), fmt.Sprintf("E%03d", current.highlight.EpisodeNumber))
		outputPath := filepath.Join(episodeDir, fmt.Sprintf("clip_%03d.mp4", selectedIndex))
		if err := dependencies.Media.ExportClip(ctx, media.ExportRequest{
			SourcePath: current.sourcePath, OutputPath: outputPath,
			SourceCut: current.highlight.SourceCut, SourceVersion: cutSourceVersion(current.highlight.SourceCut),
			StartSec: current.highlight.StartSec, EndSec: current.highlight.EndSec,
		}); err != nil {
			summary.ExportFailedEvents++
			result.Warnings = append(result.Warnings, fmt.Sprintf("第 %d 集片段导出失败：已跳过该候选", current.highlight.EpisodeNumber))
			continue
		}
		current.highlight.ClipPath = outputPath
		exported = append(exported, current.highlight)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	result.Summary = summary
	saved, err := saver.Save(ctx, catalog.SaveRequest{
		SourceFolder: options.SourceFolder, Highlights: exported,
		Warnings: result.Warnings, EpisodeErrors: result.EpisodeErrors, Summary: summary,
	})
	if err != nil {
		return Result{}, err
	}
	result = resultFromSave(result, saved)
	result.Highlights = exported
	if err := catalog.WriteJSONAtomic(filepath.Join(state.task.Dir(), "internal_report.json"), map[string]any{
		"analysis_summary": result.Summary, "warnings": result.Warnings, "episode_errors": result.EpisodeErrors,
	}); err != nil {
		return Result{}, err
	}
	state.progress.report(StageSourceExport, "高光母版导出完成", 100)
	return result, nil
}

func prepareAnalysis(episodes []domain.Episode, options Options, dependencies Dependencies) (Options, []domain.Episode, []string, error) {
	if err := validateExportOptions(options); err != nil {
		return Options{}, nil, nil, err
	}
	if err := validateAnalysisRoute(options, dependencies); err != nil {
		return Options{}, nil, nil, err
	}
	options, err := normalizeOptions(options)
	if err != nil {
		return Options{}, nil, nil, err
	}
	if episodes != nil {
		return options, episodes, nil, nil
	}
	scan := dependencies.Scan
	if scan == nil {
		scan = episode.Scan
	}
	scanned, warnings, err := scan(options.SourceFolder)
	if err != nil {
		return Options{}, nil, nil, err
	}
	return options, scanned, warnings, nil
}

func analyze(ctx context.Context, episodes []domain.Episode, options Options, dependencies Dependencies, initialWarnings []string) (state analysisState, returnErr error) {
	summary := domain.NewAnalysisSummary(len(episodes), options.MinHighlightScore, options.MinCompletenessScore)
	summary.Target = options.Target
	state.result = AnalysisResult{
		Selected: []SelectedSource{}, Warnings: append([]string{}, initialWarnings...),
		EpisodeErrors: []string{}, Summary: summary,
	}
	state.progress = &progressTracker{callback: dependencies.Progress, stageCallback: dependencies.StageProgress}
	state.progress.report(StagePrepare, "高光分析准备", 0)
	if dependencies.Scorer == nil && !options.ScoringSelectionDisabled {
		summary.PreparationFailure = "ai_unavailable"
		summary.UnprocessedEpisodes = len(episodes)
		state.result.Warnings = append(state.result.Warnings, "AI 未配置：未启动转写，也未导出未经审核的候选")
		state.result.Summary = summary
		return state, nil
	}
	if dependencies.Media == nil {
		return analysisState{}, fmt.Errorf("媒体客户端未配置")
	}
	openWorkspace := dependencies.OpenWorkspace
	if openWorkspace == nil {
		openWorkspace = workspace.Open
	}
	work, err := openWorkspace(options.OutputFolder)
	if err != nil {
		return analysisState{}, err
	}
	state.work = work
	defer func() {
		if returnErr != nil {
			returnErr = errors.Join(returnErr, work.Close())
		}
	}()
	task, err := work.NewTask()
	if err != nil {
		return analysisState{}, err
	}
	state.task = task
	if dependencies.AudioPreparer != nil {
		dependencies.AudioPreparer = audio.NewEpisodeCache(dependencies.AudioPreparer)
	}

	pending := make([]pendingExport, 0)
	totalEpisodes := len(episodes)
	for episodeIndex, currentEpisode := range episodes {
		if err := ctx.Err(); err != nil {
			return analysisState{}, err
		}
		basePercent := 0
		if totalEpisodes > 0 {
			basePercent = episodeIndex * 95 / totalEpisodes
		}
		state.progress.report(StagePrepare, fmt.Sprintf("正在准备第 %d 集", currentEpisode.EpisodeNumber), basePercent)
		episodeDir := filepath.Join(task.Dir(), fmt.Sprintf("E%03d", currentEpisode.EpisodeNumber))
		if err := os.MkdirAll(episodeDir, 0o700); err != nil {
			summary.EpisodeFailures++
			state.result.EpisodeErrors = append(state.result.EpisodeErrors, fmt.Sprintf("第 %d 集分析失败：创建工作目录失败", currentEpisode.EpisodeNumber))
			continue
		}
		var duration float64
		var currentTranscript domain.Transcript
		var candidates []domain.CandidateSegment
		var audioCandidates []analysis.AudioCandidate
		var episodeAudio audio.AudioAnalysis
		var fatal bool
		if options.AnalysisChain == domain.AnalysisChainAudioTextV1 {
			prepared, failed := prepareAudioTextEpisode(ctx, currentEpisode, episodeDir, options, dependencies, &state.result, &summary, state.progress, basePercent)
			duration, currentTranscript = prepared.duration, prepared.transcript
			audioCandidates, episodeAudio = prepared.candidates, prepared.audio
			candidates, fatal = audioCandidateSegments(audioCandidates), failed
		} else {
			duration, currentTranscript, candidates, fatal = prepareEpisode(ctx, currentEpisode, episodeDir, options, dependencies, &state.result, &summary, state.progress, basePercent)
		}
		if err := ctx.Err(); err != nil {
			return analysisState{}, err
		}
		if fatal {
			continue
		}
		summary.ProcessedEpisodes++
		if len(candidates) == 0 {
			continue
		}
		episodeHighlights := make([]domain.HighlightSegment, 0)
		if options.ScoringSelectionDisabled {
			summary.Candidates += len(candidates)
			// Scoring selection is off: every candidate window becomes an unscored
			// direct-cut highlight. No review, no safe-cut planning, no floor logic.
			for _, candidate := range candidates {
				episodeHighlights = append(episodeHighlights, candidateFallbackHighlight(candidate))
			}
		} else {
			completed := 0
			var completedMu sync.Mutex
			onCandidateComplete := func() {
				completedMu.Lock()
				completed++
				current := completed
				completedMu.Unlock()
				percent := basePercent + 1
				if totalEpisodes > 0 {
					percent = (episodeIndex*95 + current*95/len(candidates)) / totalEpisodes
				}
				state.progress.report(StageScore, fmt.Sprintf("第 %d 集候选 %d/%d 审核完成", currentEpisode.EpisodeNumber, current, len(candidates)), percent)
			}
			var evaluations []candidateResult
			if options.AnalysisChain == domain.AnalysisChainAudioTextV1 {
				evaluations = evaluateAudioTextCandidates(ctx, currentEpisode, episodeDir, currentTranscript, audioCandidates, episodeAudio, duration, options, dependencies, onCandidateComplete)
			} else {
				evaluations = evaluateCandidates(ctx, currentEpisode, currentTranscript, candidates, duration, episodeDir, options, dependencies, onCandidateComplete)
			}
			if err := ctx.Err(); err != nil {
				return analysisState{}, err
			}
			for index, candidate := range candidates {
				current := evaluations[index]
				if dependencies.Log != nil {
					dependencies.Log(candidateScoreMessage(currentEpisode.EpisodeNumber, index+1, candidate, current.evaluation))
				}
				summary.Record(currentEpisode.EpisodeNumber, index, candidate, current.evaluation)
				for _, diagnostic := range current.diagnostics {
					state.result.Warnings = append(state.result.Warnings, fmt.Sprintf("第 %d 集候选 %d：%s", currentEpisode.EpisodeNumber, index+1, diagnostic))
				}
				episodeHighlights = append(episodeHighlights, current.evaluation.Highlights...)
			}
			var candidateFallbacks int
			episodeHighlights, candidateFallbacks = topUpEpisodeMinimum(episodeHighlights, evaluations, candidates, options)
			summary.CandidateFallbackEvents += candidateFallbacks
		}
		for _, currentHighlight := range episodeHighlights {
			pending = append(pending, pendingExport{highlight: currentHighlight, sourcePath: currentEpisode.VideoPath})
		}
	}

	var selected []domain.HighlightSegment
	target := options.Target
	if target == 0 {
		target = len(pending)
	}
	var duplicates, limited int
	selected, duplicates, limited = analysis.SelectGlobalWithEpisodeMinimum(highlightsFromPending(pending), options.MaxHighlightsPerEpisode, options.MinHighlightsPerEpisode, target, options.Analysis)
	summary.DuplicateEvents += duplicates
	summary.LimitedEvents += limited
	summary.SelectedEvents = len(selected)
	if options.ScoringSelectionDisabled {
		for _, highlight := range selected {
			if highlight.CandidateFallback {
				summary.CandidateFallbackEvents++
			}
		}
	}
	if options.Target > len(selected) {
		summary.TargetShortfall = options.Target - len(selected)
		state.result.Warnings = append(state.result.Warnings, fmt.Sprintf("合格高光不足目标，缺少 %d 个；不会重复或未审核补足", options.Target-len(selected)))
	}
	if options.MinHighlightsPerEpisode > 0 {
		perEpisode := map[int]int{}
		for _, highlight := range selected {
			perEpisode[highlight.EpisodeNumber]++
		}
		for _, currentEpisode := range episodes {
			if missing := options.MinHighlightsPerEpisode - perEpisode[currentEpisode.EpisodeNumber]; missing > 0 {
				state.result.Warnings = append(state.result.Warnings, fmt.Sprintf("第 %d 集合格高光不足每集保底，缺少 %d 个", currentEpisode.EpisodeNumber, missing))
			}
		}
	}
	state.result.Selected = associateSources(selected, pending)
	state.pending = pending
	summary.ZeroOutput = len(selected) == 0 && summary.PreparationFailure == ""
	if len(episodes) > 0 && summary.ProcessedEpisodes == 0 {
		summary.PreparationFailure = "all_episodes_failed"
		summary.ZeroOutput = false
	}
	state.result.Summary = summary
	state.progress.report(StageSelect, fmt.Sprintf("已选取 %d 个高光", len(selected)), 96)
	return state, nil
}

// topUpEpisodeMinimum appends threshold-rejected but safely resolved fallback
// highlights until the episode reaches its configured minimum guarantee.
// Accepted highlights keep priority; fallbacks are score-ordered and deduped.
// When those are exhausted it falls back to raw candidate windows cut directly
// without scoring or safe-cut planning, returning how many such windows it added.
func topUpEpisodeMinimum(accepted []domain.HighlightSegment, evaluations []candidateResult, candidates []domain.CandidateSegment, options Options) ([]domain.HighlightSegment, int) {
	if options.MinHighlightsPerEpisode <= 0 || len(accepted) >= options.MinHighlightsPerEpisode {
		return accepted, 0
	}
	fallbacks := make([]domain.HighlightSegment, 0)
	for _, current := range evaluations {
		fallbacks = append(fallbacks, current.evaluation.FallbackHighlights...)
	}
	sort.SliceStable(fallbacks, func(i, j int) bool { return fallbacks[i].FinalScore > fallbacks[j].FinalScore })
	for _, fallback := range fallbacks {
		if len(accepted) >= options.MinHighlightsPerEpisode {
			break
		}
		if duplicateAgainst(accepted, fallback, options.Analysis.DuplicateOverlapRatio) {
			continue
		}
		accepted = append(accepted, fallback)
	}
	candidateFallbacks := 0
	for _, candidate := range candidates {
		if len(accepted) >= options.MinHighlightsPerEpisode {
			break
		}
		fallback := candidateFallbackHighlight(candidate)
		if duplicateAgainst(accepted, fallback, options.Analysis.DuplicateOverlapRatio) {
			continue
		}
		accepted = append(accepted, fallback)
		candidateFallbacks++
	}
	return accepted, candidateFallbacks
}

func duplicateAgainst(accepted []domain.HighlightSegment, candidate domain.HighlightSegment, overlapRatio float64) bool {
	for _, previous := range accepted {
		if analysis.SameEpisodeDuplicateWithRatio(candidate, previous, overlapRatio) {
			return true
		}
	}
	return false
}

func associateSources(selected []domain.HighlightSegment, pending []pendingExport) []SelectedSource {
	used := make([]bool, len(pending))
	result := make([]SelectedSource, 0, len(selected))
	for _, highlight := range selected {
		for index, candidate := range pending {
			if used[index] || !reflect.DeepEqual(highlight, candidate.highlight) {
				continue
			}
			used[index] = true
			result = append(result, SelectedSource{Highlight: highlight, SourcePath: candidate.sourcePath})
			break
		}
	}
	return result
}

func highlightsFromPending(pending []pendingExport) []domain.HighlightSegment {
	highlights := make([]domain.HighlightSegment, 0, len(pending))
	for _, current := range pending {
		highlights = append(highlights, current.highlight)
	}
	return highlights
}

func prepareEpisode(ctx context.Context, currentEpisode domain.Episode, episodeDir string, options Options, dependencies Dependencies, result *AnalysisResult, summary *domain.AnalysisSummary, progress *progressTracker, basePercent int) (float64, domain.Transcript, []domain.CandidateSegment, bool) {
	fail := func(err error) (float64, domain.Transcript, []domain.CandidateSegment, bool) {
		summary.EpisodeFailures++
		result.EpisodeErrors = append(result.EpisodeErrors, fmt.Sprintf("第 %d 集分析失败：%v", currentEpisode.EpisodeNumber, err))
		return 0, domain.Transcript{}, nil, true
	}
	duration, err := dependencies.Media.Duration(ctx, currentEpisode.VideoPath)
	if err != nil || !domain.Finite(duration) || duration <= 0 {
		if err == nil {
			err = fmt.Errorf("视频时长无效")
		}
		return fail(err)
	}
	var prepared *audio.PreparedAudio
	if dependencies.AudioPreparer != nil {
		current, prepareErr := dependencies.AudioPreparer.Prepare(ctx, audio.AudioPrepareRequest{
			SourceVideoPath: currentEpisode.VideoPath, EpisodeNumber: currentEpisode.EpisodeNumber,
			TaskTempDir: filepath.Dir(episodeDir), MediaDurationSec: duration, Format: audio.AnalysisFormat(),
		})
		if prepareErr != nil {
			return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.ClassifyFailure(prepareErr), prepareErr))
		}
		if validateErr := current.Validate(); validateErr != nil {
			return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.ClassifyFailure(validateErr), validateErr))
		}
		prepared = &current
		if dependencies.AudioAnalyzer != nil {
			if _, analyzeErr := dependencies.AudioAnalyzer.Analyze(ctx, current); analyzeErr != nil {
				return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.FailureAnalysis, analyzeErr))
			}
		}
	}
	currentTranscriber := dependencies.Transcriber
	if dependencies.TranscriberFactory != nil {
		currentTranscriber = dependencies.TranscriberFactory(episodeDir)
	}
	if currentTranscriber == nil {
		return fail(fmt.Errorf("转写器未配置"))
	}
	progress.report(StageTranscribe, fmt.Sprintf("第 %d 集转写中", currentEpisode.EpisodeNumber), basePercent)
	var currentTranscript domain.Transcript
	if prepared != nil {
		if audioTranscriber, ok := currentTranscriber.(transcript.PreparedAudioTranscriber); ok {
			currentTranscript, err = audioTranscriber.TranscribeWithAudio(ctx, currentEpisode, *prepared, nil)
		} else {
			currentTranscript, err = currentTranscriber.Transcribe(ctx, currentEpisode, nil)
		}
	} else {
		currentTranscript, err = currentTranscriber.Transcribe(ctx, currentEpisode, nil)
	}
	if err != nil {
		return fail(fmt.Errorf("转写失败: %w", err))
	}
	if prepared != nil {
		if timelineErr := audio.ValidateTimeline(*prepared, duration, currentTranscript); timelineErr != nil {
			return fail(audio.WrapPreparationError(currentEpisode.EpisodeNumber, audio.FailureTimeline, timelineErr))
		}
	}
	progress.report(StageRecall, fmt.Sprintf("第 %d 集候选召回中", currentEpisode.EpisodeNumber), basePercent)
	boundaries, err := dependencies.Media.SceneBoundaries(ctx, currentEpisode.VideoPath, duration)
	if err != nil || len(boundaries) <= 2 {
		result.Warnings = append(result.Warnings, fmt.Sprintf("第 %d 集：镜头检测不可用或边界不足，已采用 60 秒等分兜底，仍需 AI 审核", currentEpisode.EpisodeNumber))
		boundaries, err = analysis.BuildFallbackBoundariesWithOptions(duration, options.Analysis)
		if err != nil {
			return fail(err)
		}
	}
	candidates, err := analysis.BuildCandidatesWithOptions(currentEpisode.EpisodeNumber, duration, boundaries, options.Analysis)
	if err != nil {
		return fail(err)
	}
	return duration, currentTranscript, candidates, false
}

func evaluateCandidates(ctx context.Context, currentEpisode domain.Episode, currentTranscript domain.Transcript, candidates []domain.CandidateSegment, duration float64, episodeDir string, options Options, dependencies Dependencies, onCandidateComplete func()) []candidateResult {
	results := make([]candidateResult, len(candidates))
	jobs := make(chan int, len(candidates))
	for index := range candidates {
		jobs <- index
	}
	close(jobs)
	workers := options.CandidateWorkers
	if workers > len(candidates) {
		workers = len(candidates)
	}
	var wait sync.WaitGroup
	wait.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer wait.Done()
			for index := range jobs {
				if ctx.Err() != nil {
					return
				}
				candidate := candidates[index]
				diagnostics := []string{}
				sheetPath := media.ContactSheetPath(filepath.Dir(episodeDir), currentEpisode.EpisodeNumber, index)
				if err := dependencies.Media.ContactSheet(ctx, media.SheetRequest{
					SourcePath: currentEpisode.VideoPath, OutputPath: sheetPath,
					StartSec: candidate.StartSec, EndSec: candidate.EndSec,
				}); err != nil {
					diagnostics = append(diagnostics, "拼版生成失败，未提供视觉输入")
				}
				results[index] = candidateResult{
					evaluation: analysis.EvaluateCandidateWithOptions(ctx, candidate, currentTranscript, dependencies.Scorer, analysis.EvaluationOptions{
						TaskID: options.TaskID, RequestID: fmt.Sprintf("%s-E%03d-C%04d", options.TaskID, currentEpisode.EpisodeNumber, index), CandidateIndex: index,
						MinHighlightScore: options.MinHighlightScore, MinCompletenessScore: options.MinCompletenessScore,
						VideoDurationSec: duration, VisionEnabled: dependencies.VisionEnabled,
						ContactSheetPath: sheetPath, Diagnostics: &diagnostics,
					}, options.Analysis),
					diagnostics: diagnostics,
				}
				if onCandidateComplete != nil {
					onCandidateComplete()
				}
			}
		}()
	}
	wait.Wait()
	return results
}

func (d Dependencies) saver(outputFolder string) (ClipSaver, error) {
	if d.Saver != nil {
		return d.Saver, nil
	}
	probe := catalog.ProbeFunc(func(context.Context, string) (float64, error) {
		return 0, fmt.Errorf("媒体客户端未配置")
	})
	if d.Media != nil {
		probe = d.Media.Duration
	}
	return catalog.NewSaver(catalog.Config{OutputFolder: outputFolder, Probe: probe})
}

func normalizeOptions(options Options) (Options, error) {
	if err := validateExportOptions(options); err != nil {
		return Options{}, err
	}
	if options.SourceFolder == "" || options.OutputFolder == "" {
		return Options{}, fmt.Errorf("源目录和输出目录不能为空")
	}
	if options.CandidateWorkers == 0 {
		options.CandidateWorkers = 2
	}
	if options.CandidateWorkers < 1 || options.CandidateWorkers > 4 || options.MinHighlightsPerEpisode < 0 || options.MaxHighlightsPerEpisode < 0 || options.Target < 0 ||
		options.MaxHighlightsPerEpisode > 0 && options.MinHighlightsPerEpisode > options.MaxHighlightsPerEpisode {
		return Options{}, fmt.Errorf("候选并发必须为 1 到 4，每集保底、限额和目标必须非负且保底不得大于限额")
	}
	if options.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 && options.MinHighlightScore == 0 && options.MinCompletenessScore == 0 {
		options.MinHighlightScore = analysis.DefaultMinHighlightScore
		options.MinCompletenessScore = analysis.DefaultMinCompletenessScore
	}
	if domain.ValidateScore(options.MinHighlightScore) != nil || domain.ValidateScore(options.MinCompletenessScore) != nil {
		return Options{}, fmt.Errorf("评分门槛无效")
	}
	if options.ScoringSelectionDisabled {
		// 快速直裁时候选即成片：每集候选上限直接取每集高光上限，保底仍由
		// MinHighlightsPerEpisode/统一选取策略控制。服务器的独立候选上限只
		// 用于完整评分模式，避免直裁成片被评分链的召回上限再次截断。
		options.MaxCandidatesPerEpisode = options.MaxHighlightsPerEpisode
	}
	options.Analysis = options.Analysis.WithDefaults()
	if options.ExportMinDurationSec > 0 && options.ExportMaxDurationSec > 0 {
		// 候选窗口不再单独配置：上下限直接取成片时长区间，目标取上限，
		// 保证区间内的完整事件都能被候选窗口容纳（直裁时窗口即成的片）。
		// 步长、起点间隔与事件上限随区间钳制，否则收窄后的窗口会违反
		// long_shot_step_sec<=target、gap<=max、max_event_duration_sec>=max 的校验。
		options.Analysis.CandidateMinSec = float64(options.ExportMinDurationSec)
		options.Analysis.CandidateMaxSec = float64(options.ExportMaxDurationSec)
		options.Analysis.CandidateTargetSec = options.Analysis.CandidateMaxSec
		options.Analysis.LongShotStepSec = math.Min(options.Analysis.LongShotStepSec, options.Analysis.CandidateTargetSec)
		options.Analysis.MinCandidateStartGapSec = math.Min(options.Analysis.MinCandidateStartGapSec, options.Analysis.CandidateMaxSec)
		options.Analysis.MaxEventDurationSec = math.Max(options.Analysis.MaxEventDurationSec, options.Analysis.CandidateMaxSec)
	}
	if err := options.Analysis.Validate(); err != nil {
		return Options{}, fmt.Errorf("高光分析参数无效: %w", err)
	}
	if options.AnalysisChain == domain.AnalysisChainAudioTextStreamV1 {
		options.Stream = options.Stream.WithDefaults()
		if err := options.Stream.Validate(); err != nil {
			return Options{}, fmt.Errorf("流式转写参数无效: %w", err)
		}
		options.AudioAnalysis = options.AudioAnalysis.WithDefaults()
		if err := options.AudioAnalysis.Validate(); err != nil {
			return Options{}, fmt.Errorf("音频分析参数无效: %w", err)
		}
	}
	return options, nil
}

// NormalizeOptions exposes option normalization to plan-level orchestration so
// streaming and batch routes share one validated configuration. It is
// idempotent: normalizing an already normalized value returns it unchanged.
func NormalizeOptions(options Options) (Options, error) {
	return normalizeOptions(options)
}

func resultFromSave(result Result, saved catalog.SaveResult) Result {
	result.Summary = saved.Summary
	result.Warnings = saved.Warnings
	result.Clips = saved.Manifest.Clips
	result.ManifestPath = saved.ManifestPath
	result.SummaryPath = saved.SummaryPath
	result.HighlightSetFolder = saved.HighlightSetFolder
	return result
}

type progressTracker struct {
	callback      ProgressFunc
	stageCallback StageProgressFunc
	mu            sync.Mutex
	last          int
}

func (p *progressTracker) report(stage Stage, message string, percent int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if percent < 0 {
		percent = 0
	}
	if percent < p.last {
		percent = p.last
	}
	if percent > 100 {
		percent = 100
	}
	p.last = percent
	if p.callback != nil {
		p.callback(message, percent)
	}
	if p.stageCallback != nil {
		p.stageCallback(stage, message, percent)
	}
}
