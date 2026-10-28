package v3

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

type ArtifactProcessor interface {
	Deliver(context.Context, *Job, []contracts.ArtifactSource) (ArtifactRecord, error)
}

type PortraitValidator func(context.Context, *Job) error
type RefinerFactory func(*Job) (contracts.TextRefiner, error)
type ProviderFactory func(*Job) (contracts.Provider, error)

type Event struct {
	Type    string    `json:"type"`
	JobID   string    `json:"job_id,omitempty"`
	Level   string    `json:"level,omitempty"`
	Message string    `json:"message,omitempty"`
	Time    time.Time `json:"time"`
}

type runState struct {
	cancel context.CancelFunc
	done   chan struct{}

	mu              sync.Mutex
	provider        contracts.Provider
	providerRef     string
	submitStarted   bool
	submitAttempted bool
	submitUnknown   bool
	localOnly       bool
}

type Orchestrator struct {
	Store            *JobStore
	Processor        ArtifactProcessor
	Factory          ProviderFactory
	RefinerFactory   RefinerFactory
	ValidatePortrait PortraitValidator
	OnEvent          func(Event)

	mu      sync.Mutex
	runs    map[string]*runState
	closing bool
}

func NewOrchestrator(store *JobStore, processor ArtifactProcessor) *Orchestrator {
	return &Orchestrator{
		Store: store, Processor: processor, Factory: NewFakeProvider,
		RefinerFactory: NewFakeRefiner, ValidatePortrait: validateFakePortrait,
		runs: make(map[string]*runState),
	}
}

func (o *Orchestrator) emit(eventType, jobID, level, message string) {
	if o.OnEvent != nil {
		o.OnEvent(Event{Type: eventType, JobID: jobID, Level: level, Message: message, Time: time.Now().UTC()})
	}
}

func closeDiscarded(sources []contracts.ArtifactSource) {
	for index := range sources {
		if sources[index].Content != nil {
			_ = sources[index].Content.Close()
			sources[index].Content = nil
		}
	}
}

func (o *Orchestrator) Start(id string) error {
	job, err := o.Store.Get(id)
	if err != nil {
		return err
	}
	if job.Status != contracts.JobQueued {
		return fmt.Errorf("only queued V3 jobs can start; current status is %s", job.Status)
	}
	o.mu.Lock()
	if o.closing {
		o.mu.Unlock()
		return errors.New("V3 orchestrator is shutting down")
	}
	if o.runs == nil {
		o.runs = make(map[string]*runState)
	}
	if o.runs[id] != nil {
		o.mu.Unlock()
		return errors.New("V3 job is already running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &runState{cancel: cancel, done: make(chan struct{})}
	o.runs[id] = run
	o.mu.Unlock()
	go o.execute(ctx, id, run)
	return nil
}

func (o *Orchestrator) Done(id string) <-chan struct{} {
	o.mu.Lock()
	run := o.runs[id]
	o.mu.Unlock()
	if run == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return run.done
}

func (o *Orchestrator) Shutdown(ctx context.Context) error {
	o.mu.Lock()
	o.closing = true
	runs := make([]*runState, 0, len(o.runs))
	for _, run := range o.runs {
		runs = append(runs, run)
	}
	o.mu.Unlock()
	for _, run := range runs {
		run.mu.Lock()
		run.cancel()
		run.mu.Unlock()
	}
	for _, run := range runs {
		select {
		case <-run.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (o *Orchestrator) update(id string, mutate func(*Job)) (*Job, error) {
	job, err := o.Store.Update(id, func(job *Job) error {
		mutate(job)
		return nil
	})
	if err != nil {
		o.emit("error", id, "error", "V3 job persistence failed: "+err.Error())
		return nil, err
	}
	o.emit("job", id, "", "")
	return job, nil
}

func (o *Orchestrator) fail(id, stage string, err error) {
	normalized := contracts.NormalizeError(err)
	o.update(id, func(job *Job) {
		if job.Status.Terminal() {
			return
		}
		job.Status = contracts.JobFailed
		job.Stage = stage
		job.LastError = &contracts.JobError{Code: string(normalized.Code), Message: normalized.Message}
	})
	o.emit("error", id, "error", stage+": "+normalized.Error())
}

func (o *Orchestrator) cancelled(id, stage string) {
	o.update(id, func(job *Job) {
		if job.Status.Terminal() {
			return
		}
		job.Status = contracts.JobCancelled
		job.Stage = stage
		job.LastError = nil
	})
}

func (o *Orchestrator) cancelState(id string) string {
	job, err := o.Store.Get(id)
	if err != nil {
		return ""
	}
	return job.CancelOutcome
}

func (o *Orchestrator) locallyCancelled(ctx context.Context, id string) bool {
	outcome := o.cancelState(id)
	return ctx.Err() != nil && (outcome == "local_only" || outcome == "cancelled" || outcome == "unknown")
}

func submitInput(job *Job) (json.RawMessage, error) {
	if job.Refinement == nil {
		return nil, errors.New("video submission requires a persisted refinement")
	}
	if err := job.Refinement.ValidateForTemplate(job.Template); err != nil {
		return nil, err
	}
	video := contracts.VideoGenerationInput{
		Image: job.Input.Image, FinalPrompt: job.Refinement.FinalPrompt,
		Resolution: job.Input.Resolution, DurationSeconds: job.Input.DurationSeconds, Ratio: job.Input.Ratio,
	}
	if err := video.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(video)
}

func validateDescriptor(descriptor contracts.ProviderDescriptor) error {
	if descriptor.Name == "" {
		return errors.New("fake provider descriptor has no name")
	}
	for _, capability := range descriptor.Capabilities {
		if capability == contracts.ArtifactVideo {
			return nil
		}
	}
	return errors.New("fake provider does not support video")
}

func validProviderRef(ref string) bool {
	return ref != "" && len(ref) <= 4096 && !strings.ContainsRune(ref, '\x00')
}

func (o *Orchestrator) execute(ctx context.Context, id string, run *runState) {
	defer func() {
		o.mu.Lock()
		delete(o.runs, id)
		o.mu.Unlock()
		close(run.done)
		o.emit("job", id, "", "")
	}()
	job, err := o.Store.Get(id)
	if err != nil {
		o.emit("error", id, "error", err.Error())
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.Phase = PhaseImageUpload
		job.Stage = "离线 fake 正在复核同一张本地图片"
	}); err != nil {
		return
	}
	sha, err := inspectLocalImage(job.ImagePath, job.Config.Render.MaxImageBytes)
	if err == nil && sha != job.Input.Image.SHA256 {
		err = &contracts.Error{Code: contracts.CodeImageChecksumMismatch, Message: "local image changed after job creation"}
	}
	if err != nil {
		if o.locallyCancelled(ctx, id) {
			o.cancelled(id, "图片复核前已取消；未调用 fake 微调或视频 Provider")
		} else {
			o.fail(id, "本地图片复核失败", err)
		}
		return
	}
	if o.locallyCancelled(ctx, id) {
		o.cancelled(id, "图片复核后已取消；未调用 fake 微调或视频 Provider")
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.Phase = PhasePortraitValidation
		job.Stage = "离线 fake 正脸校验中"
	}); err != nil {
		return
	}
	if err := o.ValidatePortrait(ctx, job); err != nil {
		if o.locallyCancelled(ctx, id) {
			o.cancelled(id, "正脸校验已取消；未调用 fake 微调或视频 Provider")
		} else {
			o.fail(id, "离线 fake 正脸校验失败", err)
		}
		return
	}
	if o.locallyCancelled(ctx, id) {
		o.cancelled(id, "正脸校验后已取消；未调用 fake 微调或视频 Provider")
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.Status = contracts.JobRefining
		job.Phase = PhaseTextRefinement
		job.Stage = "离线 fake 文本微调中；不连接 DeepSeek"
	}); err != nil {
		return
	}
	refiner, err := o.RefinerFactory(job)
	if err != nil {
		o.fail(id, "离线 fake 文本微调器创建失败", err)
		return
	}
	request := contracts.RefineRequest{
		JobID: id, Model: contracts.DeepSeekModel,
		VisualRequirement: job.Template.VisualRequirement, DialogueText: job.Template.DialogueText,
	}
	if err := request.Validate(); err != nil {
		o.fail(id, "离线 fake 文本微调输入无效", err)
		return
	}
	refined, err := refiner.Refine(ctx, request)
	if err != nil {
		if o.locallyCancelled(ctx, id) {
			o.cancelled(id, "文本微调已取消；未创建 fake 视频任务")
		} else {
			o.fail(id, "离线 fake 文本微调失败", err)
		}
		return
	}
	if o.locallyCancelled(ctx, id) {
		o.cancelled(id, "文本微调后已取消；未创建 fake 视频任务")
		return
	}
	refinement, err := contracts.NewRefinementResult(job.Template, refined, time.Now().UTC())
	if err != nil {
		o.fail(id, "离线 fake 文本微调结果无效", err)
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.Refinement = &refinement
		job.Stage = "离线 fake 文本微调已持久化；保留原始运镜"
	}); err != nil {
		return
	}
	if o.locallyCancelled(ctx, id) {
		o.cancelled(id, "视频提交前已取消；未创建 fake 视频任务")
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.Phase = PhaseVideoGeneration
		job.Stage = "准备离线 fake 图生视频；不连接 MiniMax"
	}); err != nil {
		return
	}
	provider, err := o.Factory(job)
	if err != nil {
		o.fail(id, "fake Provider 创建失败", err)
		return
	}
	run.mu.Lock()
	run.provider = provider
	localOnly := run.localOnly
	run.mu.Unlock()
	if localOnly || ctx.Err() != nil && o.cancelState(id) == "local_only" {
		o.cancelled(id, "已在提交前取消；未创建 fake 视频任务")
		return
	}
	descriptor, err := provider.Descriptor(ctx)
	if err != nil {
		o.fail(id, "fake Provider 描述读取失败", err)
		return
	}
	if err := validateDescriptor(descriptor); err != nil {
		o.fail(id, "fake Provider 能力校验失败", err)
		return
	}
	job, err = o.Store.Get(id)
	if err != nil {
		o.emit("error", id, "error", "V3 job read failed before video submission: "+err.Error())
		return
	}
	input, err := submitInput(job)
	if err != nil {
		o.fail(id, "V3 图生视频提交输入校验失败", err)
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.Status = contracts.JobSubmitting
		job.Phase = PhaseVideoGeneration
		job.Stage = "提交到同一个离线 fake 视频 Provider"
		job.SubmissionState = contracts.SubmissionInFlight
		job.SubmitAttempts = 1
	}); err != nil {
		return
	}

	// Cancel takes this same lock, so it cannot race an in-flight Submit or use
	// a different Provider instance. The fake Submit itself is non-blocking.
	run.mu.Lock()
	if run.localOnly {
		run.mu.Unlock()
		o.cancelled(id, "已在提交前取消；未创建 fake 视频任务")
		return
	}
	run.submitStarted = true
	run.submitAttempted = true
	result, submitErr := provider.Submit(ctx, contracts.SubmitRequest{
		JobID: id, IdempotencyKey: "dev-v3-" + id, Attempt: 1,
		Input: input, Policy: job.Config.Policy(),
	})
	run.submitStarted = false
	run.providerRef = result.ProviderRef
	if submitErr != nil {
		normalized := contracts.NormalizeError(submitErr)
		run.submitUnknown = normalized.SubmissionUnknown || normalized.Code == contracts.CodeSubmitUnknown
	}
	run.mu.Unlock()
	if submitErr != nil {
		closeDiscarded(result.Artifacts)
		normalized := contracts.NormalizeError(submitErr)
		if normalized.SubmissionUnknown || normalized.Code == contracts.CodeSubmitUnknown {
			o.update(id, func(job *Job) {
				job.Status = contracts.JobNeedsReview
				job.Stage = "提交结果未知；未重试，需人工核对 fake 状态"
				job.SubmissionState = contracts.SubmissionUnknown
				job.LastError = &contracts.JobError{Code: string(normalized.Code), Message: normalized.Message}
			})
			return
		}
		o.update(id, func(job *Job) { job.SubmissionState = contracts.SubmissionNotAccepted })
		o.fail(id, "fake 明确提交失败", normalized)
		return
	}
	if result.Outcome != contracts.SubmitPending && result.Outcome != contracts.SubmitSucceeded {
		closeDiscarded(result.Artifacts)
		o.fail(id, "fake 提交结果无效", contracts.NewError(contracts.CodeProviderFailure, "unknown submit outcome"))
		return
	}
	if result.Outcome == contracts.SubmitPending && !validProviderRef(result.ProviderRef) {
		closeDiscarded(result.Artifacts)
		o.fail(id, "fake 提交引用无效", contracts.NewError(contracts.CodeProviderFailure, "pending submit has no provider reference"))
		return
	}
	if result.Outcome == contracts.SubmitPending && len(result.Artifacts) != 0 {
		closeDiscarded(result.Artifacts)
		o.fail(id, "fake 待处理提交携带 Artifact", contracts.NewError(contracts.CodeArtifactInvalid, "pending submit returned artifacts"))
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.ProviderRef = result.ProviderRef
		job.SubmissionState = contracts.SubmissionAccepted
		job.Status = contracts.JobRunning
		job.Phase = PhaseVideoGeneration
		job.Stage = "离线 fake 视频已接受，等待 Artifact"
	}); err != nil {
		closeDiscarded(result.Artifacts)
		normalized := contracts.NormalizeError(err)
		o.update(id, func(job *Job) {
			job.ProviderRef = result.ProviderRef
			job.Status = contracts.JobNeedsReview
			job.Stage = "提交结果持久化失败；未重试，需人工核对 fake 状态"
			job.SubmissionState = contracts.SubmissionUnknown
			job.LastError = &contracts.JobError{Code: string(normalized.Code), Message: normalized.Message}
		})
		return
	}
	if outcome := o.cancelState(id); outcome == "cancelled" || outcome == "unknown" {
		closeDiscarded(result.Artifacts)
		if outcome == "unknown" {
			o.update(id, func(job *Job) {
				job.Status = contracts.JobNeedsReview
				job.Stage = "提交后取消结果未知；未重试"
			})
		} else {
			o.cancelled(id, "fake 上游已确认取消")
		}
		return
	}
	if result.Outcome == contracts.SubmitSucceeded {
		o.deliver(ctx, id, result.Artifacts)
		return
	}
	o.poll(ctx, id, run, provider, result.ProviderRef)
}

func (o *Orchestrator) deliver(ctx context.Context, id string, sources []contracts.ArtifactSource) {
	if outcome := o.cancelState(id); outcome == "cancelled" || outcome == "local_only" {
		closeDiscarded(sources)
		o.cancelled(id, "fake 上游已确认取消")
		return
	}
	if o.Processor == nil {
		closeDiscarded(sources)
		o.fail(id, "Artifact 处理器未配置", errors.New("nil artifact processor"))
		return
	}
	if _, err := o.update(id, func(job *Job) {
		job.Phase = PhaseLocalDownload
		job.Stage = "校验离线 fake video Artifact 并执行本地交付"
	}); err != nil {
		closeDiscarded(sources)
		return
	}
	job, err := o.Store.Get(id)
	if err != nil {
		closeDiscarded(sources)
		o.emit("error", id, "error", "V3 job read failed before delivery: "+err.Error())
		return
	}
	record, err := o.Processor.Deliver(ctx, job, sources)
	if err != nil {
		if o.locallyCancelled(ctx, id) {
			o.cancelled(id, "fake 上游已确认取消；未发布 Artifact")
		} else {
			o.fail(id, "Artifact 校验或本地交付失败", err)
		}
		return
	}
	if _, err := o.update(id, func(job *Job) {
		if job.CancelOutcome == "cancelled" {
			job.Status = contracts.JobCancelled
			job.Stage = "fake 上游已确认取消"
			return
		}
		job.Status = contracts.JobSucceeded
		job.Phase = PhaseLocalDownload
		job.Stage = "离线 fake 本地交付完成；不计真实链验收"
		job.Artifacts = []ArtifactRecord{record}
		job.LastError = nil
	}); err != nil {
		return
	}
	o.emit("artifact", id, "info", "本地交付: "+record.DeliveryPath)
}

func retryableStatus(err *contracts.Error) bool {
	if err.Retryable {
		return true
	}
	switch err.Code {
	case contracts.CodeTemporarilyUnavailable, contracts.CodeRateLimited, contracts.CodeTimeout, contracts.CodeProviderUnavailable:
		return true
	default:
		return false
	}
}

func waitPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (o *Orchestrator) poll(ctx context.Context, id string, run *runState, provider contracts.Provider, providerRef string) {
	job, err := o.Store.Get(id)
	if err != nil {
		o.emit("error", id, "error", "V3 job read failed before polling: "+err.Error())
		return
	}
	maxPolls := job.Config.Render.MaxPolls
	interval := time.Duration(job.Config.Render.PollIntervalMS) * time.Millisecond
	for attempt := 1; attempt <= maxPolls; attempt++ {
		if o.locallyCancelled(ctx, id) {
			o.cancelled(id, "fake 取消已完成")
			return
		}
		status, err := provider.Status(ctx, providerRef)
		if _, updateErr := o.update(id, func(job *Job) {
			job.PollAttempts = attempt
			if !job.Status.Terminal() && job.CancelOutcome != "cancelled" {
				job.Status = contracts.JobRunning
			}
		}); updateErr != nil {
			closeDiscarded(status.Artifacts)
			return
		}
		if err != nil {
			normalized := contracts.NormalizeError(err)
			if retryableStatus(normalized) && attempt < maxPolls && ctx.Err() == nil {
				o.emit("log", id, "warn", fmt.Sprintf("临时 Status 错误，第 %d/%d 次有界轮询后重试", attempt, maxPolls))
				if waitPoll(ctx, interval) == nil {
					continue
				}
			}
			if o.locallyCancelled(ctx, id) {
				o.cancelled(id, "fake 取消已完成")
			} else {
				o.fail(id, "fake Status 失败", normalized)
			}
			return
		}
		switch status.Outcome {
		case contracts.StatusPending:
			closeDiscarded(status.Artifacts)
			if len(status.Artifacts) != 0 {
				o.fail(id, "待处理 Status 携带 Artifact", contracts.NewError(contracts.CodeArtifactInvalid, "pending status returned artifacts"))
				return
			}
			if attempt == maxPolls {
				o.fail(id, "fake 轮询达到上限", contracts.NewError(contracts.CodeTimeout, "bounded fake polling exhausted"))
				return
			}
			if err := waitPoll(ctx, interval); err != nil {
				if o.locallyCancelled(ctx, id) {
					o.cancelled(id, "fake 取消已完成")
				} else {
					o.fail(id, "fake 轮询中断", err)
				}
				return
			}
		case contracts.StatusFailed:
			closeDiscarded(status.Artifacts)
			err := status.Error
			if err == nil {
				err = contracts.NewError(contracts.CodeProviderFailure, "fake job failed without an error")
			}
			o.fail(id, "fake 异步执行失败", contracts.NormalizeError(err))
			return
		case contracts.StatusCancelled:
			closeDiscarded(status.Artifacts)
			if _, err := o.update(id, func(job *Job) {
				if job.CancelOutcome == "" {
					job.CancelOutcome = "provider_cancelled"
				}
			}); err != nil {
				return
			}
			o.cancelled(id, "fake 上游已取消")
			return
		case contracts.StatusSucceeded:
			o.deliver(ctx, id, status.Artifacts)
			return
		default:
			closeDiscarded(status.Artifacts)
			o.fail(id, "fake Status 结果无效", contracts.NewError(contracts.CodeProviderFailure, "unknown status outcome"))
			return
		}
	}
}

// Cancel uses the exact Provider instance and reference retained by the run.
// Unsupported and failed cancellations are outcomes, not false success.
func (o *Orchestrator) Cancel(id string) (*Job, error) {
	job, err := o.Store.Get(id)
	if err != nil {
		return nil, err
	}
	if !job.Status.Active() {
		return nil, fmt.Errorf("V3 job %s is not active", id)
	}
	o.mu.Lock()
	run := o.runs[id]
	o.mu.Unlock()
	if run == nil {
		if job.Status != contracts.JobQueued {
			return nil, errors.New("V3 job is not active in this process")
		}
		return o.update(id, func(job *Job) {
			job.CancelRequested = true
			job.Status = contracts.JobCancelled
			job.CancelOutcome = "local_only"
			job.Stage = "尚未提交 fake；仅本地取消"
		})
	}
	if _, err := o.update(id, func(job *Job) {
		job.CancelRequested = true
		job.Status = contracts.JobCancelRequested
		job.Stage = "正在取消离线 fake 任务"
	}); err != nil {
		return nil, err
	}

	run.mu.Lock()
	defer run.mu.Unlock()
	if run.providerRef == "" {
		switch {
		case run.submitUnknown:
			updated, err := o.update(id, func(job *Job) {
				job.Status = contracts.JobNeedsReview
				job.CancelOutcome = "unknown"
				job.Stage = "提交结果未知，无法确认 fake 取消"
			})
			if err != nil {
				return nil, err
			}
			run.localOnly = true
			run.cancel()
			return updated, nil
		case run.submitAttempted:
			return nil, errors.New("fake submission has already failed; there is no remote job to cancel")
		default:
			updated, err := o.update(id, func(job *Job) {
				job.CancelOutcome = "local_only"
				job.Stage = "提交前本地取消"
			})
			if err != nil {
				return nil, err
			}
			run.localOnly = true
			run.cancel()
			return updated, nil
		}
	}
	if run.provider == nil {
		return nil, errors.New("fake Provider instance is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, cancelErr := run.provider.Cancel(ctx, run.providerRef)
	if cancelErr != nil {
		normalized := contracts.NormalizeError(cancelErr)
		return o.update(id, func(job *Job) {
			job.Status = contracts.JobRunning
			job.CancelOutcome = "error"
			job.CancelError = &contracts.JobError{Code: string(normalized.Code), Message: normalized.Message}
			job.Stage = "fake 取消请求失败；任务继续有界轮询"
		})
	}
	if !result.Supported {
		return o.update(id, func(job *Job) {
			job.Status = contracts.JobRunning
			job.CancelOutcome = "unsupported"
			job.CancelError = nil
			job.Stage = "fake 不支持取消；任务继续有界轮询"
		})
	}
	if !result.Cancelled {
		return o.update(id, func(job *Job) {
			job.Status = contracts.JobRunning
			job.CancelOutcome = "not_cancelled"
			job.CancelError = &contracts.JobError{Code: string(contracts.CodeConflict), Message: "fake provider supports cancellation but did not cancel the job"}
			job.Stage = "fake 未确认取消；任务继续有界轮询"
		})
	}
	updated, err := o.update(id, func(job *Job) {
		job.CancelOutcome = "cancelled"
		job.CancelError = nil
		job.Stage = "fake 上游已确认取消"
	})
	if err != nil {
		return nil, err
	}
	run.cancel()
	return updated, nil
}
