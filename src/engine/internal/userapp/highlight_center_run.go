package userapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/duration"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/shared/centerproc"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/store"
	"fengshen-slicer/engine/internal/user/timbre"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
	"fengshen-slicer/engine/modelclient/safefs"
)

func runCenterTaskToCompletion(events chan<- engine.Event, run func(chan<- engine.Event) error) error {
	inner := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	var completed, failed *engine.Event
	go func() {
		defer close(forwarded)
		for event := range inner {
			switch event.Type {
			case engine.EvAllDone, engine.EvPartialDone:
				copy := event
				completed = &copy
			case engine.EvError:
				if failed == nil {
					copy := event
					failed = &copy
				}
			default:
				events <- event
			}
		}
	}()
	err := run(inner)
	close(inner)
	<-forwarded
	if failed != nil {
		err = errors.Join(err, errors.New(failed.Msg))
	}
	if err != nil {
		return err
	}
	if completed == nil {
		return errors.New("center_task_terminal_missing")
	}
	events <- *completed
	return nil
}

func centerCatalogExecution(snapshot config.FrozenCenterExecution) (catalog.Execution, error) {
	if err := snapshot.Validate(); err != nil {
		return catalog.Execution{}, err
	}
	hash, err := catalog.PublicConfigSHA256(snapshot)
	if err != nil {
		return catalog.Execution{}, err
	}
	return catalog.Execution{
		AnalysisChain:      domain.AnalysisChain(snapshot.AnalysisChain),
		AudioFeatureSchema: snapshot.AudioFeatureSchema, PromptVersion: snapshot.PromptVersion,
		ModelExecution: domain.ModelExecutionCenter, ScoreRoute: domain.ScoreRouteCenter,
		Center: &catalog.CenterExecutionIdentity{SnapshotSHA256: hash, Export: snapshot.Export},
	}, nil
}

func applyCenterPipelineOptions(options *pipeline.Options, snapshot config.FrozenCenterExecution) {
	options.AnalysisChain = domain.AnalysisChain(snapshot.AnalysisChain)
	options.RequireLocalVision = snapshot.VisionEnabled
	options.LocalVisionAvailable = snapshot.VisionEnabled
	// The center shares one persistent llama-server across concurrent score jobs
	// (--parallel N, reference-counted session); review up to N candidates at once.
	// The stop-rule still commits in strict order and discards in-flight results
	// once the target is reached, so parallelism only speeds selection up.
	options.CandidateWorkers = snapshot.Analysis.Quality.CandidateWorkers
	options.MaxCandidatesPerEpisode = snapshot.Analysis.Quality.MaxCandidatesPerEpisode
	limits := snapshot.Export.Policy.ExportDurationSeconds
	if snapshot.ExportOverride != nil {
		limits = *snapshot.ExportOverride
	}
	options.ExportMinDurationSec = limits.Min
	options.ExportMaxDurationSec = limits.Max
	options.ExportFPS = duration.FrameRate{Num: 30, Den: 1}
}

func (s *server) runCenterHighlightTask(
	ctx context.Context, tk *store.Task, cfg *config.Config, vf engine.Verifier,
	taskInfo json.RawMessage, events chan<- engine.Event, progress *engine.HighlightProgressEmitter,
	snapshot config.FrozenCenterExecution,
) error {
	if vf == nil || s.guard == nil {
		return fmt.Errorf("高光任务需要有效的设备授权")
	}
	if err := vf.Check(ctx); err != nil {
		return err
	}
	core, version, err := vf.Fetch(ctx, taskInfo)
	if err != nil {
		return err
	}
	if core == nil || centerTimbreSelection(core.Dedup) != snapshot.Timbre {
		if core != nil {
			*core = config.CoreProfile{}
		}
		return errors.New("center_timbre_configuration_changed")
	}
	preparedVerifier := &prefetchedVerifier{delegate: vf, core: core, version: version}
	defer preparedVerifier.zeroize(cfg)
	vf = preparedVerifier
	s.applyRuntimeHighlightOverrides(&snapshot, core, cfg, tk.ParamsJSON)
	identity, err := centerCatalogExecution(snapshot)
	if err != nil {
		return err
	}
	ffmpegPath, ffprobePath, source := s.runner.Snapshot()
	if source == "" {
		return fmt.Errorf("ffmpeg 尚未就绪")
	}
	mediaClient := s.highlightMedia(ffmpegPath, ffprobePath, snapshot.Media.SceneThreshold)
	episodes, err := userHighlightEpisodesForRun(tk, identity.AnalysisChain == domain.AnalysisChainAudioTextStreamV1)
	if err != nil {
		return err
	}
	var subtitlePlan *subtitleCenterPlan
	if mode := cfg.Subtitle.ProcessorConfig().Mode; mode == "remove" || mode == "remaster" {
		if err := s.ensureCenter(ctx); err != nil {
			return err
		}
		caps, err := s.readCenterCapabilities(ctx)
		if err != nil {
			return err
		}
		subtitlePlan, err = highlightSubtitleCenterPlan(cfg, caps, snapshot.Bindings)
		if err != nil {
			return err
		}
	}
	journalHash, err := subtitleCenterJournalHash(identity.Center.SnapshotSHA256, subtitlePlan, false)
	if err != nil {
		return err
	}
	journal, err := openCenterJobJournal(tk.WorkDir, fmt.Sprint(tk.ID), journalHash)
	if err != nil {
		return err
	}
	if err := journal.allowAnalysisResume(tk.WorkDir, identity); err != nil {
		return err
	}
	if err := s.ensureCenter(ctx); err != nil {
		return err
	}
	shared, err := s.modelCenter()
	if err != nil {
		return err
	}
	client, ok := shared.(*integration.Client)
	if !ok {
		return errors.New("center_identity_unconfirmed")
	}
	refs := make([]integration.ExecutionBindingRef, 0, len(snapshot.Bindings))
	bindings := make([]highlightclient.Binding, 0, len(snapshot.Bindings))
	mediaBindings := make([]mediaclient.Binding, 0, 2)
	removeBound := false
	for _, binding := range snapshot.Bindings {
		refs = append(refs, binding.Binding)
		removeBound = removeBound || binding.Binding.Scene == integration.SceneSubtitleRemove
		if binding.Binding.Scene == "timbre.separate" || binding.Binding.Scene == "timbre.convert" {
			mediaBindings = append(mediaBindings, mediaclient.Binding{Binding: binding.Binding, Component: binding.Component})
		} else {
			bindings = append(bindings, highlightclient.Binding{Binding: binding.Binding, Component: binding.Component})
		}
	}
	if subtitlePlan != nil {
		if !removeBound {
			refs = append(refs, subtitlePlan.Remove.Binding)
			bindings = append(bindings, subtitlePlan.Remove)
		}
		if subtitlePlan.Rewrite != nil {
			refs = append(refs, subtitlePlan.Rewrite.Binding)
		}
	}
	return withCenterTaskSession(ctx, client, fmt.Sprint(tk.ID), refs, func(runCtx context.Context, session *integration.RuntimeSessionHandle) error {
		if err := journal.begin(); err != nil {
			return err
		}
		runtime := integration.NewRuntimeClient(client)
		defer runtime.CloseIdleConnections()
		adapter, err := highlightclient.New(runtime, session, bindings, journal.record, journal.recordCompletion, journal.recordRejection)
		if err != nil {
			return err
		}
		recoverable := highlightclient.NewRecoverable(adapter)
		var models timbre.Models
		var recoverableModels *mediaclient.RecoverableModels
		if len(mediaBindings) > 0 {
			mediaAdapter, mediaErr := mediaclient.New(runtime, session, mediaBindings, journal.recordMedia, func(path string) error {
				return safefs.PersistParents(path, tk.WorkDir)
			})
			if mediaErr != nil {
				return mediaErr
			}
			recoverableModels = mediaclient.NewRecoverableModels(mediaAdapter)
			models = recoverableModels
		}
		audioPreparer, audioAnalyzer := s.highlightAudio(ffmpegPath, ffprobePath, identity.AnalysisChain)
		var subtitleCenter *replaceableSubtitleCenter
		subtitleOptions := engine.SubtitleOptions{}
		if subtitlePlan != nil {
			state, err := newSubtitleCenterState(runtime, session, adapter, subtitlePlan, snapshot.VADEnabled, journal)
			if err != nil {
				return err
			}
			subtitleCenter, err = newReplaceableSubtitleCenter(state, audioPreparer, tk.WorkDir)
			if err != nil {
				return err
			}
			subtitleCenter.transcripts, err = openSubtitleTranscriptStore(tk.WorkDir)
			if err != nil {
				return err
			}
			subtitleCenter.diagnostic = func(message string) {
				events <- engine.Event{Type: engine.EvLog, Msg: message}
			}
			subtitleOptions = subtitleCenter.options()
		}
		var recoveryMu sync.Mutex
		recoverStreaming := func(recoverCtx context.Context) error {
			recoveryMu.Lock()
			defer recoveryMu.Unlock()
			if err := s.ensureCenter(recoverCtx); err != nil {
				return err
			}
			runtime.CloseIdleConnections()
			return withCenterTaskSession(recoverCtx, client, fmt.Sprint(tk.ID), refs, func(_ context.Context, nextSession *integration.RuntimeSessionHandle) error {
				next, err := highlightclient.New(runtime, nextSession, bindings, journal.record, journal.recordCompletion, journal.recordRejection)
				if err != nil {
					return err
				}
				var nextSubtitle *subtitleCenterState
				if subtitleCenter != nil {
					nextSubtitle, err = newSubtitleCenterState(runtime, nextSession, next, subtitlePlan, snapshot.VADEnabled, journal)
					if err != nil {
						return err
					}
				}
				if err := recoverable.Replace(next); err != nil {
					return err
				}
				if subtitleCenter != nil {
					if err := subtitleCenter.Replace(nextSubtitle); err != nil {
						return err
					}
				}
				if recoverableModels != nil {
					nextMedia, err := mediaclient.New(runtime, nextSession, mediaBindings, journal.recordMedia, func(path string) error {
						return safefs.PersistParents(path, tk.WorkDir)
					})
					if err != nil {
						return err
					}
					return recoverableModels.Replace(nextMedia)
				}
				return nil
			})
		}
		dependencies := pipeline.Dependencies{
			Scorer: recoverable.Scorer("highlight.score"), Media: mediaClient,
			AudioPreparer: audioPreparer, AudioAnalyzer: audioAnalyzer,
			RecoverStreaming: recoverStreaming,
			TranscriberFactory: func(string) transcript.Transcriber {
				var backend transcript.Transcriber = recoverable.Transcriber(snapshot.VADEnabled)
				if snapshot.Media.SubtitleEnabled {
					backend = &transcript.SidecarTranscriber{Backend: backend}
				}
				if subtitleCenter != nil {
					return subtitleTranscriptCapture{backend: backend, store: subtitleCenter.transcripts}
				}
				return backend
			},
			StreamingTranscriberFactory: func(string) transcript.StreamingTranscriber {
				var backend transcript.StreamingTranscriber = recoverable.StreamingTranscriber(snapshot.VADEnabled)
				if snapshot.Media.SubtitleEnabled {
					backend = &transcript.SidecarStreamingTranscriber{Backend: backend}
				}
				if subtitleCenter != nil {
					return subtitleStreamTranscriptCapture{backend: backend, store: subtitleCenter.transcripts}
				}
				return backend
			},
			StageProgress: func(stage pipeline.Stage, message string, percent int) {
				progress.Analysis(string(stage), message, percent)
			},
			Log: func(message string) {
				events <- engine.Event{Type: engine.EvLog, Msg: message}
			},
		}
		if snapshot.VisionEnabled {
			dependencies.LocalVision = recoverable.Scorer("highlight.vision")
		}
		projection := config.HighlightExecutionSnapshot{
			Analysis: snapshot.Analysis, AnalysisChain: snapshot.AnalysisChain,
			Local: config.HighlightLocalCfg{SubtitleEnabled: snapshot.Media.SubtitleEnabled, SceneThreshold: snapshot.Media.SceneThreshold},
		}
		if err := s.runPreparedHighlightWithSubtitles(runCtx, tk, cfg, vf, taskInfo, events, progress, mediaClient, identity, episodes, dependencies, projection, snapshot, models, journal.beforeSourceCleanup, subtitleOptions); err != nil {
			return errors.Join(err, journal.finish())
		}
		return journal.finish()
	})
}

// applyRuntimeHighlightOverrides 与主链路同规格:每次运行以本次 verify-task 全量
// 下发为调参 base,本地覆盖层恒胜同名字段。本地来源是任务快照的 highlight 投影块;
// 旧快照缺该块时回落当前 config.json(与创建时叠加同源)。冻结快照的 Analysis 只是
// 创建时记录,执行身份按合并后的快照哈希,服务器调参变化会使旧分析缓存失效。
func (s *server) applyRuntimeHighlightOverrides(snapshot *config.FrozenCenterExecution, core *config.CoreProfile, cfg *config.Config, paramsJSON string) {
	override, export := cfg.HighlightOverride, cfg.HighlightExportOverride
	if !centerTaskPersistsLocalHighlight(paramsJSON) {
		if disk, err := s.loadConfig(); err == nil {
			override, export = disk.HighlightOverride, disk.HighlightExportOverride
		}
	}
	snapshot.Analysis = config.ApplyHighlightLocalOverride(core.Highlight.HighlightAnalysisCfg, override)
	if core.Highlight.Media != (config.HighlightMediaCfg{}) {
		snapshot.Media = config.CenterMediaConfig{SubtitleEnabled: core.Highlight.Media.SubtitleEnabled, SceneThreshold: core.Highlight.Media.SceneThreshold}
	}
	if export != nil {
		limits := export.ExportDurationSeconds
		snapshot.ExportOverride = &limits
	} else if core.Highlight.Export != nil {
		// 服务器时长是本地未覆盖时的有效 base;不能只冻结创建时的草稿值。
		limits := core.Highlight.Export.ExportDurationSeconds
		snapshot.ExportOverride = &limits
	}
}

func centerTaskPersistsLocalHighlight(paramsJSON string) bool {
	var object map[string]json.RawMessage
	if json.Unmarshal([]byte(paramsJSON), &object) != nil {
		return false
	}
	_, exists := object["highlight"]
	return exists
}

type centerJobJournal struct {
	mu      sync.Mutex
	path    string
	data    centerJobJournalData
	persist func(string, string) error
}

type centerJobJournalData struct {
	Schema         int                           `json:"schema"`
	TaskID         string                        `json:"task_id"`
	SnapshotSHA256 string                        `json:"snapshot_sha256"`
	Active         bool                          `json:"active"`
	OwnerID        string                        `json:"owner_id,omitempty"`
	Jobs           []integration.RuntimeSnapshot `json:"jobs"`
	MediaRequests  []centerMediaReceipt          `json:"media_requests,omitempty"`
	Rejected       []centerJobRejection          `json:"rejected,omitempty"`
}

// centerJobRejection accounts for a center job that succeeded but whose result
// the client rejected (per-episode failure). It is a terminal disposition: the
// result was fetched and judged unusable, so no completion receipt is stored and
// the job must not be treated as an unresolved leak by the resume/finish gates.
type centerJobRejection struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"session_id"`
	RequestID  string    `json:"request_id"`
	Code       string    `json:"code"`
	RejectedAt time.Time `json:"rejected_at"`
}

func openCenterJobJournal(workDir, taskID, snapshotHash string) (*centerJobJournal, error) {
	return openCenterJobJournalFile(workDir, "highlight_center_jobs.json", taskID, snapshotHash)
}

func openCenterJobJournalFile(workDir, filename, taskID, snapshotHash string) (*centerJobJournal, error) {
	j := &centerJobJournal{path: filepath.Join(workDir, filename), data: centerJobJournalData{Schema: 1, TaskID: taskID, SnapshotSHA256: snapshotHash, Jobs: []integration.RuntimeSnapshot{}}, persist: safefs.PersistParents}
	file, err := os.Open(j.path)
	if os.IsNotExist(err) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, errors.New("center_job_receipt_invalid")
	}
	raw, err := io.ReadAll(io.LimitReader(file, (16<<20)+1))
	if err != nil || len(raw) > 16<<20 {
		return nil, errors.New("center_job_receipt_invalid")
	}
	var saved centerJobJournalData
	if domain.DecodeCenterJSON(raw, &saved) != nil || saved.Schema != 1 || saved.TaskID != taskID || saved.SnapshotSHA256 != snapshotHash || !centerOwnerID.MatchString(saved.OwnerID) || len(saved.Jobs) > 32768 {
		return nil, errors.New("center_job_receipt_invalid")
	}
	jobs, requests := map[string]bool{}, map[string]bool{}
	for _, receipt := range saved.Jobs {
		request := receipt.SessionID + ":" + receipt.RequestID
		if !validCenterReceipt(receipt, taskID) || jobs[receipt.ID] || requests[request] {
			return nil, errors.New("center_job_receipt_invalid")
		}
		jobs[receipt.ID], requests[request] = true, true
	}
	if !validCenterMediaJournal(saved) {
		return nil, errors.New("center_job_receipt_invalid")
	}
	if !validCenterRejections(saved) {
		return nil, errors.New("center_job_receipt_invalid")
	}
	j.data = saved
	for _, s := range saved.Jobs {
		if s.Acknowledged {
			if _, err := j.loadCompletion(s); err != nil {
				return nil, err
			}
		}
	}
	for _, r := range saved.MediaRequests {
		if r.Snapshot != nil && r.Snapshot.Acknowledged {
			if _, err := j.loadCompletion(*r.Snapshot); err != nil {
				return nil, err
			}
		}
	}
	return j, nil
}

func (j *centerJobJournal) allowAnalysisResume(workDir string, identity catalog.Execution) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if centerMediaUnresolved(j.data.MediaRequests) {
		return errors.New("center_job_outcome_unresolved")
	}
	for _, s := range j.data.Jobs {
		if s.State == "succeeded" && !s.Acknowledged && !centerJobRejected(j.data, s.ID) {
			return errors.New("center_job_outcome_unresolved")
		}
		if s.Acknowledged {
			if _, err := j.loadCompletion(s); err != nil {
				return err
			}
		}
	}
	if !j.data.Active {
		return nil
	}
	if identity.AnalysisChain == domain.AnalysisChainAudioTextStreamV1 {
		existing, err := catalog.NewStreamStore(workDir).Load()
		if err != nil || existing.Execution.Center == nil || *existing.Execution.Center != *identity.Center {
			return errors.New("center_job_outcome_unresolved")
		}
		switch existing.Analysis.State {
		case catalog.StreamStateTargetReached, catalog.StreamStateExhausted:
			return nil
		case catalog.StreamStateRunning:
			if j.data.OwnerID != centerproc.ProcessOwnerID() && centerproc.CanResumeOrphanedCenterJobs() {
				return nil
			}
		}
		return errors.New("center_job_outcome_unresolved")
	}
	existing, err := catalog.NewStore(workDir).Load()
	if err != nil || existing.Execution.Center == nil || *existing.Execution.Center != *identity.Center {
		return errors.New("center_job_outcome_unresolved")
	}
	return nil
}

var centerOwnerID = regexp.MustCompile(`^$|^[a-f0-9]{32}$`)
var centerReceiptID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var centerReceiptDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var centerReceiptCode = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{0,128}$`)

func validCenterReceipt(v integration.RuntimeSnapshot, taskID string) bool {
	if v.TaskID != taskID || !centerReceiptID.MatchString(v.ID) || !centerReceiptID.MatchString(v.SessionID) || !centerReceiptID.MatchString(v.RequestID) || v.Binding.Validate() != nil || !centerReceiptDigest.MatchString(v.BodySHA256) || !centerReceiptCode.MatchString(v.Code) || v.Cursor == 0 || v.CreatedAt.IsZero() {
		return false
	}
	if !v.State.Terminal() && v.State != "queued" && v.State != "loading" && v.State != "running" {
		return false
	}
	return (v.StartedAt.IsZero() || !v.StartedAt.Before(v.CreatedAt)) && (!v.State.Terminal() || !v.FinishedAt.IsZero() && !v.FinishedAt.Before(v.CreatedAt))
}

// validCenterRejections ensures every rejection points at a real succeeded,
// unacknowledged job of this task, so a rejection can never mask an acked job or
// a job that never reached the center.
func validCenterRejections(data centerJobJournalData) bool {
	byID := map[string]integration.RuntimeSnapshot{}
	for _, s := range data.Jobs {
		byID[s.ID] = s
	}
	seen := map[string]bool{}
	for _, r := range data.Rejected {
		if seen[r.ID] || !centerReceiptID.MatchString(r.ID) || !centerReceiptID.MatchString(r.SessionID) || !centerReceiptID.MatchString(r.RequestID) || !centerReceiptCode.MatchString(r.Code) || r.RejectedAt.IsZero() {
			return false
		}
		s, ok := byID[r.ID]
		if !ok || s.State != "succeeded" || s.Acknowledged || s.SessionID != r.SessionID || s.RequestID != r.RequestID {
			return false
		}
		seen[r.ID] = true
	}
	return true
}

func centerJobRejected(data centerJobJournalData, id string) bool {
	for _, r := range data.Rejected {
		if r.ID == id {
			return true
		}
	}
	return false
}

func (j *centerJobJournal) write(data centerJobJournalData) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(data); err != nil {
		return err
	}
	if len(data.Jobs) > 32768 || buffer.Len() > 16<<20 {
		return errors.New("center_job_receipt_full")
	}
	if err := catalog.WriteJSONAtomic(j.path, data); err != nil {
		return err
	}
	if err := j.persist(j.path, filepath.Dir(j.path)); err != nil {
		return err
	}
	j.data = data
	return nil
}

func (j *centerJobJournal) begin() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	next := j.data
	next.Active = true
	next.OwnerID = centerproc.ProcessOwnerID()
	return j.write(next)
}

func (j *centerJobJournal) finish() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if centerMediaUnresolved(j.data.MediaRequests) {
		return errors.New("center_job_outcome_unresolved")
	}
	for _, s := range j.data.Jobs {
		if s.State == "succeeded" && !s.Acknowledged && !centerJobRejected(j.data, s.ID) {
			return errors.New("center_job_outcome_unresolved")
		}
		if s.Acknowledged {
			if _, err := j.loadCompletion(s); err != nil {
				return err
			}
		}
	}
	next := j.data
	next.Active = false
	return j.write(next)
}

func (j *centerJobJournal) record(snapshot integration.RuntimeSnapshot) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !validCenterReceipt(snapshot, j.data.TaskID) {
		return errors.New("center_job_receipt_invalid")
	}
	if snapshot.Acknowledged {
		if snapshot.State != "succeeded" {
			return errors.New("center_job_receipt_invalid")
		}
		if _, err := j.loadCompletion(snapshot); err != nil {
			return err
		}
	}
	next := j.data
	next.Jobs = append([]integration.RuntimeSnapshot{}, j.data.Jobs...)
	if snapshot.Acknowledged {
		next.Rejected = dropCenterRejection(next.Rejected, snapshot.ID)
	}
	for index, old := range next.Jobs {
		if old.ID == snapshot.ID {
			if old.SessionID != snapshot.SessionID || old.TaskID != snapshot.TaskID || old.Binding != snapshot.Binding || old.RequestID != snapshot.RequestID || old.BodySHA256 != snapshot.BodySHA256 || old.CreatedAt != snapshot.CreatedAt || old.State.Terminal() && old.State != snapshot.State || snapshot.Cursor < old.Cursor || old.Acknowledged && !snapshot.Acknowledged {
				return errors.New("center_job_receipt_invalid")
			}
			next.Jobs[index] = snapshot
			return j.write(next)
		}
		if old.SessionID == snapshot.SessionID && old.RequestID == snapshot.RequestID {
			return errors.New("center_job_receipt_invalid")
		}
	}
	next.Jobs = append(next.Jobs, snapshot)
	return j.write(next)
}

func dropCenterRejection(rejections []centerJobRejection, id string) []centerJobRejection {
	out := rejections[:0:0]
	for _, r := range rejections {
		if r.ID != id {
			out = append(out, r)
		}
	}
	return out
}

// recordRejection durably accounts for a succeeded center job whose result the
// client rejected. It never applies to acked jobs (those already carry a
// completion) and is idempotent per job so a retry cannot duplicate it.
func (j *centerJobJournal) recordRejection(snapshot integration.RuntimeSnapshot, code string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !validCenterReceipt(snapshot, j.data.TaskID) || snapshot.State != "succeeded" || snapshot.Acknowledged || !centerReceiptCode.MatchString(code) {
		return errors.New("center_job_receipt_invalid")
	}
	var target *integration.RuntimeSnapshot
	for i := range j.data.Jobs {
		if j.data.Jobs[i].ID == snapshot.ID {
			target = &j.data.Jobs[i]
			break
		}
	}
	if target == nil || target.State != "succeeded" || target.Acknowledged || target.SessionID != snapshot.SessionID || target.RequestID != snapshot.RequestID {
		return errors.New("center_job_receipt_invalid")
	}
	for _, r := range j.data.Rejected {
		if r.ID == snapshot.ID {
			return nil
		}
	}
	next := j.data
	next.Rejected = append(append([]centerJobRejection{}, j.data.Rejected...), centerJobRejection{
		ID: snapshot.ID, SessionID: snapshot.SessionID, RequestID: snapshot.RequestID, Code: code, RejectedAt: time.Now().UTC(),
	})
	return j.write(next)
}
