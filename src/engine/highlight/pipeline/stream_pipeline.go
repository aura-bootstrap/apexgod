package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"fengshen-slicer/engine/highlight/analysis"
	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
)

// ErrStreamingRouteInvalid reports a task-fatal streaming configuration defect.
// It never carries provider output, transcript text or media contents.
var ErrStreamingRouteInvalid = errors.New("HIGHLIGHT_STREAMING_ROUTE_INVALID")

// StreamOutcome summarizes one streaming analysis run. Terminal catalog
// persistence is the plan package's job; this value only reports what the
// producer and drain observed.
type StreamOutcome struct {
	TargetReached       bool
	Exhausted           bool
	LastEpisode         int
	CommittedThroughSec float64
	ProcessedEpisodes   int
	EpisodeFailures     int
	UnprocessedEpisodes int
	PreparationFailure  string
	Warnings            []string
	EpisodeErrors       []string
}

// AnalyzeStreaming drives the audio_text_stream_v1 producer loop: streaming
// ASR per episode, stable-prefix commits into the incremental candidate
// builder, ordered review submissions and the drain goroutine that commits
// resolved reviews through the target coordinator.
//
// taskCtx survives a target stop and owns catalog commits and output
// submissions. analysisCtx is canceled when the target is reached or on fatal
// errors and owns transcription, recall and review. analysisCancel must remain
// valid for the whole call. Every exit path joins the sequencer workers and
// the drain goroutine before returning.
func AnalyzeStreaming(
	taskCtx context.Context,
	analysisCtx context.Context,
	analysisCancel context.CancelFunc,
	targetFlag *atomic.Bool,
	episodes []domain.Episode,
	options Options,
	dependencies Dependencies,
	store *catalog.StreamStore,
	executionSHA256 string,
	sequencer *ReviewSequencer,
	coordinator *TargetCoordinator,
) (outcome StreamOutcome, returnErr error) {
	if taskCtx == nil || analysisCtx == nil || analysisCancel == nil || targetFlag == nil ||
		store == nil || sequencer == nil || coordinator == nil {
		return StreamOutcome{}, fmt.Errorf("%w: streaming orchestration input is incomplete", ErrStreamingRouteInvalid)
	}
	// CloseAndWait is guarded by sync.Once, so this early defer is safe to combine
	// with the later drain-shutdown defer and guarantees the documented contract
	// that every exit path joins the sequencer workers, including validation
	// failures that return before the drain goroutine is ever started.
	defer sequencer.CloseAndWait()
	if err := validateStreamingRoute(options, dependencies); err != nil {
		return StreamOutcome{}, err
	}
	normalized, err := normalizeOptions(options)
	if err != nil {
		return StreamOutcome{}, err
	}
	options = normalized
	outcome.Warnings = []string{}
	outcome.EpisodeErrors = []string{}
	if dependencies.Scorer == nil && !options.ScoringSelectionDisabled {
		outcome.PreparationFailure = "ai_unavailable"
		outcome.UnprocessedEpisodes = len(episodes)
		outcome.Warnings = append(outcome.Warnings, "AI 未配置：未启动转写，也未导出未经审核的候选")
		return outcome, nil
	}
	if dependencies.Media == nil {
		return StreamOutcome{}, fmt.Errorf("媒体客户端未配置")
	}
	configurable, ok := dependencies.AudioAnalyzer.(audio.ConfigurableAnalyzer)
	if !ok {
		return StreamOutcome{}, fmt.Errorf("%w: streaming analysis requires a configurable audio analyzer", ErrStreamingRouteInvalid)
	}
	if dependencies.StreamingTranscriberFactory == nil {
		return StreamOutcome{}, fmt.Errorf("%w: streaming transcription factory is not configured", ErrStreamingRouteInvalid)
	}
	if !catalog.ValidSHA256(executionSHA256) {
		return StreamOutcome{}, fmt.Errorf("%w: streaming execution identity is not a SHA-256 digest", ErrStreamingRouteInvalid)
	}
	openWorkspace := dependencies.OpenWorkspace
	if openWorkspace == nil {
		openWorkspace = workspace.Open
	}
	work, err := openWorkspace(options.OutputFolder)
	if err != nil {
		return StreamOutcome{}, err
	}
	defer func() {
		returnErr = errors.Join(returnErr, work.Close())
	}()
	task, err := work.NewTask()
	if err != nil {
		return StreamOutcome{}, err
	}
	preparer := audio.NewEpisodeCache(dependencies.AudioPreparer)
	progress := &progressTracker{callback: dependencies.Progress, stageCallback: dependencies.StageProgress}

	var drainWait sync.WaitGroup
	var drainErr error
	var drained atomic.Uint64
	drainProgress := make(chan struct{}, 1)
	drainWait.Add(1)
	aborted := false
	go func() {
		defer drainWait.Done()
		for result := range sequencer.Results() {
			if aborted {
				continue
			}
			if dependencies.Log != nil {
				dependencies.Log(candidateScoreMessage(result.Order.EpisodeNumber, result.Order.CandidateIndex+1, result.Candidate, result.Evaluation))
			}
			if _, commitErr := coordinator.Commit(taskCtx, result); commitErr != nil {
				if !aborted {
					aborted = true
					drainErr = commitErr
				}
				analysisCancel()
			}
			drained.Add(1)
			select {
			case drainProgress <- struct{}{}:
			default:
			}
		}
	}()

	loopStopped := false
	defer func() {
		// drainErr records a real commit/output failure (catalog append, manifest
		// register or queue submit). It must always be joined into returnErr before
		// the classification switch runs, otherwise a concurrent taskCtx cancel
		// would match the first case below and silently drop the root cause,
		// misreporting a genuine failure as a plain user cancellation.
		if drainErr != nil {
			returnErr = errors.Join(returnErr, drainErr)
		}
		switch {
		case taskCtx.Err() != nil:
			outcome.TargetReached, outcome.Exhausted = false, false
			returnErr = errors.Join(returnErr, taskCtx.Err())
		case returnErr != nil:
		case targetFlag.Load():
			outcome.TargetReached = true
		case analysisCtx.Err() != nil:
			returnErr = analysisCtx.Err()
		case !loopStopped:
			outcome.Exhausted = true
		}
	}()
	defer func() {
		sequencer.CloseAndWait()
		drainWait.Wait()
	}()

	runner := &streamEpisodeRunner{
		taskCtx: taskCtx, analysisCtx: analysisCtx, analysisCancel: analysisCancel,
		targetFlag: targetFlag, options: options, dependencies: dependencies,
		preparer: preparer, configurable: configurable, store: store,
		executionSHA256: executionSHA256, sequencer: sequencer,
		progress: progress, outcome: &outcome,
	}
	total := len(episodes)
	for index, currentEpisode := range episodes {
		if err := analysisCtx.Err(); err != nil {
			outcome.UnprocessedEpisodes = total - index
			loopStopped = true
			break
		}
		if err := taskCtx.Err(); err != nil {
			outcome.UnprocessedEpisodes = total - index
			loopStopped = true
			break
		}
		outcome.LastEpisode = currentEpisode.EpisodeNumber
		basePercent := 0
		if total > 0 {
			basePercent = index * 90 / total
		}
		progress.report(StagePrepare, fmt.Sprintf("正在准备第 %d 集", currentEpisode.EpisodeNumber), basePercent)
		episodeDir := filepath.Join(task.Dir(), fmt.Sprintf("E%03d", currentEpisode.EpisodeNumber))
		if err := os.MkdirAll(episodeDir, 0o700); err != nil {
			analysisCancel()
			outcome.UnprocessedEpisodes = total - index
			return outcome, err
		}
		result := runner.run(currentEpisode, episodeDir, basePercent)
		switch result.status {
		case streamEpisodeProcessed:
			outcome.ProcessedEpisodes++
		case streamEpisodeFailed:
			outcome.EpisodeFailures++
			outcome.EpisodeErrors = append(outcome.EpisodeErrors, fmt.Sprintf("第 %d 集分析失败：%v", currentEpisode.EpisodeNumber, result.err))
		case streamEpisodeStopped:
			outcome.UnprocessedEpisodes = total - index
			loopStopped = true
		case streamEpisodeFatal:
			analysisCancel()
			outcome.UnprocessedEpisodes = total - index
			return outcome, result.err
		}
		// Settle this episode's resolved reviews, then fill its minimum guarantee
		// from raw candidate windows when scoring left it short. The fallback cuts
		// candidate windows directly (no scoring, no safe-cut planning). When
		// scoring selection is disabled nothing was submitted, so admit the
		// candidate windows directly under the same dedup/cap/target policy.
		if result.status == streamEpisodeProcessed && !loopStopped {
			if options.ScoringSelectionDisabled {
				if analysisCtx.Err() == nil && taskCtx.Err() == nil {
					if _, admitErr := coordinator.AdmitAllCandidates(taskCtx, currentEpisode.EpisodeNumber, currentEpisode.VideoPath, runner.candidates); admitErr != nil {
						analysisCancel()
						outcome.UnprocessedEpisodes = total - index
						return outcome, admitErr
					}
				}
			} else {
				for drained.Load() < runner.submitted && analysisCtx.Err() == nil && taskCtx.Err() == nil {
					select {
					case <-drainProgress:
					case <-analysisCtx.Done():
					case <-taskCtx.Done():
					}
				}
				if analysisCtx.Err() == nil && taskCtx.Err() == nil {
					if _, topErr := coordinator.TopUpEpisodeFromCandidates(taskCtx, currentEpisode.EpisodeNumber, currentEpisode.VideoPath, runner.candidates); topErr != nil {
						analysisCancel()
						outcome.UnprocessedEpisodes = total - index
						return outcome, topErr
					}
				}
			}
		}
		if loopStopped {
			break
		}
	}
	if total > 0 && outcome.ProcessedEpisodes == 0 && outcome.EpisodeFailures == total {
		outcome.PreparationFailure = "all_episodes_failed"
	}
	progress.report(StageSelect, fmt.Sprintf("已选取 %d 个高光", coordinator.SelectedCount()), 96)
	return outcome, nil
}

func validateStreamingRoute(options Options, dependencies Dependencies) error {
	if err := validateExportOptions(options); err != nil {
		return err
	}
	if options.RequireLocalVision && !options.LocalVisionAvailable {
		return scoring.NewStableError(scoring.ErrorKindLocalVision, "required local vision is not enabled")
	}
	if options.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 {
		return scoring.NewStableError(scoring.ErrorKindAnalysisChain, "streaming analysis requires the audio_text_stream_v1 chain")
	}
	if dependencies.VisionEnabled {
		return scoring.NewStableError(scoring.ErrorKindAmbiguousExecution, "streaming analysis cannot enable the legacy visual route")
	}
	if dependencies.AudioPreparer == nil || dependencies.AudioAnalyzer == nil {
		return scoring.NewStableError(scoring.ErrorKindAudioAnalysis, "streaming analysis requires audio preparation and analysis")
	}
	if options.LocalVisionAvailable && dependencies.LocalVision == nil {
		return scoring.NewStableError(scoring.ErrorKindLocalVision, "local vision is enabled without a reviewer")
	}
	return nil
}

type streamEpisodeStatus int

const (
	streamEpisodeProcessed streamEpisodeStatus = iota
	streamEpisodeFailed
	streamEpisodeStopped
	streamEpisodeFatal
)

type streamEpisodeResult struct {
	status  streamEpisodeStatus
	through float64
	err     error
}

type streamEpisodeRunner struct {
	taskCtx         context.Context
	analysisCtx     context.Context
	analysisCancel  context.CancelFunc
	targetFlag      *atomic.Bool
	options         Options
	dependencies    Dependencies
	preparer        audio.AudioPreparer
	configurable    audio.ConfigurableAnalyzer
	store           *catalog.StreamStore
	executionSHA256 string
	sequencer       *ReviewSequencer
	submitted       uint64
	candidates      []domain.CandidateSegment
	progress        *progressTracker
	outcome         *StreamOutcome
}

func (r *streamEpisodeRunner) run(currentEpisode domain.Episode, episodeDir string, basePercent int) streamEpisodeResult {
	fail := func(err error) streamEpisodeResult {
		return streamEpisodeResult{status: streamEpisodeFailed, err: err}
	}
	episodeNumber := currentEpisode.EpisodeNumber
	r.candidates = nil
	duration, err := r.dependencies.Media.Duration(r.analysisCtx, currentEpisode.VideoPath)
	if err != nil || !domain.Finite(duration) || duration <= 0 {
		if err == nil {
			err = audio.ErrTimeline
		}
		return fail(audio.WrapPreparationError(episodeNumber, audio.FailureProbe, err))
	}
	prepared, err := r.preparer.Prepare(r.analysisCtx, audio.AudioPrepareRequest{
		SourceVideoPath: currentEpisode.VideoPath, EpisodeNumber: episodeNumber,
		TaskTempDir: filepath.Dir(episodeDir), MediaDurationSec: duration, Format: audio.AnalysisFormat(),
	})
	if err != nil {
		return fail(audio.WrapPreparationError(episodeNumber, audio.ClassifyFailure(err), err))
	}
	if err := prepared.Validate(); err != nil {
		return fail(audio.WrapPreparationError(episodeNumber, audio.ClassifyFailure(err), err))
	}
	episodeAudio, err := r.configurable.AnalyzeWithOptions(r.analysisCtx, prepared, r.options.AudioAnalysis)
	if err != nil {
		return fail(audio.WrapPreparationError(episodeNumber, audio.FailureAnalysis, err))
	}
	if !domain.Finite(episodeAudio.DurationSec) || episodeAudio.DurationSec <= 0 ||
		math.Abs(episodeAudio.DurationSec-prepared.DurationSec) > audio.DefaultMaxTimelineDriftSec {
		return fail(audio.WrapPreparationError(episodeNumber, audio.FailureTimeline, audio.ErrTimeline))
	}
	streamer := r.dependencies.StreamingTranscriberFactory(episodeDir)
	if streamer == nil {
		return streamEpisodeResult{status: streamEpisodeFatal, err: fmt.Errorf("%w: 第 %d 集流式转写器未配置", ErrStreamingRouteInvalid, episodeNumber)}
	}
	identity := streamSourceIdentity(streamer)
	if identity == "" {
		return streamEpisodeResult{status: streamEpisodeFatal, err: fmt.Errorf("%w: 第 %d 集流式转写器缺少模型身份", ErrStreamingRouteInvalid, episodeNumber)}
	}
	identitySHA256 := streamIdentitySHA256(identity)

	builder, err := r.newCandidateBuilder(episodeNumber, episodeAudio, identity)
	if err != nil {
		return fail(err)
	}

	var stableItems []domain.TranscriptItem
	var lastThrough float64
	candidateIndex := 0
	deferVariableReview := r.options.ExportDurationSec == 0 && (r.options.ExportMinDurationSec > 0 || r.options.ExportMaxDurationSec > 0)
	var pendingReviews []analysis.AudioCandidate
	submit := func(candidates []analysis.AudioCandidate) error {
		for _, candidate := range candidates {
			if r.options.ScoringSelectionDisabled {
				// Scoring selection is off: keep the candidate window for direct
				// cutting at episode end, but never submit it for llama review.
				candidateIndex++
				r.candidates = append(r.candidates, candidate.Segment)
				r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集候选 %d 直裁待出片", episodeNumber, candidateIndex), basePercent)
				continue
			}
			reviewAudio := episodeAudio
			if hasExportDurationPlan(r.options) {
				reviewAudio = exportCoveredAudio(episodeAudio, lastThrough)
			}
			request := ReviewRequest{
				Order:       CandidateOrder{EpisodeNumber: episodeNumber, CandidateIndex: candidateIndex},
				Episode:     currentEpisode,
				EpisodeDir:  episodeDir,
				Transcript:  domain.Transcript{Source: identity, Items: append([]domain.TranscriptItem{}, stableItems...)},
				Candidate:   candidate,
				Audio:       reviewAudio,
				DurationSec: duration,
			}
			candidateIndex++
			if _, submitErr := r.sequencer.Submit(r.analysisCtx, request); submitErr != nil {
				return submitErr
			}
			r.submitted++
			r.candidates = append(r.candidates, candidate.Segment)
			r.progress.report(StageScore, fmt.Sprintf("第 %d 集候选 %d 审核中", episodeNumber, candidateIndex), basePercent)
		}
		return nil
	}
	r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集流式转写中", episodeNumber), basePercent)
	emit := func(commit transcript.StreamCommit) error {
		if err := r.analysisCtx.Err(); err != nil {
			return err
		}
		ready, pushErr := builder.Push(commit)
		if pushErr != nil {
			return pushErr
		}
		stableItems = append(stableItems, commit.Items...)
		lastThrough = commit.CommittedThroughSec
		r.outcome.CommittedThroughSec = lastThrough
		if deferVariableReview && !commit.Final {
			pendingReviews = append(pendingReviews, ready...)
			r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集流式转写中（已转写 %.1f/%.1f 秒）", episodeNumber, lastThrough, episodeAudio.DurationSec), basePercent)
			return nil
		}
		ready = append(pendingReviews, ready...)
		pendingReviews = nil
		if len(ready) == 0 {
			r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集流式转写中（已转写 %.1f/%.1f 秒）", episodeNumber, lastThrough, episodeAudio.DurationSec), basePercent)
		}
		return submit(ready)
	}

	streamErr := streamer.TranscribeStream(r.analysisCtx, currentEpisode, prepared, r.options.Stream, emit)
	if streamErr == nil {
		tail, flushErr := builder.Flush()
		if flushErr != nil {
			return fail(sanitizeStreamEpisodeError(flushErr))
		}
		if deferVariableReview {
			lastThrough = math.Max(lastThrough, episodeAudio.DurationSec)
			r.outcome.CommittedThroughSec = lastThrough
			tail = append(pendingReviews, tail...)
			pendingReviews = nil
		}
		if submitErr := submit(tail); submitErr != nil {
			if r.isContextStop(submitErr) {
				r.savePartialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
				return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough}
			}
			return fail(sanitizeStreamEpisodeError(submitErr))
		}
		completeThrough := math.Max(lastThrough, episodeAudio.DurationSec)
		if saveErr := r.store.SaveCheckpoint(catalog.StreamCheckpoint{
			SourceIdentity: identitySHA256, ExecutionSHA256: r.executionSHA256,
			CommittedThroughSec: completeThrough, StableItems: stableItems,
			Complete: true, TerminalReason: "eof",
		}); saveErr != nil {
			r.outcome.Warnings = append(r.outcome.Warnings, fmt.Sprintf("第 %d 集：流式检查点保存失败", episodeNumber))
		}
		r.outcome.CommittedThroughSec = completeThrough
		return streamEpisodeResult{status: streamEpisodeProcessed, through: completeThrough}
	}
	if errors.Is(streamErr, transcript.ErrStreamWindowUnstable) {
		if r.isContextStop(streamErr) {
			r.savePartialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
			return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough}
		}
		transcribed, fallbackErr := r.transcribeEpisodeFallback(r.analysisCtx, currentEpisode, episodeDir, prepared, basePercent)
		if fallbackErr != nil {
			r.outcome.Warnings = append(r.outcome.Warnings, fmt.Sprintf("第 %d 集流式窗口不稳定且整段转写回退失败", episodeNumber))
			r.savePartialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
			return fail(errors.Join(transcript.ErrStreamWindowUnstable, fallbackErr))
		}
		pendingReviews = nil
		fallbackBuilder, buildErr := r.newCandidateBuilder(episodeNumber, episodeAudio, transcribed.Source)
		if buildErr != nil {
			r.savePartialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
			return fail(errors.Join(transcript.ErrStreamWindowUnstable, buildErr))
		}
		stableItems = transcribed.Items
		lastThrough = episodeAudio.DurationSec
		r.outcome.CommittedThroughSec = lastThrough
		ready, pushErr := fallbackBuilder.Push(transcript.StreamCommit{
			EpisodeNumber: episodeNumber, Revision: 1, CommittedThroughSec: lastThrough,
			Items: transcribed.Items, Final: true,
		})
		if pushErr != nil {
			return fail(errors.Join(transcript.ErrStreamWindowUnstable, pushErr))
		}
		if submitErr := submit(ready); submitErr != nil {
			if r.isContextStop(submitErr) {
				r.savePartialCheckpoint(episodeNumber, streamIdentitySHA256(transcribed.Source), lastThrough, stableItems)
				return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough}
			}
			return fail(submitErr)
		}
		if saveErr := r.store.SaveCheckpoint(catalog.StreamCheckpoint{
			SourceIdentity: streamIdentitySHA256(transcribed.Source), ExecutionSHA256: r.executionSHA256,
			CommittedThroughSec: lastThrough, StableItems: stableItems,
			Complete: true, TerminalReason: "eof",
		}); saveErr != nil {
			r.outcome.Warnings = append(r.outcome.Warnings, fmt.Sprintf("第 %d 集：整段转写回退检查点保存失败", episodeNumber))
		}
		return streamEpisodeResult{status: streamEpisodeProcessed, through: lastThrough}
	}
	if errors.Is(streamErr, transcript.ErrStreamingBackendUnavailable) {
		return streamEpisodeResult{status: streamEpisodeFatal, err: streamErr}
	}
	if r.isContextStop(streamErr) {
		r.savePartialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
		return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough}
	}
	r.savePartialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
	return fail(sanitizeStreamEpisodeError(streamErr))
}

func (r *streamEpisodeRunner) newCandidateBuilder(episodeNumber int, episodeAudio audio.AudioAnalysis, source string) (*analysis.IncrementalAudioCandidates, error) {
	return analysis.NewIncrementalAudioCandidates(analysis.AudioCandidateInput{
		EpisodeNumber: episodeNumber,
		Transcript:    domain.Transcript{Source: source},
		Audio:         episodeAudio,
		Pauses:        episodeAudio.Pauses, Overlaps: episodeAudio.Overlaps, SoundEvents: episodeAudio.SoundEvents,
		Diagnostics: func(diagnostic domain.Diagnostic) {
			r.outcome.Warnings = append(r.outcome.Warnings, fmt.Sprintf("第 %d 集：%s：%s", episodeNumber, diagnostic.Code, diagnostic.Message))
		},
	}, analysis.AudioCandidateOptions{
		Analysis: r.options.Analysis, MaxCandidatesPerEpisode: r.options.MaxCandidatesPerEpisode,
		CandidateWorkers: r.options.CandidateWorkers, LocalVisionAvailable: r.options.LocalVisionAvailable,
	})
}

func (r *streamEpisodeRunner) transcribeEpisodeFallback(ctx context.Context, currentEpisode domain.Episode, episodeDir string, prepared audio.PreparedAudio, basePercent int) (domain.Transcript, error) {
	episodeNumber := currentEpisode.EpisodeNumber
	if r.dependencies.TranscriberFactory == nil {
		return domain.Transcript{}, errors.New("整段转写回退未配置")
	}
	transcriber := r.dependencies.TranscriberFactory(episodeDir)
	if transcriber == nil {
		return domain.Transcript{}, errors.New("整段转写回退未配置")
	}
	r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集整段转写中（流式窗口不稳定，已回退）", episodeNumber), basePercent)
	var (
		transcribed domain.Transcript
		err         error
	)
	if backend, ok := transcriber.(transcript.PreparedAudioTranscriber); ok {
		transcribed, err = backend.TranscribeWithAudio(ctx, currentEpisode, prepared, nil)
	} else {
		transcribed, err = transcriber.Transcribe(ctx, currentEpisode, nil)
	}
	if err != nil {
		return domain.Transcript{}, err
	}
	if strings.TrimSpace(transcribed.Source) == "" || transcribed.Validate() != nil || len(transcribed.Items) == 0 {
		return domain.Transcript{}, errors.New("整段转写结果无效")
	}
	return transcribed, nil
}

func (r *streamEpisodeRunner) isContextStop(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		r.analysisCtx.Err() != nil || r.taskCtx.Err() != nil
}

func (r *streamEpisodeRunner) savePartialCheckpoint(episodeNumber int, identitySHA256 string, through float64, stableItems []domain.TranscriptItem) {
	reason := "error"
	switch {
	case r.targetFlag.Load():
		reason = "target_reached"
	case r.taskCtx.Err() != nil:
		reason = "canceled"
	}
	err := r.store.SaveCheckpoint(catalog.StreamCheckpoint{
		SourceIdentity: identitySHA256, ExecutionSHA256: r.executionSHA256,
		CommittedThroughSec: through, StableItems: stableItems,
		Complete: false, TerminalReason: reason,
	})
	if err != nil {
		r.outcome.Warnings = append(r.outcome.Warnings, fmt.Sprintf("第 %d 集：流式检查点保存失败", episodeNumber))
	}
}

// streamSourceIdentity resolves the model identity used as transcript source.
// It fails closed: an empty identity makes the episode task-fatal instead of
// writing an anonymous checkpoint.
func streamSourceIdentity(streamer transcript.StreamingTranscriber) string {
	if typed, ok := streamer.(*transcript.StreamingService); ok {
		if typed.Identity != nil {
			if identity := strings.TrimSpace(typed.Identity()); identity != "" {
				return identity
			}
		}
		if identified, ok := typed.Backend.(interface{ Identity() string }); ok {
			return strings.TrimSpace(identified.Identity())
		}
		return ""
	}
	if identified, ok := streamer.(interface{ Identity() string }); ok {
		return strings.TrimSpace(identified.Identity())
	}
	return ""
}

func streamIdentitySHA256(identity string) string {
	digest := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(digest[:])
}

func sanitizeStreamEpisodeError(err error) error {
	var protocol *transcript.StreamProtocolError
	if errors.As(err, &protocol) {
		return protocol
	}
	var preparation *audio.PreparationError
	if errors.As(err, &preparation) {
		return preparation
	}
	var stable *scoring.Error
	if errors.As(err, &stable) {
		return stable
	}
	return scoring.NewStableError(scoring.ErrorKindTranscript, "streaming transcription failed")
}
