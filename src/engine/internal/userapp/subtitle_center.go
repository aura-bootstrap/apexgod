package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/internal/shared/subtitlecue"
	"fengshen-slicer/engine/internal/shared/subtitleproc"
	"fengshen-slicer/engine/internal/shared/subtitletext"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/highlightclient"
)

type subtitleCenterPlan struct {
	Rewrite    *highlightclient.Binding
	Remove     highlightclient.Binding
	Transcribe highlightclient.Binding
}

func sameSubtitleCenterPlan(a, b subtitleCenterPlan) bool {
	if a.Transcribe != b.Transcribe || a.Remove != b.Remove || (a.Rewrite == nil) != (b.Rewrite == nil) {
		return false
	}
	return a.Rewrite == nil || *a.Rewrite == *b.Rewrite
}

func requiredSubtitleCapability(caps integration.RuntimeCapabilities, scene, component, protocol string) (highlightclient.Binding, error) {
	var empty highlightclient.Binding
	if caps.Schema != 1 {
		return empty, errors.New("center_identity_unconfirmed")
	}
	var found *integration.RuntimeCapability
	for i := range caps.Capabilities {
		if caps.Capabilities[i].Scene != scene {
			continue
		}
		if found != nil {
			return empty, errors.New("center_binding_stale")
		}
		found = &caps.Capabilities[i]
	}
	if found == nil || found.Binding == nil {
		return empty, fmt.Errorf("%w: %s", integration.ErrCenterBindingMissing, scene)
	}
	if found.State != integration.CapabilityAvailable && found.State != integration.CapabilityBusy {
		return empty, fmt.Errorf("%w: %s", integration.ErrCenterBindingMissing, found.State)
	}
	if found.Binding.Scene != scene || found.Binding.Validate() != nil {
		return empty, errors.New("center_binding_stale")
	}
	if found.Component == nil || found.Component.ID != component || found.Component.Protocol != protocol || found.Component.Validate(scene) != nil {
		return empty, fmt.Errorf("%w: %s/%s", integration.ErrCenterBindingMissing, scene, component)
	}
	return highlightclient.Binding{Binding: *found.Binding, Component: *found.Component}, nil
}

func standardSubtitleCenterPlan(cfg *config.Config, caps integration.RuntimeCapabilities) (*subtitleCenterPlan, error) {
	mode := cfg.Subtitle.ProcessorConfig().Mode
	if mode != subtitleproc.ModeRemove && mode != subtitleproc.ModeRemaster {
		return nil, nil
	}
	remove, err := requiredSubtitleCapability(caps, integration.SceneSubtitleRemove, "vsr-runner", integration.SubtitleRemoveProtocol)
	if err != nil {
		return nil, err
	}
	plan := &subtitleCenterPlan{Remove: remove}
	if mode == subtitleproc.ModeRemove {
		return plan, nil
	}
	transcribe, err := requiredSubtitleCapability(caps, "highlight.transcribe", "whisper-batch", domain.CenterWhisperBatchProtocol)
	if err != nil {
		return nil, err
	}
	plan.Transcribe = transcribe
	if cfg.Subtitle.Text.Rewrite {
		rewrite, err := requiredSubtitleCapability(caps, integration.SceneSubtitleRewrite, "llama-runtime", integration.SubtitleRewriteProtocol)
		if err != nil {
			return nil, err
		}
		plan.Rewrite = &rewrite
	}
	return plan, nil
}

func highlightSubtitleCenterPlan(cfg *config.Config, caps integration.RuntimeCapabilities, frozen []config.CenterExecutionBinding) (*subtitleCenterPlan, error) {
	mode := cfg.Subtitle.ProcessorConfig().Mode
	if mode != subtitleproc.ModeRemove && mode != subtitleproc.ModeRemaster {
		return nil, nil
	}
	plan := &subtitleCenterPlan{}
	removeFound := false
	for _, binding := range frozen {
		if binding.Binding.Scene != integration.SceneSubtitleRemove {
			continue
		}
		if removeFound {
			return nil, errors.New("center_binding_stale")
		}
		removeFound = true
		plan.Remove = highlightclient.Binding{Binding: binding.Binding, Component: binding.Component}
	}
	if removeFound {
		if plan.Remove.Binding.Validate() != nil || plan.Remove.Component.Validate(integration.SceneSubtitleRemove) != nil || plan.Remove.Component.ID != "vsr-runner" {
			return nil, fmt.Errorf("%w: subtitle.remove", integration.ErrCenterBindingMissing)
		}
		if plan.Remove.Component.Protocol != integration.SubtitleRemoveProtocol {
			return nil, errors.New("center_protocol_unsupported")
		}
	} else {
		remove, err := requiredSubtitleCapability(caps, integration.SceneSubtitleRemove, "vsr-runner", integration.SubtitleRemoveProtocol)
		if err != nil {
			return nil, err
		}
		plan.Remove = remove
	}
	if mode == subtitleproc.ModeRemove {
		return plan, nil
	}
	found := false
	for _, binding := range frozen {
		if binding.Binding.Scene != "highlight.transcribe" {
			continue
		}
		if found {
			return nil, errors.New("center_binding_stale")
		}
		found = true
		plan.Transcribe = highlightclient.Binding{Binding: binding.Binding, Component: binding.Component}
	}
	if !found || plan.Transcribe.Binding.Validate() != nil || plan.Transcribe.Component.Validate("highlight.transcribe") != nil {
		return nil, fmt.Errorf("%w: highlight.transcribe", integration.ErrCenterBindingMissing)
	}
	switch plan.Transcribe.Component.ID {
	case "whisper-batch":
		if plan.Transcribe.Component.Protocol != domain.CenterWhisperBatchProtocol {
			return nil, errors.New("center_protocol_unsupported")
		}
	case "whisper-stream":
		if plan.Transcribe.Component.Protocol != domain.CenterWhisperStreamProtocol {
			return nil, errors.New("center_protocol_unsupported")
		}
	default:
		return nil, fmt.Errorf("%w: highlight.transcribe", integration.ErrCenterBindingMissing)
	}
	if cfg.Subtitle.Text.Rewrite {
		rewrite, err := requiredSubtitleCapability(caps, integration.SceneSubtitleRewrite, "llama-runtime", integration.SubtitleRewriteProtocol)
		if err != nil {
			return nil, err
		}
		plan.Rewrite = &rewrite
	}
	return plan, nil
}

// The transcribe identity is already included in a highlight execution hash. A
// standard task has no such hash, so its journal includes both subtitle bindings.
func subtitleCenterJournalHash(base string, plan *subtitleCenterPlan, includeTranscribe bool) (string, error) {
	if plan == nil || plan.Rewrite == nil && !includeTranscribe && plan.Remove.Binding.Scene == "" {
		return base, nil
	}
	return catalog.PublicConfigSHA256(struct {
		Base              string              `json:"base"`
		Plan              *subtitleCenterPlan `json:"plan"`
		IncludeTranscribe bool                `json:"include_transcribe"`
	}{base, plan, includeTranscribe})
}

type subtitleSegmentBackend interface {
	Transcribe(context.Context, domain.Episode, audio.PreparedAudio) ([]integration.RuntimeTranscriptItem, error)
}

type subtitleCenterState struct {
	sessionID string
	plan      subtitleCenterPlan
	rewriter  subtitletext.Rewriter
	backend   subtitleSegmentBackend
	cleaner   subtitleproc.CenterVideoCleaner
}

type replaceableSubtitleCenter struct {
	preparer    audio.AudioPreparer
	workDir     string
	current     atomic.Pointer[subtitleCenterState]
	episode     atomic.Uint64
	references  sync.Map
	transcripts *subtitleTranscriptStore
	diagnostic  func(string)
}

func newReplaceableSubtitleCenter(state *subtitleCenterState, preparer audio.AudioPreparer, workDir string) (*replaceableSubtitleCenter, error) {
	if state == nil || state.sessionID == "" || state.backend == nil && state.cleaner == nil || state.backend != nil && preparer == nil || workDir == "" {
		return nil, errors.New("center_session_invalid")
	}
	adapter := &replaceableSubtitleCenter{preparer: preparer, workDir: workDir}
	adapter.current.Store(state)
	return adapter, nil
}

func (a *replaceableSubtitleCenter) Replace(next *subtitleCenterState) error {
	if next == nil || next.sessionID == "" || next.backend == nil && next.cleaner == nil {
		return errors.New("center_session_invalid")
	}
	current := a.current.Load()
	if current == nil || !sameSubtitleCenterPlan(current.plan, next.plan) {
		return errors.New("center_binding_stale")
	}
	a.current.Store(next)
	return nil
}

func (a *replaceableSubtitleCenter) RemoveVideo(ctx context.Context, input, output, mode, ocr string, bandStart float64, progress func(float64) error) error {
	state := a.current.Load()
	if state == nil || state.cleaner == nil {
		return errors.New("subtitle_remove_failed: 模型中心字幕清理器未配置")
	}
	return state.cleaner.RemoveVideo(ctx, input, output, mode, ocr, bandStart, progress)
}

func (a *replaceableSubtitleCenter) Rewrite(ctx context.Context, cues []subtitlecue.Cue) ([]string, error) {
	state := a.current.Load()
	if state == nil || state.rewriter == nil {
		return nil, errors.New("模型中心台词改写器未配置")
	}
	return state.rewriter.Rewrite(ctx, cues)
}

func (a *replaceableSubtitleCenter) SubtitleResourceIdentity() string {
	state := a.current.Load()
	if state == nil {
		return ""
	}
	identity, err := catalog.PublicConfigSHA256(state.plan)
	if err != nil {
		return ""
	}
	return "subtitle-center:" + identity
}

func (a *replaceableSubtitleCenter) TranscriptionEvidence() subtitleproc.ModelEvidence {
	state := a.current.Load()
	if state == nil {
		return subtitleproc.ModelEvidence{}
	}
	binding := state.plan.Transcribe
	return subtitleproc.ModelEvidence{
		Operation: "center_asr", SessionID: state.sessionID,
		BindingRevision: binding.Binding.Revision, BindingSHA256: binding.Binding.SHA256,
		ComponentID: binding.Component.ID, ComponentVersion: binding.Component.Version,
		ComponentRevision: binding.Component.ManifestSHA256, ComponentProtocol: binding.Component.Protocol,
	}
}

func (a *replaceableSubtitleCenter) Evidence() subtitleproc.ModelEvidence {
	state := a.current.Load()
	if state == nil {
		return subtitleproc.ModelEvidence{}
	}
	if evidence, ok := state.rewriter.(interface {
		Evidence() subtitleproc.ModelEvidence
	}); ok {
		return evidence.Evidence()
	}
	return subtitleproc.ModelEvidence{}
}

func (a *replaceableSubtitleCenter) TranscribeSegment(ctx context.Context, segment subtitlecue.SourceSegment) ([]integration.RuntimeTranscriptItem, error) {
	state := a.current.Load()
	if state == nil || state.backend == nil || a.preparer == nil {
		return nil, integration.ErrCenterUnavailable
	}
	if segment.SourcePath == "" || segment.SourceStart < 0 || segment.SourceEnd <= segment.SourceStart {
		return nil, integration.ErrSubtitleSourceInvalid
	}
	episodeNumber := int(a.episode.Add(1))
	taskTempDir := filepath.Join(a.workDir, "subtitle-center-asr")
	if err := os.MkdirAll(taskTempDir, 0o700); err != nil {
		return nil, err
	}
	prepared, err := a.preparer.Prepare(ctx, audio.AudioPrepareRequest{
		SourceVideoPath: segment.SourcePath,
		EpisodeNumber:   episodeNumber,
		TaskTempDir:     taskTempDir,
		SourceStart:     segment.SourceStart,
		SourceEnd:       segment.SourceEnd,
		Format:          audio.AnalysisFormat(),
	})
	if err != nil {
		return nil, err
	}
	if err := prepared.Validate(); err != nil {
		return nil, err
	}
	return state.backend.Transcribe(ctx, domain.Episode{EpisodeNumber: episodeNumber, VideoPath: segment.SourcePath}, prepared)
}

func (a *replaceableSubtitleCenter) options() engine.SubtitleOptions {
	options := engine.SubtitleOptions{
		Cues:                  &subtitleproc.CenterCues{Sidecar: a, Highlight: a, Transcriber: a},
		Transcripts:           a.transcripts,
		PrepareSubtitleSource: a.PrepareSubtitleSource,
	}
	state := a.current.Load()
	if state != nil && state.cleaner != nil {
		options.Cleaner = &subtitleproc.RoutingCleaner{Center: a}
	}
	if state != nil && state.rewriter != nil {
		options.Rewriter = a
	}
	return options
}

type subtitleSourceReference struct {
	sourcePath string
	transcript *domain.Transcript
}

var errSubtitleTimestampsMissing = errors.New("highlight transcript timestamps missing")

func (a *replaceableSubtitleCenter) SidecarCues(context.Context) ([]integration.SubtitleCue, bool, error) {
	return nil, false, nil
}

func (a *replaceableSubtitleCenter) HighlightTranscriptCues(context.Context) ([]integration.SubtitleCue, bool, error) {
	return nil, false, nil
}

func (a *replaceableSubtitleCenter) SidecarCuesForPath(ctx context.Context, path string) ([]integration.SubtitleCue, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	sourcePath := path
	if value, ok := a.references.Load(path); ok {
		sourcePath = value.(subtitleSourceReference).sourcePath
	}
	if sourcePath == "" {
		return nil, false, nil
	}
	result, found, err := transcript.LoadSidecarStrict(domain.Episode{VideoPath: sourcePath})
	if err != nil || !found {
		return nil, found, err
	}
	cues, err := subtitleCuesFromAnalysis(result)
	return cues, true, err
}

func (a *replaceableSubtitleCenter) HighlightTranscriptCuesForPath(ctx context.Context, path string) ([]integration.SubtitleCue, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	value, ok := a.references.Load(path)
	if !ok {
		return nil, false, nil
	}
	reference := value.(subtitleSourceReference)
	if reference.transcript == nil {
		return nil, false, nil
	}
	if reference.transcript.ConfirmedNoSpeech {
		return nil, true, integration.ErrSubtitleNoSpeech
	}
	cues, err := subtitleCuesFromAnalysis(*reference.transcript)
	if errors.Is(err, errSubtitleTimestampsMissing) {
		// The source is present but cannot supply timing evidence. This is the one
		// highlight case that may supplement with center ASR; make it observable.
		if a.diagnostic != nil {
			a.diagnostic("高光 transcript 缺少可用句级/词级时间戳，将使用模型中心补转写")
		}
		reference.transcript = nil
		a.references.Store(path, reference)
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	return cues, true, nil
}

func subtitleCuesFromAnalysis(result domain.Transcript) ([]integration.SubtitleCue, error) {
	cues := make([]integration.SubtitleCue, len(result.Items))
	for i, item := range result.Items {
		start, end := item.StartSec, item.EndSec
		if start == 0 && end == 0 && len(item.Words) > 0 {
			start, end = math.Inf(1), math.Inf(-1)
			for _, word := range item.Words {
				if err := word.Validate(); err != nil {
					return nil, err
				}
				start = math.Min(start, word.StartSec)
				end = math.Max(end, word.EndSec)
			}
		}
		if start == 0 && end == 0 {
			return nil, errSubtitleTimestampsMissing
		}
		if !math.IsNaN(start) && !math.IsInf(start, 0) && !math.IsNaN(end) && !math.IsInf(end, 0) && start >= 0 && end > start {
			for _, word := range item.Words {
				if err := word.Validate(); err != nil {
					return nil, err
				}
			}
		} else {
			return nil, fmt.Errorf("transcript item %d has an invalid timeline", i+1)
		}
		cues[i] = integration.SubtitleCue{StartSec: start, EndSec: end, SourceText: item.Text, Text: item.Text}
	}
	return cues, nil
}

// PrepareSubtitleSource routes a highlight SourceVersion through the same
// sidecar -> transcript priority as ordinary remaster, then explicitly shifts
// the selected original-episode interval into the exported raw clip timebase.
func (a *replaceableSubtitleCenter) PrepareSubtitleSource(ctx context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
	if source.SourcePath == "" || source.SourceEnd <= source.SourceStart || source.Path == "" {
		return source, nil
	}
	a.references.Store(source.Path, subtitleSourceReference{sourcePath: source.SourcePath, transcript: source.SubtitleTranscript})
	cues, err := integration.RouteSubtitleCuesForPath(ctx, source.Path, integration.SubtitleSources{Sidecar: a, Highlight: a})
	if errors.Is(err, integration.ErrSubtitleSourceNotFound) {
		return source, nil
	}
	if err != nil {
		return source, fmt.Errorf("版本 %d 字幕来源无效: %w", source.Seq, err)
	}
	original := make([]subtitlecue.Cue, len(cues))
	for i, cue := range cues {
		original[i] = subtitlecue.Cue{
			ID: cue.ID, SourceStart: cue.StartSec, SourceEnd: cue.EndSec, Start: cue.StartSec, End: cue.EndSec,
			SourceText: cue.SourceText, FinalText: cue.Text, Origin: subtitlecue.Origin(cue.Origin), SourcePath: source.SourcePath,
		}
	}
	duration := source.SourceEnd - source.SourceStart
	mapped, err := subtitlecue.Map(original, []subtitlecue.SourceSegment{{
		SourcePath: source.SourcePath, SourceStart: source.SourceStart, SourceEnd: source.SourceEnd,
		OutputStart: 0, OutputEnd: duration, Speed: 1,
	}}, duration)
	if err != nil {
		return source, fmt.Errorf("版本 %d 高光字幕时间轴无效: %w", source.Seq, err)
	}
	if len(mapped) == 0 {
		return source, fmt.Errorf("版本 %d 所选区间没有有效台词: %w", source.Seq, integration.ErrSubtitleNoSpeech)
	}
	for i := range mapped {
		mapped[i].SourceStart = mapped[i].Start
		mapped[i].SourceEnd = mapped[i].End
		mapped[i].SourcePath = source.Path
	}
	source.SourceCues = mapped
	return source, nil
}

type batchSubtitleBackend struct {
	client *highlightclient.Client
	vad    bool
}

func (b batchSubtitleBackend) Transcribe(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio) ([]integration.RuntimeTranscriptItem, error) {
	cues, err := b.client.Transcriber(b.vad).TranscribeSubtitleCues(ctx, episode, prepared, func(stage string, percent int) {
		pct := -1.0
		if percent >= 0 {
			pct = float64(percent) / 100
		}
		subtitleproc.ReportProgress(ctx, subtitleproc.Progress{StageID: subtitleproc.StageTranscribe, Stage: stage, Pct: pct})
	})
	if err != nil {
		return nil, err
	}
	items := make([]integration.RuntimeTranscriptItem, len(cues))
	for i, cue := range cues {
		items[i] = integration.RuntimeTranscriptItem{StartSec: cue.StartSec, EndSec: cue.EndSec, Text: cue.SourceText}
	}
	return items, nil
}

type streamSubtitleBackend struct {
	client *highlightclient.Client
	vad    bool
}

func (b streamSubtitleBackend) Transcribe(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio) ([]integration.RuntimeTranscriptItem, error) {
	var result []integration.RuntimeTranscriptItem
	err := b.client.StreamingTranscriber(b.vad).TranscribeStream(ctx, episode, prepared, transcript.DefaultStreamOptions(), func(commit transcript.StreamCommit) error {
		// Stream commits are ordered deltas, not cumulative snapshots. Preserve
		// every committed item; the final commit commonly contains only the tail.
		result = append(result, runtimeTranscriptItems(commit.Items)...)
		pct := -1.0
		if prepared.DurationSec > 0 {
			pct = commit.CommittedThroughSec / prepared.DurationSec
		}
		subtitleproc.ReportProgress(ctx, subtitleproc.Progress{StageID: subtitleproc.StageTranscribe, Stage: "stream_commit", Pct: pct, CuesDone: len(result)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, integration.ErrSubtitleNoSpeech
	}
	return result, nil
}

func runtimeTranscriptItems(items []domain.TranscriptItem) []integration.RuntimeTranscriptItem {
	result := make([]integration.RuntimeTranscriptItem, len(items))
	for i, item := range items {
		result[i] = integration.RuntimeTranscriptItem{StartSec: item.StartSec, EndSec: item.EndSec, Text: item.Text, Probability: item.Probability}
		for _, word := range item.Words {
			result[i].Words = append(result[i].Words, integration.RuntimeTranscriptWord{StartSec: word.StartSec, EndSec: word.EndSec, Text: word.Text, Probability: word.Probability})
		}
	}
	return result
}

type subtitleTranscriptCache struct {
	Schema      int                          `json:"schema"`
	Transcripts map[string]domain.Transcript `json:"transcripts"`
}

type subtitleTranscriptStore struct {
	mu      sync.RWMutex
	path    string
	values  map[string]domain.Transcript
	durable map[string]domain.Transcript
}

func openSubtitleTranscriptStore(workDir string) (*subtitleTranscriptStore, error) {
	store := &subtitleTranscriptStore{path: filepath.Join(workDir, "highlight_subtitle_transcripts.json"), values: make(map[string]domain.Transcript), durable: make(map[string]domain.Transcript)}
	data, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	var cache subtitleTranscriptCache
	if err := json.Unmarshal(data, &cache); err != nil {
		return nil, fmt.Errorf("高光 transcript 缓存损坏: %w", err)
	}
	if cache.Schema != 1 {
		return nil, errors.New("高光 transcript 缓存版本无效")
	}
	for path, result := range cache.Transcripts {
		if path == "" || result.Source == "" || len(result.Items) == 0 && !result.ConfirmedNoSpeech || result.Validate() != nil {
			return nil, errors.New("高光 transcript 缓存内容无效")
		}
		store.values[path] = cloneAnalysisTranscript(result)
		store.durable[path] = cloneAnalysisTranscript(result)
	}
	return store, nil
}

func cloneAnalysisTranscript(in domain.Transcript) domain.Transcript {
	out := in
	out.Items = append([]domain.TranscriptItem(nil), in.Items...)
	for i := range out.Items {
		out.Items[i].Words = append([]domain.TranscriptWord(nil), in.Items[i].Words...)
	}
	return out
}

func (s *subtitleTranscriptStore) SubtitleTranscript(sourcePath string) (domain.Transcript, bool) {
	if s == nil {
		return domain.Transcript{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	result, found := s.values[sourcePath]
	return cloneAnalysisTranscript(result), found
}

// stage publishes only real ordered stream deltas so dynamic output can attach
// evidence immediately. The durable snapshot is written after stream success.
func (s *subtitleTranscriptStore) stage(episode domain.Episode, result domain.Transcript) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[episode.VideoPath] = cloneAnalysisTranscript(result)
}

func (s *subtitleTranscriptStore) record(episode domain.Episode, result domain.Transcript) error {
	if result.Source == "" || len(result.Items) == 0 && !result.ConfirmedNoSpeech || result.Validate() != nil {
		return errors.New("高光 transcript 缓存拒绝无效分析结果")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]domain.Transcript, len(s.durable)+1)
	for path, existing := range s.durable {
		next[path] = cloneAnalysisTranscript(existing)
	}
	next[episode.VideoPath] = cloneAnalysisTranscript(result)
	if err := catalog.WriteJSONAtomic(s.path, subtitleTranscriptCache{Schema: 1, Transcripts: next}); err != nil {
		return err
	}
	s.durable = next
	s.values[episode.VideoPath] = cloneAnalysisTranscript(result)
	return nil
}

type subtitleTranscriptCapture struct {
	backend transcript.Transcriber
	store   *subtitleTranscriptStore
}

func (c subtitleTranscriptCapture) Transcribe(ctx context.Context, episode domain.Episode, progress transcript.ProgressFunc) (domain.Transcript, error) {
	result, err := c.backend.Transcribe(ctx, episode, progress)
	return c.capture(episode, result, err)
}

func (c subtitleTranscriptCapture) TranscribeWithAudio(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, progress transcript.ProgressFunc) (domain.Transcript, error) {
	backend, ok := c.backend.(transcript.PreparedAudioTranscriber)
	if !ok {
		result, err := c.backend.Transcribe(ctx, episode, progress)
		return c.capture(episode, result, err)
	}
	result, err := backend.TranscribeWithAudio(ctx, episode, prepared, progress)
	return c.capture(episode, result, err)
}

func (c subtitleTranscriptCapture) capture(episode domain.Episode, result domain.Transcript, err error) (domain.Transcript, error) {
	if err != nil {
		return domain.Transcript{}, err
	}
	if err := c.store.record(episode, result); err != nil {
		return domain.Transcript{}, fmt.Errorf("保存高光 transcript 缓存: %w", err)
	}
	return result, nil
}

type subtitleStreamTranscriptCapture struct {
	backend transcript.StreamingTranscriber
	store   *subtitleTranscriptStore
}

func (c subtitleStreamTranscriptCapture) Identity() string {
	if backend, ok := c.backend.(interface{ Identity() string }); ok {
		return backend.Identity()
	}
	return ""
}

func (c subtitleStreamTranscriptCapture) IdentityForEpisode(episode domain.Episode, prepared audio.PreparedAudio) string {
	if backend, ok := c.backend.(interface {
		IdentityForEpisode(domain.Episode, audio.PreparedAudio) string
	}); ok {
		return backend.IdentityForEpisode(episode, prepared)
	}
	return c.Identity()
}

func (c subtitleStreamTranscriptCapture) TranscribeStream(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, options transcript.StreamOptions, emit func(transcript.StreamCommit) error) error {
	identity := c.IdentityForEpisode(episode, prepared)
	items := make([]domain.TranscriptItem, 0)
	err := c.backend.TranscribeStream(ctx, episode, prepared, options, func(commit transcript.StreamCommit) error {
		items = append(items, commit.Items...)
		c.store.stage(episode, domain.Transcript{Source: identity, Items: items})
		if emit != nil {
			return emit(commit)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	if err := c.store.record(episode, domain.Transcript{Source: identity, Items: items}); err != nil {
		return fmt.Errorf("保存高光 transcript 缓存: %w", err)
	}
	return nil
}

func newSubtitleCenterState(runtime *integration.RuntimeClient, session *integration.RuntimeSessionHandle, client *highlightclient.Client, plan *subtitleCenterPlan, vad bool, journal *centerJobJournal) (*subtitleCenterState, error) {
	if runtime == nil || session == nil || client == nil || plan == nil || journal == nil {
		return nil, errors.New("center_session_invalid")
	}
	state := &subtitleCenterState{sessionID: session.Scope().SessionID, plan: *plan}
	if plan.Remove.Binding.Scene != "" {
		if plan.Remove.Binding.Scene != integration.SceneSubtitleRemove || plan.Remove.Component.ID != "vsr-runner" || plan.Remove.Component.Protocol != integration.SubtitleRemoveProtocol {
			return nil, integration.ErrCenterBindingMissing
		}
		state.cleaner = client
	}
	if plan.Transcribe.Binding.Scene != "" {
		switch plan.Transcribe.Component.ID {
		case "whisper-batch":
			state.backend = batchSubtitleBackend{client: client, vad: vad}
		case "whisper-stream":
			state.backend = streamSubtitleBackend{client: client, vad: vad}
		default:
			return nil, integration.ErrCenterBindingMissing
		}
	}
	if plan.Rewrite != nil {
		centerRewriter := &subtitleproc.CenterRewriter{Rewriter: &integration.Rewriter{
			Runtime: runtime, Session: session, Binding: plan.Rewrite.Binding, Component: plan.Rewrite.Component,
			Record: journal.record, Complete: journal.recordCompletion, Reject: journal.recordRejection,
		}}
		state.rewriter = centerRewriter
	}
	return state, nil
}
