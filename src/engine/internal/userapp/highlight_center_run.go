package userapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/store"
	"fengshen-slicer/engine/internal/user/timbre"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
	"fengshen-slicer/engine/modelclient/safefs"
	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/duration"
	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/generation_server/highlight/pipeline"
	"fengshen-slicer/generation_server/highlight/transcript"
)

func runCenterTaskToCompletion(events chan<- engine.Event, run func(chan<- engine.Event) error) error {
	inner := make(chan engine.Event, 256)
	forwarded := make(chan struct{})
	var completed, failed *engine.Event
	go func() {
		defer close(forwarded)
		for event := range inner {
			switch event.Type {
			case engine.EvAllDone:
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
	// The center executes one heavy model job at a time; parallel reviews expire in its queue.
	options.CandidateWorkers = 1
	options.ExportMinDurationSec = snapshot.Export.Policy.ExportDurationSeconds.Min
	options.ExportMaxDurationSec = snapshot.Export.Policy.ExportDurationSeconds.Max
	options.ExportFPS = duration.FrameRate{Num: 30, Den: 1}
}

func (s *server) runCenterHighlightTask(
	ctx context.Context, tk *store.Task, cfg *config.Config, vf engine.Verifier,
	taskInfo json.RawMessage, events chan<- engine.Event, progress *engine.HighlightProgressEmitter,
	snapshot config.FrozenCenterExecution,
) error {
	identity, err := centerCatalogExecution(snapshot)
	if err != nil {
		return err
	}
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
	if core == nil || centerTimbreSelection(core.Dedup.AudioTimbre) != snapshot.Timbre {
		if core != nil {
			*core = config.CoreProfile{}
		}
		return errors.New("center_timbre_configuration_changed")
	}
	preparedVerifier := &prefetchedVerifier{delegate: vf, core: core, version: version}
	defer preparedVerifier.zeroize(cfg)
	vf = preparedVerifier
	ffmpegPath, ffprobePath, source := s.runner.Snapshot()
	if source == "" {
		return fmt.Errorf("ffmpeg 尚未就绪")
	}
	mediaClient := s.highlightMedia(ffmpegPath, ffprobePath, snapshot.Media.SceneThreshold)
	if _, ok := mediaClient.(centerExportVerifier); !ok {
		return media.ErrInvalidExport
	}
	episodes, err := userHighlightEpisodes(tk)
	if err != nil {
		return err
	}
	journal, err := openCenterJobJournal(tk.WorkDir, fmt.Sprint(tk.ID), identity.Center.SnapshotSHA256)
	if err != nil {
		return err
	}
	if err := journal.allowAnalysisResume(tk.WorkDir, identity); err != nil {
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
	for _, binding := range snapshot.Bindings {
		refs = append(refs, binding.Binding)
		if binding.Binding.Scene == "timbre.separate" || binding.Binding.Scene == "timbre.convert" {
			mediaBindings = append(mediaBindings, mediaclient.Binding{Binding: binding.Binding, Component: binding.Component})
		} else {
			bindings = append(bindings, highlightclient.Binding{Binding: binding.Binding, Component: binding.Component})
		}
	}
	return withCenterTaskSession(ctx, client, fmt.Sprint(tk.ID), refs, func(runCtx context.Context, session *integration.RuntimeSessionHandle) error {
		if err := journal.begin(); err != nil {
			return err
		}
		runtime := integration.NewRuntimeClient(client)
		defer runtime.CloseIdleConnections()
		adapter, err := highlightclient.New(runtime, session, bindings, journal.record, journal.recordCompletion)
		if err != nil {
			return err
		}
		var models timbre.Models
		if len(mediaBindings) > 0 {
			models, err = mediaclient.New(runtime, session, mediaBindings, journal.recordMedia, func(path string) error {
				return safefs.PersistParents(path, tk.WorkDir)
			})
			if err != nil {
				return err
			}
		}
		audioPreparer, audioAnalyzer := s.highlightAudio(ffmpegPath, ffprobePath, identity.AnalysisChain)
		dependencies := pipeline.Dependencies{
			Scorer: adapter.Scorer("highlight.score"), Media: mediaClient,
			AudioPreparer: audioPreparer, AudioAnalyzer: audioAnalyzer,
			TranscriberFactory:          func(string) transcript.Transcriber { return adapter.Transcriber(snapshot.VADEnabled) },
			StreamingTranscriberFactory: func(string) transcript.StreamingTranscriber { return adapter.StreamingTranscriber(snapshot.VADEnabled) },
			StageProgress: func(stage pipeline.Stage, message string, percent int) {
				progress.Analysis(string(stage), message, percent)
			},
		}
		if snapshot.VisionEnabled {
			dependencies.LocalVision = adapter.Scorer("highlight.vision")
		}
		projection := config.HighlightExecutionSnapshot{
			Analysis: snapshot.Analysis, AnalysisChain: snapshot.AnalysisChain,
			Local:       config.HighlightLocalCfg{SubtitleEnabled: snapshot.Media.SubtitleEnabled, SceneThreshold: snapshot.Media.SceneThreshold},
			LocalVision: config.HighlightLocalVisionCfg{Enabled: snapshot.VisionEnabled},
		}
		if err := s.runPreparedHighlight(runCtx, tk, cfg, vf, taskInfo, events, progress, mediaClient, identity, episodes, dependencies, projection, &snapshot, models, journal.beforeSourceCleanup); err != nil {
			return errors.Join(err, journal.finish())
		}
		return journal.finish()
	})
}

type centerExportVerifier interface {
	VerifyExport(context.Context, string, int) (media.ExportInfo, error)
}

func centerSourceExportDuration(source engine.SourceVersion) int {
	return int(math.Round(source.SourceEnd - source.SourceStart))
}

func centerOutputValidator(client highlightTaskMedia, snapshot config.FrozenCenterExecution, workDir string) func(context.Context, engine.SourceVersion, string) error {
	return func(ctx context.Context, source engine.SourceVersion, output string) error {
		verifier, ok := client.(centerExportVerifier)
		if !ok {
			return media.ErrInvalidExport
		}
		expectedSeconds := centerSourceExportDuration(source)
		info, err := verifier.VerifyExport(ctx, output, expectedSeconds)
		evidence := struct {
			Seq              int                    `json:"seq"`
			RequestedSeconds int                    `json:"requested_seconds"`
			PolicyRef        domain.ExportPolicyRef `json:"policy_ref"`
			Measurements     media.ExportInfo       `json:"measurements"`
			Valid            bool                   `json:"valid"`
		}{source.Seq, expectedSeconds, snapshot.Export.PolicyRef, info, err == nil}
		writeErr := catalog.WriteJSONAtomic(filepath.Join(workDir, fmt.Sprintf("highlight_export_%04d.json", source.Seq)), evidence)
		return errors.Join(err, writeErr)
	}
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
	Jobs           []integration.RuntimeSnapshot `json:"jobs"`
	MediaRequests  []centerMediaReceipt          `json:"media_requests,omitempty"`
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
	if domain.DecodeCenterJSON(raw, &saved) != nil || saved.Schema != 1 || saved.TaskID != taskID || saved.SnapshotSHA256 != snapshotHash || len(saved.Jobs) > 32768 {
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
		if s.State == "succeeded" && !s.Acknowledged {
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
		if err != nil || existing.Execution.Center == nil || *existing.Execution.Center != *identity.Center || existing.Analysis.State != catalog.StreamStateTargetReached && existing.Analysis.State != catalog.StreamStateExhausted {
			return errors.New("center_job_outcome_unresolved")
		}
		return nil
	}
	existing, err := catalog.NewStore(workDir).Load()
	if err != nil || existing.Execution.Center == nil || *existing.Execution.Center != *identity.Center {
		return errors.New("center_job_outcome_unresolved")
	}
	return nil
}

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
	return j.write(next)
}

func (j *centerJobJournal) finish() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if centerMediaUnresolved(j.data.MediaRequests) {
		return errors.New("center_job_outcome_unresolved")
	}
	for _, s := range j.data.Jobs {
		if s.State == "succeeded" && !s.Acknowledged {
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
