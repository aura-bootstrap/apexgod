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
	"fengshen-slicer/engine/internal/shared/cpucount"
	"fengshen-slicer/engine/internal/shared/sysinfo"
)

// ErrStreamingRouteInvalid reports a task-fatal streaming configuration defect.
// It never carries provider output, transcript text or media contents.
var ErrStreamingRouteInvalid = errors.New("HIGHLIGHT_STREAMING_ROUTE_INVALID")

const (
	maxStreamPreparationWorkers        = 4
	maxStreamTranscriptionWorkers      = 4
	streamReviewBatchSize              = 4
	streamTranscriptionVRAMReserveMB   = 2048
	streamTranscriptionFirstWorkerVRAM = 6144
	streamTranscriptionExtraWorkerVRAM = 2304
)

func streamTranscriptionWorkers(stat sysinfo.GPUStat) int {
	if !stat.OK {
		return 1
	}
	// Total memory is used because the center unloads its cached llama before transcription.
	budget := stat.VRAMTotalMB - streamTranscriptionVRAMReserveMB
	if budget < streamTranscriptionFirstWorkerVRAM {
		return 1
	}
	workers := 1 + int((budget-streamTranscriptionFirstWorkerVRAM)/streamTranscriptionExtraWorkerVRAM)
	return min(workers, maxStreamTranscriptionWorkers)
}

func streamPreparationWorkers(physicalCPUs int) int {
	return min(maxStreamPreparationWorkers, max(1, physicalCPUs))
}

func streamPreparationCPUThreads(physicalCPUs, workers int) int {
	return max(1, physicalCPUs/max(1, workers))
}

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
	transcriptionWorkers := dependencies.StreamTranscriptionWorkers
	if transcriptionWorkers == 0 {
		transcriptionWorkers = streamTranscriptionWorkers(sysinfo.GPUStatOnce())
	}
	if transcriptionWorkers < 1 || transcriptionWorkers > maxStreamTranscriptionWorkers {
		return StreamOutcome{}, fmt.Errorf("%w: invalid transcription worker count", ErrStreamingRouteInvalid)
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
	drainProgress := make(chan struct{}, 1)
	finalizedEpisodes := make(chan int, len(episodes))
	nextEpisodes := make(map[int]int, len(episodes))
	for index := 0; index+1 < len(episodes); index++ {
		nextEpisodes[episodes[index].EpisodeNumber] = episodes[index+1].EpisodeNumber
	}
	drainWait.Add(1)
	aborted := false
	go func() {
		defer drainWait.Done()
		allowedEpisode := 0
		if len(episodes) > 0 {
			allowedEpisode = episodes[0].EpisodeNumber
		}
		pending := make(map[int][]ReviewResult)
		results := sequencer.Results()
		commit := func(result ReviewResult) {
			if aborted {
				return
			}
			if dependencies.Log != nil {
				dependencies.Log(candidateScoreMessage(result.Order.EpisodeNumber, result.Order.CandidateIndex+1, result.Candidate, result.Evaluation))
			}
			if _, commitErr := coordinator.Commit(taskCtx, result); commitErr != nil {
				aborted = true
				drainErr = commitErr
				analysisCancel()
				return
			}
			if result.state != nil {
				result.state.reviewSettled.Add(1)
			}
			select {
			case drainProgress <- struct{}{}:
			default:
			}
		}
		commitAllowed := func() {
			if allowedEpisode == 0 {
				return
			}
			for _, result := range pending[allowedEpisode] {
				commit(result)
			}
			delete(pending, allowedEpisode)
		}
		for {
			select {
			case result, ok := <-results:
				if !ok {
					return
				}
				pending[result.Order.EpisodeNumber] = append(pending[result.Order.EpisodeNumber], result)
				if result.Order.EpisodeNumber == allowedEpisode {
					commitAllowed()
				}
			case episode := <-finalizedEpisodes:
				if episode != allowedEpisode {
					if !aborted {
						aborted = true
						drainErr = fmt.Errorf("streaming review finalization order is invalid")
						analysisCancel()
					}
					continue
				}
				allowedEpisode = nextEpisodes[episode]
				commitAllowed()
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
		taskCtx: taskCtx, analysisCtx: analysisCtx,
		targetFlag: targetFlag, options: options, dependencies: dependencies,
		preparer: preparer, configurable: configurable,
		executionSHA256: executionSHA256, progress: progress,
	}
	total := len(episodes)
	physicalCPUs := cpucount.Physical()
	preparationWorkers := streamPreparationWorkers(physicalCPUs)
	runner.preparationCPUThreads = streamPreparationCPUThreads(physicalCPUs, preparationWorkers)
	batchSize := streamReviewBatchSize
	if options.ScoringSelectionDisabled {
		batchSize = 1
	}
	preparedEpisodes := make(chan streamPreparedEpisode, 1)
	states := make(chan *streamEpisodeState, batchSize)
	nextBatch := make(chan struct{}, 1)
	var pipelineWait sync.WaitGroup
	pipelineWait.Add(2)
	go func() {
		defer pipelineWait.Done()
		defer close(preparedEpisodes)
		runStreamPreparationPool(analysisCtx, taskCtx, total, preparationWorkers,
			func(ctx context.Context, index int) streamPreparedEpisode {
				currentEpisode := episodes[index]
				basePercent := 0
				if total > 0 {
					basePercent = index * 90 / total
				}
				episodeDir := filepath.Join(task.Dir(), fmt.Sprintf("E%03d", currentEpisode.EpisodeNumber))
				prepared := runner.prepareEpisode(ctx, currentEpisode, episodeDir, basePercent)
				prepared.initialFrontier = index == 0
				return prepared
			},
			func(prepared streamPreparedEpisode) bool {
				select {
				case preparedEpisodes <- prepared:
					return true
				case <-analysisCtx.Done():
					return false
				case <-taskCtx.Done():
					return false
				}
			})
	}()
	go func() {
		defer pipelineWait.Done()
		slots := make(chan struct{}, transcriptionWorkers)
		stopDispatch := make(chan struct{})
		var stopOnce sync.Once
		var transcriptionWait sync.WaitGroup
		defer func() {
			transcriptionWait.Wait()
			close(states)
		}()
		dispatched := 0
		for prepared := range preparedEpisodes {
			if dispatched == batchSize {
				select {
				case <-nextBatch:
					dispatched = 0
				case <-stopDispatch:
					return
				case <-analysisCtx.Done():
					return
				case <-taskCtx.Done():
					return
				}
			}
			select {
			case slots <- struct{}{}:
			case <-stopDispatch:
				return
			case <-analysisCtx.Done():
				return
			case <-taskCtx.Done():
				return
			}
			episodeCtx, cancel := context.WithCancel(analysisCtx)
			state := &streamEpisodeState{
				streamPreparedEpisode: prepared, events: make(chan streamReviewEvent, 8),
				done: make(chan struct{}), cancel: cancel,
			}
			state.frontier.Store(prepared.initialFrontier)
			select {
			case states <- state:
			case <-stopDispatch:
				cancel()
				<-slots
				return
			case <-analysisCtx.Done():
				cancel()
				<-slots
				return
			case <-taskCtx.Done():
				cancel()
				<-slots
				return
			}
			transcriptionWait.Add(1)
			dispatched++
			go func() {
				defer transcriptionWait.Done()
				defer func() { <-slots }()
				defer cancel()
				if prepared.result != nil {
					state.result = *prepared.result
				} else {
					state.result = runner.transcribeEpisode(episodeCtx, state)
				}
				close(state.events)
				close(state.done)
				if state.result.status == streamEpisodeFatal || state.result.status == streamEpisodeStopped {
					stopOnce.Do(func() { close(stopDispatch) })
				}
			}()
		}
	}()
	defer pipelineWait.Wait()

	type batchEpisode struct {
		index int
		state *streamEpisodeState
	}
	consecutiveZeroProgressFailures := 0
	stopAfterBatch := false
	for batchStart := 0; batchStart < total && !loopStopped && !stopAfterBatch; {
		batch := make([]batchEpisode, 0, batchSize)
	collectBatch:
		for len(batch) < batchSize && batchStart < total {
			index := batchStart
			currentEpisode := episodes[index]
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
			basePercent := index * 90 / total
			progress.report(StagePrepare, fmt.Sprintf("正在准备第 %d 集", currentEpisode.EpisodeNumber), basePercent)
			var state *streamEpisodeState
			select {
			case state = <-states:
			case <-analysisCtx.Done():
				outcome.UnprocessedEpisodes = total - index
				loopStopped = true
				break collectBatch
			case <-taskCtx.Done():
				outcome.UnprocessedEpisodes = total - index
				loopStopped = true
				break collectBatch
			}
			if state == nil {
				outcome.UnprocessedEpisodes = total - index
				stopAfterBatch = true
				break
			}
			state.frontier.Store(true)

		consumeEvents:
			for {
				select {
				case event, ok := <-state.events:
					if !ok {
						break consumeEvents
					}
					request := event.request
					candidateIndex := request.Order.CandidateIndex + 1
					state.candidates = append(state.candidates, request.Candidate.Segment)
					if options.ScoringSelectionDisabled {
						progress.report(StageTranscribe, fmt.Sprintf("第 %d 集候选 %d 直裁待出片", currentEpisode.EpisodeNumber, candidateIndex), basePercent)
					} else {
						state.reviews = append(state.reviews, request)
						progress.report(StageTranscribe, fmt.Sprintf("第 %d 集候选 %d 待批量审核", currentEpisode.EpisodeNumber, candidateIndex), basePercent)
					}
					if event.acknowledged != nil {
						close(event.acknowledged)
					}
				case <-analysisCtx.Done():
					state.cancel()
					break consumeEvents
				case <-taskCtx.Done():
					state.cancel()
					break consumeEvents
				}
			}
			<-state.done
			batch = append(batch, batchEpisode{index: index, state: state})
			batchStart++
			if state.result.status == streamEpisodeStopped {
				loopStopped = true
				break
			}
		}
		if len(batch) == 0 {
			break
		}

		if !loopStopped && !options.ScoringSelectionDisabled {
		submitBatch:
			for _, item := range batch {
				state := item.state
				if state.result.status == streamEpisodeFatal || state.result.status == streamEpisodeStopped {
					break
				}
				for _, request := range state.reviews {
					if _, err := sequencer.Submit(analysisCtx, request); err != nil {
						state.cancel()
						if runner.isContextStop(err) {
							state.result.status = streamEpisodeStopped
							state.result.err = nil
						} else {
							state.result.status = streamEpisodeFailed
							state.result.err = sanitizeStreamEpisodeError(err)
						}
						continue submitBatch
					}
					state.reviewSubmitted++
					progress.report(StageScore, fmt.Sprintf("第 %d 集候选 %d 审核中", state.episode.EpisodeNumber, request.Order.CandidateIndex+1), state.basePercent)
				}
			}
		}

		for _, item := range batch {
			index, state := item.index, item.state
			currentEpisode := state.episode
			result := state.result
			outcome.Warnings = append(outcome.Warnings, result.warnings...)
			if result.throughValid {
				outcome.CommittedThroughSec = result.through
			}
			if result.checkpoint != nil {
				if saveErr := store.SaveCheckpoint(result.checkpoint.checkpoint); saveErr != nil {
					outcome.Warnings = append(outcome.Warnings, result.checkpoint.warning)
				}
			}
			switch result.status {
			case streamEpisodeProcessed:
				consecutiveZeroProgressFailures = 0
				outcome.ProcessedEpisodes++
			case streamEpisodeFailed:
				if result.zeroProgressBackendCode == "" {
					consecutiveZeroProgressFailures = 0
				} else {
					consecutiveZeroProgressFailures++
					if consecutiveZeroProgressFailures == 3 {
						analysisCancel()
						outcome.UnprocessedEpisodes = total - index
						return outcome, errors.Join(transcript.ErrStreamingBackendUnavailable, result.err)
					}
				}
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
			if !options.ScoringSelectionDisabled {
				for state.reviewSettled.Load() < state.reviewSubmitted && analysisCtx.Err() == nil && taskCtx.Err() == nil {
					select {
					case <-drainProgress:
					case <-analysisCtx.Done():
					case <-taskCtx.Done():
					}
				}
			}
			if result.status == streamEpisodeProcessed && !loopStopped && analysisCtx.Err() == nil && taskCtx.Err() == nil {
				if options.ScoringSelectionDisabled {
					if _, admitErr := coordinator.AdmitAllCandidates(taskCtx, currentEpisode.EpisodeNumber, currentEpisode.VideoPath, state.candidates); admitErr != nil {
						analysisCancel()
						outcome.UnprocessedEpisodes = total - index
						return outcome, admitErr
					}
				} else if _, topErr := coordinator.TopUpEpisodeFromCandidates(taskCtx, currentEpisode.EpisodeNumber, currentEpisode.VideoPath, state.candidates); topErr != nil {
					analysisCancel()
					outcome.UnprocessedEpisodes = total - index
					return outcome, topErr
				}
			}
			if analysisCtx.Err() == nil && taskCtx.Err() == nil {
				finalizedEpisodes <- currentEpisode.EpisodeNumber
			}
			if result.status == streamEpisodeProcessed {
				if diagnostic, failed := coordinator.SourceFailure(currentEpisode.EpisodeNumber); failed {
					outcome.ProcessedEpisodes--
					outcome.EpisodeFailures++
					outcome.EpisodeErrors = append(outcome.EpisodeErrors, diagnostic)
				} else if !loopStopped && analysisCtx.Err() == nil && taskCtx.Err() == nil {
					inputs, inputErr := catalog.StreamEpisodeInputsFromEpisodes([]domain.Episode{currentEpisode})
					if inputErr != nil {
						analysisCancel()
						outcome.UnprocessedEpisodes = total - index
						return outcome, inputErr
					}
					if markErr := store.MarkEpisodeProcessed(inputs[0]); markErr != nil {
						analysisCancel()
						outcome.UnprocessedEpisodes = total - index
						return outcome, markErr
					}
				}
			}
			if analysisCtx.Err() != nil || taskCtx.Err() != nil {
				loopStopped = true
			}
			if loopStopped {
				break
			}
		}
		if stopAfterBatch {
			loopStopped = true
		}
		if loopStopped || batchStart >= total || analysisCtx.Err() != nil || taskCtx.Err() != nil {
			continue
		}
		select {
		case nextBatch <- struct{}{}:
		default:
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

type streamIndexedPreparedEpisode struct {
	index    int
	prepared streamPreparedEpisode
}

// runStreamPreparationPool keeps at most workers episodes in flight and uses
// the same fixed window as its reorder buffer. Workers may finish out of order,
// but publish is called strictly by episode index. Returning joins every worker,
// including when publication stops at a fatal result or either context ends.
func runStreamPreparationPool(
	analysisCtx context.Context,
	taskCtx context.Context,
	episodeCount int,
	workers int,
	prepare func(context.Context, int) streamPreparedEpisode,
	publish func(streamPreparedEpisode) bool,
) {
	if episodeCount <= 0 {
		return
	}
	workers = max(1, workers)
	poolCtx, cancel := context.WithCancel(analysisCtx)
	jobs := make(chan int)
	results := make(chan streamIndexedPreparedEpisode, workers)
	var workerWait sync.WaitGroup
	workerWait.Add(workers)
	for range workers {
		go func() {
			defer workerWait.Done()
			for {
				select {
				case <-poolCtx.Done():
					return
				case <-taskCtx.Done():
					return
				case index := <-jobs:
					prepared := prepare(poolCtx, index)
					select {
					case results <- streamIndexedPreparedEpisode{index: index, prepared: prepared}:
					case <-poolCtx.Done():
						return
					case <-taskCtx.Done():
						return
					}
				}
			}
		}()
	}
	defer func() {
		cancel()
		workerWait.Wait()
	}()

	nextDispatch := 0
	nextPublish := 0
	inFlight := 0
	pending := make(map[int]streamPreparedEpisode, workers)
	for nextPublish < episodeCount {
		var dispatch chan int
		if nextDispatch < episodeCount && inFlight < workers {
			dispatch = jobs
		}
		select {
		case dispatch <- nextDispatch:
			nextDispatch++
			inFlight++
		case result := <-results:
			inFlight--
			pending[result.index] = result.prepared
			for {
				prepared, ok := pending[nextPublish]
				if !ok {
					break
				}
				if !publish(prepared) {
					return
				}
				delete(pending, nextPublish)
				nextPublish++
				if prepared.result != nil && prepared.result.status == streamEpisodeFatal {
					return
				}
			}
		case <-poolCtx.Done():
			return
		case <-taskCtx.Done():
			return
		}
	}
}

type streamEpisodeStatus int

const (
	streamEpisodeProcessed streamEpisodeStatus = iota
	streamEpisodeFailed
	streamEpisodeStopped
	streamEpisodeFatal
)

type streamCheckpointIntent struct {
	checkpoint catalog.StreamCheckpoint
	warning    string
}

type streamEpisodeResult struct {
	status                  streamEpisodeStatus
	through                 float64
	throughValid            bool
	err                     error
	warnings                []string
	checkpoint              *streamCheckpointIntent
	zeroProgressBackendCode string
}

type streamPreparedEpisode struct {
	episode         domain.Episode
	episodeDir      string
	basePercent     int
	initialFrontier bool
	prepared        audio.PreparedAudio
	episodeAudio    audio.AudioAnalysis
	duration        float64
	result          *streamEpisodeResult
}

type streamReviewEvent struct {
	request      ReviewRequest
	acknowledged chan struct{}
}

type streamEpisodeState struct {
	streamPreparedEpisode
	events          chan streamReviewEvent
	done            chan struct{}
	cancel          context.CancelFunc
	frontier        atomic.Bool
	result          streamEpisodeResult
	candidates      []domain.CandidateSegment
	reviews         []ReviewRequest
	reviewSubmitted uint64
	reviewSettled   atomic.Uint64
}

type streamEpisodeRunner struct {
	taskCtx               context.Context
	analysisCtx           context.Context
	targetFlag            *atomic.Bool
	options               Options
	dependencies          Dependencies
	preparer              audio.AudioPreparer
	configurable          audio.ConfigurableAnalyzer
	preparationCPUThreads int
	executionSHA256       string
	progress              *progressTracker
	recoveryMu            sync.Mutex
	recoveryUsed          bool
	submitFailures        int
}

func (r *streamEpisodeRunner) prepareEpisode(ctx context.Context, currentEpisode domain.Episode, episodeDir string, basePercent int) streamPreparedEpisode {
	preparedEpisode := streamPreparedEpisode{episode: currentEpisode, episodeDir: episodeDir, basePercent: basePercent}
	fail := func(err error) streamPreparedEpisode {
		preparedEpisode.result = &streamEpisodeResult{status: streamEpisodeFailed, err: err}
		return preparedEpisode
	}
	episodeNumber := currentEpisode.EpisodeNumber
	if err := os.MkdirAll(episodeDir, 0o700); err != nil {
		return fail(errors.New("创建工作目录失败"))
	}
	duration, err := r.dependencies.Media.Duration(ctx, currentEpisode.VideoPath)
	if err != nil || !domain.Finite(duration) || duration <= 0 {
		if err == nil {
			err = audio.ErrTimeline
		}
		return fail(audio.WrapPreparationError(episodeNumber, audio.FailureProbe, err))
	}
	prepared, err := r.preparer.Prepare(ctx, audio.AudioPrepareRequest{
		SourceVideoPath: currentEpisode.VideoPath, EpisodeNumber: episodeNumber,
		TaskTempDir: filepath.Dir(episodeDir), MediaDurationSec: duration, Format: audio.AnalysisFormat(),
		CPUThreads: r.preparationCPUThreads,
	})
	if err != nil {
		return fail(audio.WrapPreparationError(episodeNumber, audio.ClassifyFailure(err), err))
	}
	if err := prepared.Validate(); err != nil {
		return fail(audio.WrapPreparationError(episodeNumber, audio.ClassifyFailure(err), err))
	}
	episodeAudio, err := r.configurable.AnalyzeWithOptions(ctx, prepared, r.options.AudioAnalysis)
	if err != nil {
		return fail(audio.WrapPreparationError(episodeNumber, audio.FailureAnalysis, err))
	}
	if !domain.Finite(episodeAudio.DurationSec) || episodeAudio.DurationSec <= 0 ||
		math.Abs(episodeAudio.DurationSec-prepared.DurationSec) > audio.DefaultMaxTimelineDriftSec {
		return fail(audio.WrapPreparationError(episodeNumber, audio.FailureTimeline, audio.ErrTimeline))
	}
	preparedEpisode.prepared = prepared
	preparedEpisode.episodeAudio = episodeAudio
	preparedEpisode.duration = duration
	return preparedEpisode
}

func (r *streamEpisodeRunner) transcribeEpisode(ctx context.Context, state *streamEpisodeState) (result streamEpisodeResult) {
	currentEpisode := state.episode
	episodeDir := state.episodeDir
	basePercent := state.basePercent
	episodeAudio := state.episodeAudio
	duration := state.duration
	episodeNumber := currentEpisode.EpisodeNumber
	warnings := []string{}
	throughValid := false
	var lastThrough float64
	defer func() {
		result.warnings = append(result.warnings, warnings...)
		if !result.throughValid && throughValid {
			result.through = lastThrough
			result.throughValid = true
		}
	}()
	fail := func(err error) streamEpisodeResult {
		return streamEpisodeResult{status: streamEpisodeFailed, err: err}
	}
	streamer := r.dependencies.StreamingTranscriberFactory(episodeDir)
	if streamer == nil {
		return streamEpisodeResult{status: streamEpisodeFatal, err: fmt.Errorf("%w: 第 %d 集流式转写器未配置", ErrStreamingRouteInvalid, episodeNumber)}
	}
	identity := streamSourceIdentity(streamer, currentEpisode, state.prepared)
	if identity == "" {
		return streamEpisodeResult{status: streamEpisodeFatal, err: fmt.Errorf("%w: 第 %d 集流式转写器缺少模型身份", ErrStreamingRouteInvalid, episodeNumber)}
	}
	identitySHA256 := streamIdentitySHA256(identity)

	builder, err := r.newCandidateBuilder(episodeNumber, episodeAudio, identity, duration, func(diagnostic domain.Diagnostic) {
		warnings = append(warnings, fmt.Sprintf("第 %d 集：%s：%s", episodeNumber, diagnostic.Code, diagnostic.Message))
	})
	if err != nil {
		return fail(err)
	}

	var stableItems []domain.TranscriptItem
	candidateIndex := 0
	deferVariableReview := r.options.ExportDurationSec == 0 && (r.options.ExportMinDurationSec > 0 || r.options.ExportMaxDurationSec > 0)
	var pendingReviews []analysis.AudioCandidate
	submit := func(candidates []analysis.AudioCandidate) error {
		for _, candidate := range candidates {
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
				state:       state,
			}
			candidateIndex++
			event := streamReviewEvent{request: request}
			if state.frontier.Load() {
				event.acknowledged = make(chan struct{})
			}
			select {
			case state.events <- event:
			case <-ctx.Done():
				return ctx.Err()
			}
			if event.acknowledged != nil {
				select {
				case <-event.acknowledged:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		return nil
	}
	r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集流式转写中", episodeNumber), basePercent)
	emit := func(commit transcript.StreamCommit) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		ready, pushErr := builder.Push(commit)
		if pushErr != nil {
			return pushErr
		}
		stableItems = append(stableItems, commit.Items...)
		lastThrough = commit.CommittedThroughSec
		throughValid = true
		if deferVariableReview && !commit.Final {
			pendingReviews = append(pendingReviews, ready...)
			r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集流式转写中", episodeNumber), basePercent)
			return nil
		}
		ready = append(pendingReviews, ready...)
		pendingReviews = nil
		if len(ready) == 0 {
			r.progress.report(StageTranscribe, fmt.Sprintf("第 %d 集流式转写中", episodeNumber), basePercent)
		}
		return submit(ready)
	}

	var streamErr error
	zeroProgressRetried := false
	for attempt := 0; ; attempt++ {
		emitted := false
		trackedEmit := func(commit transcript.StreamCommit) error {
			emitted = true
			return emit(commit)
		}
		streamErr = streamer.TranscribeStream(ctx, currentEpisode, state.prepared, r.options.Stream, trackedEmit)
		if streamErr == nil || errors.Is(streamErr, transcript.ErrNoSpeech) {
			r.resetSubmitFailures()
			break
		}
		code := transcript.StreamFailureCode(streamErr)
		if emitted {
			if isCenterRecoveryCode(code) {
				if r.claimCenterRecovery() && r.dependencies.RecoverStreaming != nil {
					if recoverErr := r.dependencies.RecoverStreaming(ctx); recoverErr != nil {
						streamErr = errors.Join(streamErr, transcript.NewStreamFailure("center_recovery_failed", recoverErr))
					}
				}
				streamErr = errors.Join(transcript.ErrStreamingBackendUnavailable, streamErr)
			} else if isStreamSubmissionCode(code) {
				streamErr = errors.Join(transcript.ErrStreamingBackendUnavailable, streamErr)
			}
			break
		}
		if attempt > 0 {
			zeroProgressRetried = true
		}
		retry := false
		if strings.HasPrefix(code, "center_result_invalid") && attempt == 0 {
			retry = true
		} else if isCenterRecoveryCode(code) || isStreamSubmissionCode(code) {
			if isStreamSubmissionCode(code) && r.noteSubmitFailure() < 2 {
				break
			}
			if !r.claimCenterRecovery() {
				streamErr = errors.Join(transcript.ErrStreamingBackendUnavailable, streamErr)
				break
			}
			retry = true
		}
		if !retry {
			break
		}
		if r.dependencies.RecoverStreaming == nil {
			streamErr = errors.Join(transcript.ErrStreamingBackendUnavailable, streamErr)
			break
		}
		if recoverErr := r.dependencies.RecoverStreaming(ctx); recoverErr != nil {
			streamErr = errors.Join(transcript.ErrStreamingBackendUnavailable, streamErr, transcript.NewStreamFailure("center_recovery_failed", recoverErr))
			break
		}
		if r.dependencies.Log != nil {
			r.dependencies.Log(fmt.Sprintf("第 %d 集零进度转写失败后恢复并重试一次（%s）", episodeNumber, code))
		}
	}
	if errors.Is(streamErr, transcript.ErrNoSpeech) {
		warnings = append(warnings, fmt.Sprintf("第 %d 集：no_speech", episodeNumber))
		return streamEpisodeResult{status: streamEpisodeProcessed, through: episodeAudio.DurationSec, throughValid: true,
			checkpoint: &streamCheckpointIntent{checkpoint: catalog.StreamCheckpoint{
				SourceIdentity: identitySHA256, ExecutionSHA256: r.executionSHA256,
				CommittedThroughSec: episodeAudio.DurationSec, StableItems: []domain.TranscriptItem{},
				Complete: true, TerminalReason: "no_speech",
			}, warning: fmt.Sprintf("第 %d 集：no_speech 检查点保存失败", episodeNumber)}}
	}
	if streamErr == nil {
		tail, flushErr := builder.Flush()
		if flushErr != nil {
			return fail(sanitizeStreamEpisodeError(flushErr))
		}
		if deferVariableReview {
			lastThrough = math.Max(lastThrough, episodeAudio.DurationSec)
			throughValid = true
			tail = append(pendingReviews, tail...)
			pendingReviews = nil
		}
		if submitErr := submit(tail); submitErr != nil {
			if r.isContextStop(submitErr) {
				return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough, throughValid: true,
					checkpoint: r.partialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)}
			}
			return fail(sanitizeStreamEpisodeError(submitErr))
		}
		completeThrough := math.Max(lastThrough, episodeAudio.DurationSec)
		return streamEpisodeResult{status: streamEpisodeProcessed, through: completeThrough, throughValid: true,
			checkpoint: &streamCheckpointIntent{checkpoint: catalog.StreamCheckpoint{
				SourceIdentity: identitySHA256, ExecutionSHA256: r.executionSHA256,
				CommittedThroughSec: completeThrough, StableItems: stableItems,
				Complete: true, TerminalReason: "eof",
			}, warning: fmt.Sprintf("第 %d 集：流式检查点保存失败", episodeNumber)}}
	}
	if errors.Is(streamErr, transcript.ErrStreamWindowUnstable) {
		if r.isContextStop(streamErr) {
			return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough, throughValid: true,
				checkpoint: r.partialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)}
		}
		transcribed, fallbackErr := r.transcribeEpisodeFallback(ctx, currentEpisode, episodeDir, state.prepared, basePercent)
		if fallbackErr != nil {
			warnings = append(warnings, fmt.Sprintf("第 %d 集流式窗口不稳定且整段转写回退失败", episodeNumber))
			result := fail(errors.Join(transcript.ErrStreamWindowUnstable, fallbackErr))
			result.checkpoint = r.partialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
			return result
		}
		pendingReviews = nil
		fallbackBuilder, buildErr := r.newCandidateBuilder(episodeNumber, episodeAudio, transcribed.Source, duration, func(diagnostic domain.Diagnostic) {
			warnings = append(warnings, fmt.Sprintf("第 %d 集：%s：%s", episodeNumber, diagnostic.Code, diagnostic.Message))
		})
		if buildErr != nil {
			result := fail(errors.Join(transcript.ErrStreamWindowUnstable, buildErr))
			result.checkpoint = r.partialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
			return result
		}
		stableItems = transcribed.Items
		lastThrough = episodeAudio.DurationSec
		throughValid = true
		ready, pushErr := fallbackBuilder.Push(transcript.StreamCommit{
			EpisodeNumber: episodeNumber, Revision: 1, CommittedThroughSec: lastThrough,
			Items: transcribed.Items, Final: true,
		})
		if pushErr != nil {
			return fail(errors.Join(transcript.ErrStreamWindowUnstable, pushErr))
		}
		if submitErr := submit(ready); submitErr != nil {
			if r.isContextStop(submitErr) {
				return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough, throughValid: true,
					checkpoint: r.partialCheckpoint(episodeNumber, streamIdentitySHA256(transcribed.Source), lastThrough, stableItems)}
			}
			return fail(submitErr)
		}
		return streamEpisodeResult{status: streamEpisodeProcessed, through: lastThrough, throughValid: true,
			checkpoint: &streamCheckpointIntent{checkpoint: catalog.StreamCheckpoint{
				SourceIdentity: streamIdentitySHA256(transcribed.Source), ExecutionSHA256: r.executionSHA256,
				CommittedThroughSec: lastThrough, StableItems: stableItems,
				Complete: true, TerminalReason: "eof",
			}, warning: fmt.Sprintf("第 %d 集：整段转写回退检查点保存失败", episodeNumber)}}
	}
	if transcript.StreamFailureCode(streamErr) == "center_spool_full" {
		streamErr = errors.Join(transcript.ErrStreamingBackendUnavailable, streamErr)
	}
	if errors.Is(streamErr, transcript.ErrStreamingBackendUnavailable) {
		return streamEpisodeResult{status: streamEpisodeFatal, err: streamErr}
	}
	if r.isContextStop(streamErr) {
		return streamEpisodeResult{status: streamEpisodeStopped, through: lastThrough, throughValid: true,
			checkpoint: r.partialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)}
	}
	result = fail(sanitizeStreamEpisodeError(streamErr))
	if zeroProgressRetried {
		code := transcript.StreamFailureCode(streamErr)
		if code == "" {
			code = "center_stream_protocol_error"
		}
		if r.dependencies.Log != nil {
			r.dependencies.Log(fmt.Sprintf("第 %d 集零进度转写重试后仍失败（%s）", episodeNumber, code))
		}
		if isZeroProgressBackendFailureCode(code) {
			result.zeroProgressBackendCode = code
		}
	}
	result.checkpoint = r.partialCheckpoint(episodeNumber, identitySHA256, lastThrough, stableItems)
	return result
}

func (r *streamEpisodeRunner) newCandidateBuilder(episodeNumber int, episodeAudio audio.AudioAnalysis, source string, mediaDuration float64, diagnostics func(domain.Diagnostic)) (*analysis.IncrementalAudioCandidates, error) {
	return analysis.NewIncrementalAudioCandidates(analysis.AudioCandidateInput{
		EpisodeNumber:    episodeNumber,
		Transcript:       domain.Transcript{Source: source},
		Audio:            episodeAudio,
		MediaDurationSec: mediaDuration,
		Pauses:           episodeAudio.Pauses, Overlaps: episodeAudio.Overlaps, SoundEvents: episodeAudio.SoundEvents,
		Diagnostics: diagnostics,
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

func (r *streamEpisodeRunner) claimCenterRecovery() bool {
	r.recoveryMu.Lock()
	defer r.recoveryMu.Unlock()
	if r.recoveryUsed {
		return false
	}
	r.recoveryUsed = true
	return true
}

func (r *streamEpisodeRunner) noteSubmitFailure() int {
	r.recoveryMu.Lock()
	defer r.recoveryMu.Unlock()
	r.submitFailures++
	return r.submitFailures
}

func (r *streamEpisodeRunner) resetSubmitFailures() {
	r.recoveryMu.Lock()
	r.submitFailures = 0
	r.recoveryMu.Unlock()
}

func isZeroProgressBackendFailureCode(code string) bool {
	switch code {
	case "center_result_invalid", "center_whisper_failed", "center_executor_failed":
		return true
	case "center_result_invalid/window_unstable", "center_result_invalid/window_limit", "center_result_invalid/cancelled":
		return false
	}
	return strings.HasPrefix(code, "center_result_invalid/") || strings.HasPrefix(code, "center_executor_failed/exit_")
}

func isCenterRecoveryCode(code string) bool {
	return strings.HasPrefix(code, "center_executor_failed") || code == "center_session_expired" || code == "center_session_denied" || code == "center_closed"
}

func isStreamSubmissionCode(code string) bool {
	switch code {
	case "center_stream_submit_failed", "center_stream_upload_failed", "center_stream_transport_failed":
		return true
	}
	return false
}

func (r *streamEpisodeRunner) isContextStop(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		r.analysisCtx.Err() != nil || r.taskCtx.Err() != nil
}

func (r *streamEpisodeRunner) partialCheckpoint(episodeNumber int, identitySHA256 string, through float64, stableItems []domain.TranscriptItem) *streamCheckpointIntent {
	reason := "error"
	switch {
	case r.targetFlag.Load():
		reason = "target_reached"
	case r.taskCtx.Err() != nil:
		reason = "canceled"
	}
	return &streamCheckpointIntent{checkpoint: catalog.StreamCheckpoint{
		SourceIdentity: identitySHA256, ExecutionSHA256: r.executionSHA256,
		CommittedThroughSec: through, StableItems: stableItems,
		Complete: false, TerminalReason: reason,
	}, warning: fmt.Sprintf("第 %d 集：流式检查点保存失败", episodeNumber)}
}

// streamSourceIdentity resolves the actual per-episode transcript source. A
// sidecar wrapper may select a non-ASR source after inspecting the episode.
// It fails closed: an empty identity makes the episode task-fatal instead of
// writing an anonymous checkpoint.
func streamSourceIdentity(streamer transcript.StreamingTranscriber, episode domain.Episode, prepared audio.PreparedAudio) string {
	if identified, ok := streamer.(interface {
		IdentityForEpisode(domain.Episode, audio.PreparedAudio) string
	}); ok {
		return strings.TrimSpace(identified.IdentityForEpisode(episode, prepared))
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
	if code := transcript.StreamFailureCode(err); code != "" {
		return scoring.NewStableError(scoring.ErrorKindTranscript, code)
	}
	return scoring.NewStableError(scoring.ErrorKindTranscript, "streaming transcription failed")
}
