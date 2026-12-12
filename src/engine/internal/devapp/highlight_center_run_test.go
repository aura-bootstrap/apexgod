package devapp

// 中心高光执行链回归(tasks 4.8-4.10):会话生命周期、终态边界、目录身份、
// 管线投影(导出上下限/帧率/候选并发)、本地授权与音色一致性闸、成片完成口径
// 与收据日志的续跑屏障。开发版两处本地化接缝:授权=development.key,
// 音色=本地参数库;默认链恒为 audio_text_stream_v1 → whisper-stream。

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
	"sync/atomic"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/dedup"
	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	localhighlight "fengshen-slicer/engine/internal/dev/highlight"
	"fengshen-slicer/engine/internal/dev/store"
	"fengshen-slicer/engine/internal/shared/centerproc"
	integration "fengshen-slicer/engine/modelclient"
)

func centerRunSnapshot(t *testing.T) localhighlight.FrozenCenterExecution {
	t.Helper()
	s, policy, caps := centerCreateFixture(t)
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, code := freezeCenterHighlight(public, policy, 60, caps, centerTimbreSelection(configfixture.FullConfig().Dedup))
	if code != "" {
		t.Fatal(code)
	}
	return snapshot
}

type centerSessionFake struct {
	open   func(context.Context, string, []string, []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error)
	opens  atomic.Int32
	lastID string
	lastCa []string
	lastRe []integration.ExecutionBindingRef
}

func (f *centerSessionFake) OpenRuntimeSession(ctx context.Context, task string, capabilities []string, refs []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error) {
	f.opens.Add(1)
	f.lastID, f.lastCa, f.lastRe = task, capabilities, refs
	if f.open != nil {
		return f.open(ctx, task, capabilities, refs)
	}
	return new(integration.RuntimeSessionHandle), nil
}

func newCenterSessionFake() *centerSessionFake { return &centerSessionFake{} }

func centerSessionAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for value")
		var zero T
		return zero
	}
}

func centerSessionBindings() []integration.ExecutionBindingRef {
	return []integration.ExecutionBindingRef{
		{Scene: "highlight.transcribe", Revision: 1, SHA256: strings.Repeat("a", 64)},
		{Scene: "highlight.score", Revision: 2, SHA256: strings.Repeat("b", 64)},
	}
}

func TestCenterRunSessionDerivesScopeFromBindings(t *testing.T) {
	fake := newCenterSessionFake()
	ran := false
	if err := withCenterTaskSession(context.Background(), fake, "task-1", centerSessionBindings(), func(_ context.Context, session *integration.RuntimeSessionHandle) error {
		ran = true
		if session == nil {
			t.Fatal("nil session")
		}
		return nil
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ran || fake.opens.Load() != 1 {
		t.Fatalf("ran=%v opens=%d", ran, fake.opens.Load())
	}
	if fake.lastID != "task-1" {
		t.Fatalf("task=%q", fake.lastID)
	}
	want := []string{"highlight.transcribe", "highlight.score"}
	if strings.Join(fake.lastCa, ",") != strings.Join(want, ",") {
		t.Fatalf("capabilities=%v", fake.lastCa)
	}
	if len(fake.lastRe) != 2 {
		t.Fatalf("bindings=%d", len(fake.lastRe))
	}
}

func TestCenterRunSessionRejectsInvalidScope(t *testing.T) {
	valid := centerSessionBindings()
	run := func(context.Context, *integration.RuntimeSessionHandle) error { return nil }
	dup := append([]integration.ExecutionBindingRef(nil), valid...)
	dup[1].Scene = dup[0].Scene
	bad := centerSessionBindings()
	bad[0].SHA256 = "nothex"
	cases := []struct {
		name     string
		host     centerTaskSessionHost
		ctx      context.Context
		task     string
		bindings []integration.ExecutionBindingRef
		body     func(context.Context, *integration.RuntimeSessionHandle) error
	}{
		{name: "nil host", host: nil, ctx: context.Background(), task: "t", bindings: valid, body: run},
		{name: "nil ctx", host: newCenterSessionFake(), ctx: nil, task: "t", bindings: valid, body: run},
		{name: "nil run", host: newCenterSessionFake(), ctx: context.Background(), task: "t", bindings: valid, body: nil},
		{name: "empty task", host: newCenterSessionFake(), ctx: context.Background(), task: "", bindings: valid, body: run},
		{name: "long task", host: newCenterSessionFake(), ctx: context.Background(), task: strings.Repeat("a", 129), bindings: valid, body: run},
		{name: "bad task char", host: newCenterSessionFake(), ctx: context.Background(), task: "task 1", bindings: valid, body: run},
		{name: "no bindings", host: newCenterSessionFake(), ctx: context.Background(), task: "t", bindings: nil, body: run},
		{name: "duplicate scene", host: newCenterSessionFake(), ctx: context.Background(), task: "t", bindings: dup, body: run},
		{name: "invalid ref", host: newCenterSessionFake(), ctx: context.Background(), task: "t", bindings: bad, body: run},
	}
	for _, tc := range cases {
		err := withCenterTaskSession(tc.ctx, tc.host, tc.task, tc.bindings, tc.body)
		if err == nil || !strings.Contains(err.Error(), "center_session_scope_invalid") {
			t.Fatalf("%s: err=%v", tc.name, err)
		}
	}
}

func TestCenterRunSessionPropagatesOpenFailure(t *testing.T) {
	fake := &centerSessionFake{open: func(context.Context, string, []string, []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error) {
		return nil, errors.New("center_unavailable")
	}}
	err := withCenterTaskSession(context.Background(), fake, "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		t.Fatal("run must not be called when open fails")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "center_session_open_failed") {
		t.Fatalf("err=%v", err)
	}
}

func TestCenterRunSessionRejectsNilHandleAndHonoursCancellation(t *testing.T) {
	nilHandle := &centerSessionFake{open: func(context.Context, string, []string, []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error) {
		return nil, nil
	}}
	if err := withCenterTaskSession(context.Background(), nilHandle, "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		return nil
	}); err == nil || !strings.Contains(err.Error(), "center_session_invalid") {
		t.Fatalf("err=%v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := withCenterTaskSession(cancelled, newCenterSessionFake(), "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		t.Fatal("run must not be called on a cancelled context")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func TestCenterRunSessionReturnsRunError(t *testing.T) {
	sentinel := errors.New("boom")
	err := withCenterTaskSession(context.Background(), newCenterSessionFake(), "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err=%v", err)
	}
}

func centerResumeExecution(t *testing.T) catalog.Execution {
	t.Helper()
	identity, err := centerCatalogExecution(centerRunSnapshot(t))
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

// The source is only a regular file for catalog identity; no media is decoded.
func centerResumeCatalog(t *testing.T, work string, identity catalog.Execution, state string) (catalog.Catalog, []domain.Episode, string) {
	t.Helper()
	source := filepath.Join(work, "E001.mp4")
	if err := os.WriteFile(source, []byte("catalog-only source fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	episodes := []domain.Episode{{EpisodeNumber: 1, VideoPath: source}}
	fingerprint, err := episode.Fingerprint(episodes)
	if err != nil {
		t.Fatal(err)
	}
	selected := catalog.Selected{
		Seq: 1, HighlightID: "E001-0001", EpisodeNumber: 1, SourcePath: source,
		SourceSize: info.Size(), SourceMTimeNS: info.ModTime().UnixNano(),
		StartSec: 0, EndSec: 60, Title: "Reviewed highlight", Score: .95,
		Reason: "Complete reviewed event", Tags: []string{}, RawRelativePath: "highlight_sources/E001_0001.mp4",
	}
	summary := domain.NewAnalysisSummary(1, .9, .9)
	summary.ProcessedEpisodes, summary.Candidates, summary.ReturnedEvents, summary.AcceptedEvents = 1, 1, 1, 1
	summary.Target, summary.SelectedEvents = 1, 1
	value := catalog.Catalog{
		SchemaVersion: catalog.SchemaVersion, TaskID: "1", TaskMode: "highlight",
		InputFingerprint: fingerprint, Execution: identity, Selected: []catalog.Selected{selected}, AnalysisSummary: summary,
	}
	store := catalog.NewStreamStore(work)
	if _, err := store.Create(value.TaskID, fingerprint, identity); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendSelected(selected); err != nil {
		t.Fatal(err)
	}
	analysis := catalog.StreamAnalysisState{State: state, CurrentEpisode: 1, CommittedThroughSec: 60}
	switch state {
	case catalog.StreamStateTargetReached, catalog.StreamStateExhausted:
		analysis.StopReason = state
	case catalog.StreamStateFailed:
		analysis.StopReason = "analysis_error"
	}
	summary.AnalysisStopReason = analysis.StopReason
	if err := store.UpdateAnalysis(analysis, summary); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err != nil {
		t.Fatal(err)
	}
	return value, episodes, store.Path
}

func centerActiveJournal(t *testing.T, work string, identity catalog.Execution) *centerJobJournal {
	t.Helper()
	journal, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.begin(); err != nil {
		t.Fatal(err)
	}
	return journal
}

func centerPreviousOwner() string {
	owner := strings.Repeat("a", 32)
	if owner == centerproc.ProcessOwnerID() {
		return strings.Repeat("b", 32)
	}
	return owner
}

func TestCenterRunTaskCompletionWaitsForFinalizationBeforeConsume(t *testing.T) {
	for _, scenario := range []string{"success", "source_cleanup", "journal_finish", "run_error", "stopped", "missing_terminal", "inner_error"} {
		t.Run(scenario, func(t *testing.T) {
			s, policy, _ := centerCreateFixture(t)
			if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			tasks, err := s.taskDB.ListTasks(0)
			if err != nil || len(tasks) != 1 {
				t.Fatalf("tasks=%v err=%v", tasks, err)
			}
			tk := tasks[0]
			if err := s.taskDB.SetStatus(tk.ID, store.TaskRunning); err != nil {
				t.Fatal(err)
			}
			s.runs = map[int64]*taskRunState{tk.ID: {total: 2}}
			observed := make(chan engine.Event, 32)
			s.hub.clients[observed] = struct{}{}
			events := make(chan engine.Event, 32)
			consumed := make(chan struct{})
			go func() {
				defer close(consumed)
				s.consume(events, tk.ID)
			}()

			work := t.TempDir()
			journal := centerActiveJournal(t, work, centerResumeExecution(t))
			if scenario == "journal_finish" {
				journal.path = t.TempDir() // Atomic replacement cannot replace a directory.
			}
			source := filepath.Join(work, "highlight_sources")
			if scenario == "source_cleanup" {
				if err := os.Mkdir(source, 0700); err != nil {
					t.Fatal(err)
				}
			}
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			barrier := func() { close(entered); <-release }
			failure := errors.New("finalization fixture failure")
			host := newCenterSessionFake()
			result, sendOuter := make(chan error, 1), make(chan struct{})
			defer close(sendOuter)
			go func() {
				err := runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
					return withCenterTaskSession(context.Background(), host, fmt.Sprint(tk.ID), centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
						inner <- engine.Event{Type: engine.EvTaskDone, Msg: "成功"}
						inner <- engine.Event{Type: engine.EvTaskDone, Msg: "失败"}
						inner <- engine.Event{Type: engine.EvTaskDone, Msg: "中断"}
						if scenario != "missing_terminal" {
							inner <- engine.Event{Type: engine.EvAllDone, Msg: "完成 1/2"}
						}
						if scenario == "inner_error" {
							inner <- engine.Event{Type: engine.EvError, Msg: failure.Error()}
						}
						inner <- engine.Event{Type: engine.EvStage, Msg: "finalizing"}
						barrier()
						switch scenario {
						case "source_cleanup":
							return workspace.CleanupSourceDir(work, source)
						case "run_error", "stopped":
							return failure
						default:
							return journal.finish()
						}
					})
				})
				result <- err
				<-sendOuter
				if err != nil {
					events <- engine.Event{Type: engine.EvError, Msg: taskRunErrorMessage(store.TaskModeHighlight, err)}
				}
				close(events)
			}()
			centerSessionAwait(t, entered)
			for {
				ev := centerSessionAwait(t, observed)
				if ev.Type == engine.EvAllDone || ev.Type == engine.EvError {
					t.Fatalf("terminal escaped while finalization blocked: %+v", ev)
				}
				if ev.Type == engine.EvStage && ev.Msg == "finalizing" {
					break
				}
			}
			s.mu.Lock()
			run := s.runs[tk.ID]
			retained := run != nil && run.done == 2
			if scenario == "stopped" && run != nil {
				run.stopped = true
			}
			s.mu.Unlock()
			stored, err := s.taskDB.GetTask(tk.ID)
			if err != nil || stored.Status != store.TaskRunning || !retained || stored.Done != 1 || stored.Failed != 1 {
				t.Fatalf("premature completion/count loss: stored=%+v retained=%v err=%v", stored, retained, err)
			}
			unblock()
			err = centerSessionAwait(t, result)
			if (err != nil) != (scenario != "success") {
				t.Fatalf("scenario=%s result=%v", scenario, err)
			}
			if err != nil {
				select {
				case ev := <-observed:
					t.Fatalf("helper published failure instead of returning it: %+v", ev)
				default:
				}
			}
			sendOuter <- struct{}{}
			centerSessionAwait(t, consumed)
			wantStatus, wantType := store.TaskFailed, engine.EvError
			if scenario == "success" {
				wantStatus, wantType = store.TaskDone, engine.EvAllDone
			} else if scenario == "stopped" {
				wantStatus, wantType = store.TaskStopped, engine.EvAllDone
			}
			terminal := centerSessionAwait(t, observed)
			if terminal.Type != wantType {
				t.Fatalf("terminal=%+v want=%v", terminal, wantType)
			}
			stored, err = s.taskDB.GetTask(tk.ID)
			s.mu.Lock()
			_, retained = s.runs[tk.ID]
			s.mu.Unlock()
			if err != nil || stored.Status != wantStatus || retained || stored.Done != 1 || stored.Failed != 1 {
				t.Fatalf("final stored=%+v retained=%v err=%v want=%s", stored, retained, err, wantStatus)
			}
			if host.opens.Load() != 1 {
				t.Fatalf("session lifecycle: opens=%d", host.opens.Load())
			}
			if scenario == "source_cleanup" {
				if _, err := os.Stat(source); err != nil {
					t.Fatalf("unowned source removed: %v", err)
				}
			}
		})
	}
}

func TestCenterRunTaskCompletionDrainsAndPreservesTerminal(t *testing.T) {
	events := make(chan engine.Event, 1024)
	pct := 1.0
	want := engine.Event{Type: engine.EvAllDone, TaskID: 7, Msg: "完成 1/2", Pct: .5, OverallPct: &pct, StageID: "complete", Workers: 2, Ts: time.Unix(123, 0)}
	err := runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
		inner <- want
		inner <- want
		for i := 0; i < 600; i++ {
			inner <- engine.Event{Type: engine.EvLog, TaskID: i, Msg: "drain"}
		}
		inner <- engine.Event{Type: engine.EvTaskDone, Msg: "成功"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	close(events)
	var got []engine.Event
	for ev := range events {
		got = append(got, ev)
	}
	if len(got) != 602 || !reflect.DeepEqual(got[len(got)-1], want) || got[600].Type != engine.EvTaskDone {
		t.Fatalf("events=%d: terminal not unique, last, or preserved", len(got))
	}
	for i, ev := range got[:600] {
		if ev.Type != engine.EvLog || ev.TaskID != i {
			t.Fatalf("nonterminal order/data lost at %d: %+v", i, ev)
		}
	}
}

func TestCenterRunCatalogCallerIdentity(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	identity, err := centerCatalogExecution(snapshot)
	if err != nil || identity.Center == nil || identity.Center.Export != snapshot.Export {
		t.Fatalf("identity=%+v err=%v", identity, err)
	}
	if identity.ModelExecution != domain.ModelExecutionCenter || identity.ScoreRoute != domain.ScoreRouteCenter {
		t.Fatalf("center route identity: %+v", identity)
	}
	if schema, err := catalog.SchemaVersionForExecution(identity); err != nil || schema != catalog.StreamSchemaVersion {
		t.Fatalf("schema=%d err=%v", schema, err)
	}
	// 批处理链须配 whisper-batch 绑定,只改链名会被冻结校验拒绝。
	batchServer, batchPolicy, batchCaps := centerCreateFixture(t)
	batchPublic, err := batchServer.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	batchPublic.AnalysisChain = string(domain.AnalysisChainAudioTextV1)
	batchPublic.HighlightAnalysisCfg = localhighlight.LegacyAnalysisDefaults()
	batchCaps.Capabilities[0].Component.ID = "whisper-batch"
	batchCaps.Capabilities[0].Component.Protocol = domain.CenterWhisperBatchProtocol
	batch, code := freezeCenterHighlight(batchPublic, batchPolicy, 60, batchCaps, centerTimbreSelection(configfixture.FullConfig().Dedup))
	if code != "" {
		t.Fatal(code)
	}
	if batchIdentity, err := centerCatalogExecution(batch); err != nil {
		t.Fatal(err)
	} else if schema, err := catalog.SchemaVersionForExecution(batchIdentity); err != nil || schema != catalog.SchemaVersion {
		t.Fatalf("batch schema=%d err=%v", schema, err)
	}
	changed := snapshot
	changed.Export.DurationSec = 37
	next, err := centerCatalogExecution(changed)
	if err != nil || next.Center.SnapshotSHA256 == identity.Center.SnapshotSHA256 {
		t.Fatal("duration omitted from identity")
	}
	changed = snapshot
	changed.Bindings = append([]localhighlight.CenterExecutionBinding(nil), snapshot.Bindings...)
	changed.Bindings[0].Binding.Revision++
	next, err = centerCatalogExecution(changed)
	if err != nil || next.Center.SnapshotSHA256 == identity.Center.SnapshotSHA256 {
		t.Fatal("binding omitted from identity")
	}
	changed = snapshot
	changed.Media.SubtitleEnabled = !snapshot.Media.SubtitleEnabled
	next, err = centerCatalogExecution(changed)
	if err != nil || next.Center.SnapshotSHA256 == identity.Center.SnapshotSHA256 {
		t.Fatal("media omitted from identity")
	}
	snapshot.ModelExecution = "local"
	if _, err := centerCatalogExecution(snapshot); err == nil {
		t.Fatal("old route admitted as center")
	}
}

func TestCenterRunPipelineProjection(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	snapshot.Analysis.Quality.CandidateWorkers = 3
	snapshot.Analysis.Quality.MaxCandidatesPerEpisode = 7
	options := pipeline.Options{CandidateWorkers: 1, MinHighlightScore: .9, MinCompletenessScore: .95}
	applyCenterPipelineOptions(&options, snapshot)
	if options.ExportDurationSec != 0 || options.ExportMinDurationSec != 3 || options.ExportMaxDurationSec != 60 || options.ExportFPS.Num != 30 || options.ExportFPS.Den != 1 || options.RequireLocalVision || options.AnalysisChain != domain.AnalysisChainAudioTextStreamV1 || options.CandidateWorkers != 3 || options.MaxCandidatesPerEpisode != 7 || options.MinHighlightScore != .9 || options.MinCompletenessScore != .95 {
		t.Fatalf("projection=%+v", options)
	}
	snapshot.VisionEnabled = true
	applyCenterPipelineOptions(&options, snapshot)
	if !options.RequireLocalVision || !options.LocalVisionAvailable {
		t.Fatal("center enabled vision can degrade silently")
	}
}

func TestCenterRunExportOverrideFreezeAndProjection(t *testing.T) {
	s, policy, caps := centerCreateFixture(t)
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	timbre := centerTimbreSelection(configfixture.FullConfig().Dedup)
	base, code := freezeCenterHighlight(public, policy, 60, caps, timbre)
	if code != "" {
		t.Fatal(code)
	}
	if base.ExportOverride == nil {
		t.Fatal("开发版本地导出区间必须冻结为覆盖值(配置逻辑同管理版)")
	}
	var options pipeline.Options
	applyCenterPipelineOptions(&options, base)
	if options.ExportMinDurationSec != public.Export.ExportDurationSeconds.Min || options.ExportMaxDurationSec != public.Export.ExportDurationSeconds.Max {
		t.Fatalf("local export bounds not applied: %+v", options)
	}
	export := localhighlight.DefaultExportConfig()
	export.ExportDurationSeconds = domain.ExportDurationSeconds{Min: 3, Max: 15, Default: 15}
	public.Export = &export
	overridden, code := freezeCenterHighlight(public, policy, 60, caps, timbre)
	if code != "" {
		t.Fatal(code)
	}
	if overridden.ExportOverride == nil || *overridden.ExportOverride != export.ExportDurationSeconds {
		t.Fatalf("local override not frozen: %+v", overridden.ExportOverride)
	}
	if overridden.Export.PolicyRef != base.Export.PolicyRef || overridden.Export.Policy != base.Export.Policy {
		t.Fatal("local override mutated the hash-locked policy")
	}
	applyCenterPipelineOptions(&options, overridden)
	if options.ExportMinDurationSec != 3 || options.ExportMaxDurationSec != 15 || options.ExportDurationSec != 0 {
		t.Fatalf("local override not applied to variable export: %+v", options)
	}
	baseID, err := centerCatalogExecution(base)
	if err != nil {
		t.Fatal(err)
	}
	overID, err := centerCatalogExecution(overridden)
	if err != nil {
		t.Fatal(err)
	}
	if baseID.Center.SnapshotSHA256 == overID.Center.SnapshotSHA256 {
		t.Fatal("export override omitted from snapshot resume identity")
	}
	// 无本地覆盖(nil Export)时沿用策略区间,不得静默取零值。
	public.Export = nil
	fallback, code := freezeCenterHighlight(public, policy, 60, caps, timbre)
	if code != "" {
		t.Fatal(code)
	}
	if fallback.ExportOverride != nil {
		t.Fatalf("nil export must not freeze an override: %+v", fallback.ExportOverride)
	}
	applyCenterPipelineOptions(&options, fallback)
	if options.ExportMinDurationSec != policy.Policy.ExportDurationSeconds.Min || options.ExportMaxDurationSec != policy.Policy.ExportDurationSeconds.Max {
		t.Fatalf("policy bounds not applied: %+v", options)
	}
}

type centerTimbreVerifier struct {
	core *config.CoreProfile
}

func (v *centerTimbreVerifier) Fetch(context.Context, json.RawMessage) (*config.CoreProfile, int64, error) {
	return v.core, 1, nil
}
func (*centerTimbreVerifier) Check(context.Context) error { return nil }

func TestCenterRunRejectsChangedTimbreBeforeMediaAndSession(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	core := configfixture.FullCoreProfile()
	core.Dedup.AudioTimbre.Enabled = false
	core.Dedup.StemSeparation.Enabled = false
	core.Dedup.VoiceConversion.Enabled = false
	s := &server{}
	err := s.runCenterHighlightTask(context.Background(), &store.Task{ID: 1}, config.DefaultLocal(), &centerTimbreVerifier{core: core}, nil, nil, nil, snapshot)
	if err == nil || err.Error() != "center_timbre_configuration_changed" || !reflect.DeepEqual(*core, config.CoreProfile{}) {
		t.Fatalf("err=%v core cleared=%v", err, reflect.DeepEqual(*core, config.CoreProfile{}))
	}
}

func TestCenterRunRejectsUnauthorizedBeforeMediaAndSession(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	s := newHighlightTestServer(t)
	s.runner = ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
	// 缺少 development.key:本地授权闸在媒体/会话之前拒绝,并给出中文原因。
	s.developmentKey = ""
	vf := &localParamsVerifier{check: s.localAuthReady}
	err := s.runCenterHighlightTask(context.Background(), &store.Task{ID: 1}, config.DefaultLocal(), vf, nil, nil, nil, snapshot)
	if err == nil || !strings.Contains(err.Error(), "development.key") {
		t.Fatalf("本地授权未就绪须启动前拒绝: %v", err)
	}
	// 无 Verifier(旧全量快照路径)同样 fail-closed,不得静默走中心推理。
	err = s.runCenterHighlightTask(context.Background(), &store.Task{ID: 1}, config.DefaultLocal(), nil, nil, nil, nil, snapshot)
	if err == nil || err.Error() != "高光任务需要有效的设备授权" {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(s.taskRoot(), "1", "highlight_center_jobs.json")); !os.IsNotExist(statErr) {
		t.Fatalf("授权失败仍写了收据日志: %v", statErr)
	}
}

// 授权闸必须同时守住创建与运行两端:缺 development.key 或许可证被清除时,
// 创建 403 且不落任务、运行在媒体/会话之前拒绝;授权就绪则两端放行,运行
// 推进到授权与音色之后的下一道闸(ffmpeg 就绪),证明不是被授权静默拦下。
func TestCenterAuthorizationGateCreateAndRun(t *testing.T) {
	for _, scenario := range []string{"ready", "no_key", "not_activated"} {
		t.Run(scenario, func(t *testing.T) {
			s, policy, _ := centerCreateFixture(t)
			snapshot := centerRunSnapshot(t)
			switch scenario {
			case "no_key":
				s.developmentKey = ""
			case "not_activated":
				if err := cardkey.ClearLocalLicense(s.cfgRoot()); err != nil {
					t.Fatal(err)
				}
			}
			w := centerCreateRequest(s, policy.PolicyRef, "")
			work := t.TempDir()
			s.runner = ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
			vf := &localParamsVerifier{check: s.localAuthReady, core: coreFromConfig(configfixture.FullConfig())}
			err := s.runCenterHighlightTask(context.Background(), &store.Task{ID: 1, WorkDir: work},
				config.DefaultLocal(), vf, nil, nil, nil, snapshot)
			if scenario == "ready" {
				if w.Code != 201 {
					t.Fatalf("授权就绪创建被拒: %d %s", w.Code, w.Body.String())
				}
				if err == nil || err.Error() != "ffmpeg 尚未就绪" {
					t.Fatalf("授权就绪须越过授权与音色闸: %v", err)
				}
				return
			}
			if w.Code != 403 || !strings.Contains(w.Body.String(), "highlight_authorization_required") {
				t.Fatalf("%s 创建未被拒: %d %s", scenario, w.Code, w.Body.String())
			}
			assertCenterNoWrites(t, s)
			if err == nil {
				t.Fatalf("%s 运行未被拒", scenario)
			}
			if scenario == "no_key" && !strings.Contains(err.Error(), "development.key") {
				t.Fatalf("缺密钥须给出中文原因: %v", err)
			}
			if scenario == "not_activated" && !errors.Is(err, cardkey.ErrLocalAuthNotActivated) {
				t.Fatalf("许可证清除须报未激活: %v", err)
			}
			if _, statErr := os.Stat(filepath.Join(work, "highlight_center_jobs.json")); !os.IsNotExist(statErr) {
				t.Fatalf("%s 授权失败仍写了收据日志: %v", scenario, statErr)
			}
		})
	}
}

func TestCenterRunOutputCompletionUsesManifestAndPersistedDone(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		for _, scenario := range []string{"validation_failure", "mark_done_failure", "partial", "success", "done_without_record"} {
			t.Run(fmt.Sprintf("stream=%v/%s", streaming, scenario), func(t *testing.T) {
				s, policy, _ := centerCreateFixture(t)
				if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
					t.Fatal(w.Body.String())
				}
				tasks, _ := s.taskDB.ListTasks(0)
				tk := tasks[0]
				tk.Target = 2
				if err := s.taskDB.SetStatus(tk.ID, store.TaskRunning); err != nil {
					t.Fatal(err)
				}
				s.runs = map[int64]*taskRunState{tk.ID: {total: 2}}
				out := t.TempDir()
				selected := []catalog.Selected{
					{Seq: 1, HighlightID: "one", RawRelativePath: "highlight_sources/one.mp4"},
					{Seq: 2, HighlightID: "two", RawRelativePath: "highlight_sources/two.mp4"},
				}
				var record func(context.Context, int, string) error
				if streaming {
					manifest, err := finalize.NewStreamManifest(fmt.Sprint(tk.ID), tk.WorkDir, out)
					if err != nil {
						t.Fatal(err)
					}
					for _, item := range selected {
						if err := manifest.Register(item); err != nil {
							t.Fatal(err)
						}
					}
					record = manifest.Record
				} else {
					manifest, err := finalize.NewStore(fmt.Sprint(tk.ID), tk.WorkDir, out, selected)
					if err != nil {
						t.Fatal(err)
					}
					record = manifest.Record
				}
				persisted, err := dedup.OpenStore(filepath.Join(tk.WorkDir, "store"))
				if err != nil {
					t.Fatal(err)
				}
				observed := make(chan engine.Event, 64)
				s.hub.clients[observed] = struct{}{}
				events := make(chan engine.Event, 64)
				consumed := make(chan struct{})
				go func() { defer close(consumed); s.consume(events, tk.ID) }()
				wantCount := 0
				if scenario == "partial" {
					wantCount = 1
				}
				if scenario == "success" {
					wantCount = 2
				}
				err = runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
					var runErr error
					for seq := 1; seq <= 2; seq++ {
						output := filepath.Join(out, fmt.Sprintf("%d.mp4", seq))
						if err := os.WriteFile(output, []byte("offline media fixture"), 0600); err != nil {
							t.Fatal(err)
						}
						var validationErr error
						if scenario == "validation_failure" || scenario == "partial" && seq == 2 {
							validationErr = media.ErrInvalidExport
						}
						if validationErr != nil {
							if err := os.Remove(output); err != nil {
								t.Fatal(err)
							}
							if err := persisted.MarkSkipped(seq); err != nil {
								t.Fatal(err)
							}
							inner <- engine.Event{Type: engine.EvTaskDone, TaskID: seq, Msg: "失败: output validation"}
							continue // Isolated validation failures leave the queue error nil.
						}
						if scenario != "done_without_record" {
							if err := record(context.Background(), seq, output); err != nil {
								t.Fatal(err)
							}
						}
						if scenario == "mark_done_failure" {
							if err := os.MkdirAll(filepath.Join(tk.WorkDir, "store", "done.txt"), 0700); err != nil {
								t.Fatal(err)
							}
							runErr = persisted.MarkDone(seq)
							if runErr == nil {
								t.Fatal("fixture must fail to persist Done")
							}
							if err := os.Remove(filepath.Join(tk.WorkDir, "store", "done.txt")); err != nil {
								t.Fatal(err)
							}
							inner <- engine.Event{Type: engine.EvTaskDone, TaskID: seq, Msg: "失败: MarkDone"}
							break
						}
						if err := persisted.MarkDone(seq); err != nil {
							t.Fatal(err)
						}
						inner <- engine.Event{Type: engine.EvTaskDone, TaskID: seq, Msg: "成功"}
					}
					return finishCenterHighlight(&tk, out, engine.NewHighlightProgressEmitter(inner), inner, domain.AnalysisSummary{SelectedEvents: 2}, 2, runErr)
				})
				if (err == nil) != (scenario == "success" || scenario == "partial") {
					t.Fatalf("err=%v", err)
				}
				if err != nil {
					events <- engine.Event{Type: engine.EvError, Msg: err.Error()}
				}
				close(events)
				<-consumed
				count, err := centerHighlightCompleted(&tk, out)
				if err != nil || count != wantCount {
					t.Fatalf("count=%d want=%d err=%v", count, wantCount, err)
				}
				close(observed)
				var terminal engine.Event
				for ev := range observed {
					if strings.Contains(ev.Msg, "全部成片已完成") {
						t.Fatal(ev.Msg)
					}
					if ev.Type == engine.EvAllDone || ev.Type == engine.EvPartialDone || ev.Type == engine.EvError {
						terminal = ev
					}
				}
				wantType, wantStatus := engine.EvError, store.TaskFailed
				if scenario == "success" {
					wantType, wantStatus = engine.EvAllDone, store.TaskDone
				} else if scenario == "partial" {
					wantType, wantStatus = engine.EvPartialDone, store.TaskPartial
				}
				stored, err := s.taskDB.GetTask(tk.ID)
				if err != nil || stored.Status != wantStatus || terminal.Type != wantType || !strings.Contains(terminal.Msg, fmt.Sprintf("%d/2", wantCount)) {
					t.Fatalf("stored=%+v terminal=%+v err=%v", stored, terminal, err)
				}
			})
		}
	}
}

func TestCenterRunJournalBlocksUnresolvedReplay(t *testing.T) {
	work := t.TempDir()
	identity := centerResumeExecution(t)
	journal, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
	if err != nil || journal.allowAnalysisResume(work, identity) != nil {
		t.Fatalf("new journal=%v", err)
	}
	if err := journal.begin(); err != nil {
		t.Fatal(err)
	}
	if journal.data.OwnerID == "" || journal.data.OwnerID != centerproc.ProcessOwnerID() {
		t.Fatalf("begin did not persist current process owner: %q", journal.data.OwnerID)
	}
	// A lost POST response may leave no receipt, so active alone must block replay.
	restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
	if err != nil || restored.data.OwnerID != journal.data.OwnerID {
		t.Fatalf("owned journal not restored: %v", err)
	}
	if restored.allowAnalysisResume(work, identity) == nil {
		t.Fatal("uncertain submission replayed")
	}
	if _, err := openCenterJobJournal(work, "2", identity.Center.SnapshotSHA256); err == nil {
		t.Fatal("other task borrowed receipts")
	}
	if _, err := openCenterJobJournal(work, "1", strings.Repeat("e", 64)); err == nil {
		t.Fatal("other snapshot borrowed receipts")
	}
	if err := restored.finish(); err != nil {
		t.Fatal(err)
	}
	restored, err = openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
	if err != nil || restored.allowAnalysisResume(work, identity) != nil {
		t.Fatal("finished journal blocked safe catalog recovery")
	}
}

func TestCenterRunJournalOrphanRunningCatalogIdentity(t *testing.T) {
	for _, scenario := range []string{"matching", "snapshot_mismatch", "export_mismatch", "missing_center", "missing", "malformed", "invalid_selection", "failed"} {
		t.Run(scenario, func(t *testing.T) {
			work := t.TempDir()
			identity := centerResumeExecution(t)
			saved := identity
			center := *identity.Center
			saved.Center = &center
			if scenario == "snapshot_mismatch" {
				saved.Center.SnapshotSHA256 = strings.Repeat("e", 64)
			}
			if scenario == "export_mismatch" {
				saved.Center.Export.DurationSec--
			}
			state := catalog.StreamStateRunning
			if scenario == "failed" {
				state = catalog.StreamStateFailed
			}
			_, _, path := centerResumeCatalog(t, work, saved, state)
			switch scenario {
			case "missing":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				if err := os.WriteFile(path, []byte(`{"schema_version":`), 0600); err != nil {
					t.Fatal(err)
				}
			case "missing_center", "invalid_selection":
				loaded, err := catalog.NewStreamStore(work).Load()
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "missing_center" {
					loaded.Execution.Center = nil
				} else {
					loaded.Selected[0].RawRelativePath = "../escape.mp4"
				}
				if err := catalog.WriteJSONAtomic(path, loaded); err != nil {
					t.Fatal(err)
				}
			}
			journal := centerActiveJournal(t, work, identity)
			journal.data.OwnerID = centerPreviousOwner()
			if err := journal.write(journal.data); err != nil {
				t.Fatal(err)
			}
			restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
			if err != nil {
				t.Fatal(err)
			}
			err = restored.allowAnalysisResume(work, identity)
			if scenario == "matching" {
				if err != nil {
					t.Fatalf("validated orphan catalog blocked: %v", err)
				}
			} else if err == nil || err.Error() != "center_job_outcome_unresolved" {
				t.Fatalf("%s did not fail closed: %v", scenario, err)
			}
		})
	}
}

func TestCenterRunJournalStreamCatalogStates(t *testing.T) {
	for _, state := range []string{catalog.StreamStateRunning, catalog.StreamStateFailed, catalog.StreamStateTargetReached, catalog.StreamStateExhausted} {
		t.Run(state, func(t *testing.T) {
			work := t.TempDir()
			identity := centerResumeExecution(t)
			centerResumeCatalog(t, work, identity, state)
			centerActiveJournal(t, work, identity)
			restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
			if err != nil {
				t.Fatal(err)
			}
			err = restored.allowAnalysisResume(work, identity)
			allow := state == catalog.StreamStateTargetReached || state == catalog.StreamStateExhausted
			if (err == nil) != allow || !allow && err.Error() != "center_job_outcome_unresolved" {
				t.Fatalf("state=%s resume=%v", state, err)
			}
		})
	}
}

func TestCenterRunJournalUnexpectedExitRunningResume(t *testing.T) {
	for _, owner := range []string{"legacy", "previous"} {
		for _, state := range []integration.RuntimeState{"", "queued", "loading", "running", "failed", "cancelled"} {
			receipt := string(state)
			if state == "" {
				receipt = "without_receipt"
			}
			t.Run(owner+"/"+receipt, func(t *testing.T) {
				t.Setenv(integration.BaseURLEnv, "")
				work := t.TempDir()
				identity := centerResumeExecution(t)
				centerResumeCatalog(t, work, identity, catalog.StreamStateRunning)
				journal := centerActiveJournal(t, work, identity)
				journal.data.OwnerID = centerPreviousOwner()
				if owner == "legacy" {
					journal.data.OwnerID = ""
				}
				if err := journal.write(journal.data); err != nil {
					t.Fatal(err)
				}
				if state != "" {
					snapshot := integration.RuntimeSnapshot{
						ID: "job", TaskID: "1", SessionID: "old-session", RequestID: "request", Binding: centerSessionBindings()[0],
						BodySHA256: strings.Repeat("e", 64), State: state, Cursor: 1,
						CreatedAt: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
					}
					if state.Terminal() {
						snapshot.FinishedAt = snapshot.CreatedAt.Add(time.Second)
					}
					if err := journal.record(snapshot); err != nil {
						t.Fatal(err)
					}
				}
				restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
				if err != nil {
					t.Fatal(err)
				}
				if err := restored.allowAnalysisResume(work, identity); err != nil {
					t.Fatalf("unexpected-exit running catalog blocked: %v", err)
				}
				if state != "" && (len(restored.data.Jobs) != 1 || restored.data.Jobs[0].State != state) {
					t.Fatalf("resume fabricated or rewrote receipt: %+v", restored.data.Jobs)
				}
			})
		}
	}
}

func TestCenterRunJournalRunningResumeRequiresPreviousProcessAndOwnedCenter(t *testing.T) {
	for _, scenario := range []string{"same_owner", "external_center"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv(integration.BaseURLEnv, "")
			work := t.TempDir()
			identity := centerResumeExecution(t)
			centerResumeCatalog(t, work, identity, catalog.StreamStateRunning)
			journal := centerActiveJournal(t, work, identity)
			if scenario == "external_center" {
				journal.data.OwnerID = centerPreviousOwner()
				if err := journal.write(journal.data); err != nil {
					t.Fatal(err)
				}
				t.Setenv(integration.BaseURLEnv, "http://127.0.0.1:18120")
			}
			restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
			if err != nil {
				t.Fatal(err)
			}
			if err := restored.allowAnalysisResume(work, identity); err == nil || err.Error() != "center_job_outcome_unresolved" {
				t.Fatalf("unproven running resume allowed: %v", err)
			}
		})
	}
}

func TestCenterRunJournalTerminalResumeDoesNotRequireOrphanProof(t *testing.T) {
	for _, state := range []string{catalog.StreamStateTargetReached, catalog.StreamStateExhausted} {
		t.Run(state, func(t *testing.T) {
			t.Setenv(integration.BaseURLEnv, "http://127.0.0.1:18120")
			work := t.TempDir()
			identity := centerResumeExecution(t)
			centerResumeCatalog(t, work, identity, state)
			centerActiveJournal(t, work, identity)
			restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
			if err != nil {
				t.Fatal(err)
			}
			if err := restored.allowAnalysisResume(work, identity); err != nil {
				t.Fatalf("terminal output restore blocked by owner or external center: %v", err)
			}
		})
	}
}

func TestCenterRunJournalUnexpectedExitKeepsOutcomeGuards(t *testing.T) {
	for _, scenario := range []string{"succeeded_unacknowledged", "unrelated_rejection", "unresolved_media", "completion_missing", "completion_corrupt"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv(integration.BaseURLEnv, "")
			work := t.TempDir()
			identity := centerResumeExecution(t)
			centerResumeCatalog(t, work, identity, catalog.StreamStateRunning)
			journal := centerActiveJournal(t, work, identity)
			journal.data.OwnerID = centerPreviousOwner()
			if err := journal.write(journal.data); err != nil {
				t.Fatal(err)
			}
			snapshot := integration.RuntimeSnapshot{
				ID: "job", TaskID: "1", SessionID: "session", RequestID: "request", Binding: centerSessionBindings()[0],
				BodySHA256: strings.Repeat("e", 64), State: "succeeded", Cursor: 1,
				CreatedAt:  time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
				FinishedAt: time.Date(2026, 11, 9, 0, 0, 1, 0, time.UTC),
			}
			completionGuard := false
			switch scenario {
			case "succeeded_unacknowledged":
				if err := journal.record(snapshot); err != nil {
					t.Fatal(err)
				}
			case "unrelated_rejection":
				rejected, leaked := snapshot, snapshot
				rejected.ID, rejected.RequestID = "rejected-job", "request-rejected"
				leaked.ID, leaked.RequestID = "leaked-job", "request-leaked"
				if err := journal.record(rejected); err != nil {
					t.Fatal(err)
				}
				if err := journal.record(leaked); err != nil {
					t.Fatal(err)
				}
				if err := journal.recordRejection(rejected, "center_client_rejected"); err != nil {
					t.Fatal(err)
				}
			case "unresolved_media":
				if err := journal.recordMedia(timbreJournalSnapshot(timbreJournalFixture("timbre.separate"), "running", 1)); err != nil {
					t.Fatal(err)
				}
			case "completion_missing", "completion_corrupt":
				completionGuard = true
				snapshot.Acknowledged = true
				next := journal.data
				next.Jobs = append(next.Jobs, snapshot)
				if err := journal.write(next); err != nil {
					t.Fatal(err)
				}
				if scenario == "completion_corrupt" {
					path, err := journal.completionPath(snapshot.ID)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte("{corrupt"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
			if completionGuard {
				if err == nil {
					t.Fatal("acknowledged job with missing or corrupt completion reopened")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := restored.allowAnalysisResume(work, identity); err == nil || err.Error() != "center_job_outcome_unresolved" {
				t.Fatalf("orphan proof masked unresolved outcome: %v", err)
			}
		})
	}
}

func TestCenterRunJournalSnapshotsWithoutCatalogRejectReplay(t *testing.T) {
	for _, state := range []integration.RuntimeState{"queued", "loading", "running", "succeeded", "failed", "cancelled"} {
		t.Run(string(state), func(t *testing.T) {
			work := t.TempDir()
			identity := centerResumeExecution(t)
			journal := centerActiveJournal(t, work, identity)
			snapshot := integration.RuntimeSnapshot{
				ID: "job", TaskID: "1", SessionID: "old-session", RequestID: "request", Binding: centerSessionBindings()[0],
				BodySHA256: strings.Repeat("e", 64), State: state, Cursor: 1, CreatedAt: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
			}
			if state.Terminal() {
				snapshot.FinishedAt = snapshot.CreatedAt.Add(time.Second)
			}
			if err := journal.record(snapshot); err != nil {
				t.Fatal(err)
			}
			restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
			if err != nil {
				t.Fatal(err)
			}
			if err := restored.allowAnalysisResume(work, identity); err == nil || err.Error() != "center_job_outcome_unresolved" {
				t.Fatalf("snapshot without catalog permitted replay: %v", err)
			}
		})
	}
}

func TestCenterRunJournalRejectsCorruptStoredReceipts(t *testing.T) {
	work := t.TempDir()
	identity := centerResumeExecution(t)
	journal := centerActiveJournal(t, work, identity)
	valid := integration.RuntimeSnapshot{
		ID: "job", TaskID: "1", SessionID: "session", RequestID: "request", Binding: centerSessionBindings()[0],
		BodySHA256: strings.Repeat("e", 64), State: "running", Cursor: 1, CreatedAt: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
	}
	if err := journal.record(valid); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"unknown_field", "duplicate_key", "null", "trailing", "task", "digest", "cursor", "owner", "owner_uppercase", "owner_short"} {
		t.Run(scenario, func(t *testing.T) {
			raw, err := os.ReadFile(journal.path)
			if err != nil {
				t.Fatal(err)
			}
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "unknown_field":
				object["surprise"] = json.RawMessage(`1`)
			case "duplicate_key":
				raw = append(raw[:len(raw)-1], []byte(`,"schema":1}`)...)
			case "null":
				object["jobs"] = json.RawMessage(`null`)
			case "trailing":
				raw = append(raw, []byte(`{}`)...)
			case "task":
				object["task_id"] = json.RawMessage(`"2"`)
			case "digest":
				object["snapshot_sha256"] = json.RawMessage(`"nothex"`)
			case "cursor":
				var jobs []integration.RuntimeSnapshot
				if err := json.Unmarshal(object["jobs"], &jobs); err != nil {
					t.Fatal(err)
				}
				jobs[0].Cursor = 0
				encoded, err := json.Marshal(jobs)
				if err != nil {
					t.Fatal(err)
				}
				object["jobs"] = encoded
			case "owner":
				object["owner_id"] = json.RawMessage(`"not-a-process-owner"`)
			case "owner_uppercase":
				object["owner_id"] = json.RawMessage(`"` + strings.Repeat("A", 32) + `"`)
			case "owner_short":
				object["owner_id"] = json.RawMessage(`"` + strings.Repeat("a", 31) + `"`)
			}
			if scenario != "duplicate_key" && scenario != "trailing" {
				raw, err = json.Marshal(object)
				if err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(t.TempDir(), "highlight_center_jobs.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := openCenterJobJournalFile(filepath.Dir(path), "highlight_center_jobs.json", "1", identity.Center.SnapshotSHA256); err == nil {
				t.Fatalf("corrupt receipt accepted: %s", scenario)
			}
		})
	}
}

func TestCenterJournalRejectedJobResolvesOutcome(t *testing.T) {
	work := t.TempDir()
	identity := centerResumeExecution(t)
	centerResumeCatalog(t, work, identity, catalog.StreamStateTargetReached)
	journal := centerActiveJournal(t, work, identity)
	snapshot := integration.RuntimeSnapshot{
		ID: "job", TaskID: "1", SessionID: "session", RequestID: "request", Binding: centerSessionBindings()[0],
		BodySHA256: strings.Repeat("e", 64), State: "succeeded", Cursor: 1,
		CreatedAt:  time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 11, 9, 0, 0, 1, 0, time.UTC),
	}
	if err := journal.record(snapshot); err != nil {
		t.Fatal(err)
	}
	// Succeeded at the center but neither acked nor rejected: unresolved.
	if err := journal.finish(); err == nil || err.Error() != "center_job_outcome_unresolved" {
		t.Fatalf("unresolved succeeded job allowed finish: %v", err)
	}
	if err := journal.allowAnalysisResume(work, identity); err == nil || err.Error() != "center_job_outcome_unresolved" {
		t.Fatalf("unresolved succeeded job allowed resume: %v", err)
	}
	// A terminal client rejection accounts for the job, idempotently.
	if err := journal.recordRejection(snapshot, "center_client_rejected"); err != nil {
		t.Fatal(err)
	}
	if err := journal.recordRejection(snapshot, "center_client_rejected"); err != nil {
		t.Fatalf("idempotent rejection: %v", err)
	}
	if len(journal.data.Rejected) != 1 {
		t.Fatalf("rejection duplicated: %d", len(journal.data.Rejected))
	}
	if err := journal.allowAnalysisResume(work, identity); err != nil {
		t.Fatalf("rejected job blocked resume: %v", err)
	}
	if err := journal.finish(); err != nil {
		t.Fatalf("rejected job blocked finish: %v", err)
	}
	// The disposition survives reopen.
	restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.data.Rejected) != 1 {
		t.Fatalf("rejection not durable: %d", len(restored.data.Rejected))
	}
	if err := restored.allowAnalysisResume(work, identity); err != nil {
		t.Fatalf("reopened rejected job blocked resume: %v", err)
	}
}

func TestCenterJournalRejectionGuards(t *testing.T) {
	work := t.TempDir()
	identity := centerResumeExecution(t)
	centerResumeCatalog(t, work, identity, catalog.StreamStateTargetReached)
	journal := centerActiveJournal(t, work, identity)
	base := integration.RuntimeSnapshot{
		TaskID: "1", SessionID: "session", Binding: centerSessionBindings()[0],
		BodySHA256: strings.Repeat("e", 64), State: "succeeded", Cursor: 1,
		CreatedAt:  time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 11, 9, 0, 0, 1, 0, time.UTC),
	}
	rejected, leaked := base, base
	rejected.ID, rejected.RequestID = "rejected-job", "request-rejected"
	leaked.ID, leaked.RequestID = "leaked-job", "request-leaked"
	if err := journal.record(rejected); err != nil {
		t.Fatal(err)
	}
	if err := journal.record(leaked); err != nil {
		t.Fatal(err)
	}
	if err := journal.recordRejection(rejected, "center_client_rejected"); err != nil {
		t.Fatal(err)
	}
	// Rejecting one job never masks a separate genuine leak.
	if err := journal.finish(); err == nil || err.Error() != "center_job_outcome_unresolved" {
		t.Fatalf("genuine leak masked by unrelated rejection: %v", err)
	}
	if err := journal.allowAnalysisResume(work, identity); err == nil || err.Error() != "center_job_outcome_unresolved" {
		t.Fatalf("genuine leak masked on resume: %v", err)
	}
	// A rejection must target a recorded, succeeded, unacked job of this task.
	unknown := base
	unknown.ID, unknown.RequestID = "unknown-job", "request-unknown"
	if err := journal.recordRejection(unknown, "center_client_rejected"); err == nil {
		t.Fatal("rejection accepted for unrecorded job")
	}
	acked := base
	acked.ID, acked.RequestID, acked.Acknowledged = "acked-job", "request-acked", true
	if err := journal.recordRejection(acked, "center_client_rejected"); err == nil {
		t.Fatal("rejection accepted for acked snapshot")
	}
	running := base
	running.ID, running.RequestID, running.State, running.FinishedAt = "running-job", "request-running", "running", time.Time{}
	if err := journal.recordRejection(running, "center_client_rejected"); err == nil {
		t.Fatal("rejection accepted for non-succeeded snapshot")
	}
	if err := journal.recordRejection(rejected, "bad code!"); err == nil {
		t.Fatal("rejection accepted invalid code")
	}
}

func TestCenterRunStreamingAnalysisFailureDoesNotPublishCompletion(t *testing.T) {
	identity := centerResumeExecution(t)
	snapshot := centerRunSnapshot(t)
	cfg := configfixture.FullConfig()
	cfg.SrcDir, cfg.OutDir = t.TempDir(), filepath.Join(t.TempDir(), "output")
	cfg.Overlay.TemplateFusion.Enabled = false
	work := t.TempDir()
	tk := &store.Task{ID: 1, SrcDir: cfg.SrcDir, WorkDir: work, Target: 1}
	events := make(chan engine.Event, 256)
	s := &server{runner: &ffmpeg.Runner{}}
	projection := localhighlight.Config{AnalysisChain: string(domain.AnalysisChainAudioTextStreamV1), HighlightAnalysisCfg: snapshot.Analysis}
	err := s.runHighlightStreaming(context.Background(), tk, cfg, nil, nil, events,
		engine.NewHighlightProgressEmitter(events), nil, identity, []domain.Episode{},
		pipeline.Dependencies{}, projection, snapshot, nil, nil)
	if err == nil {
		t.Fatal("invalid analysis dependencies accepted")
	}
	close(events)
	for event := range events {
		if event.Type == engine.EvAllDone {
			t.Fatalf("analysis failure published success: %s; err=%v", event.Msg, err)
		}
	}
	if !strings.Contains(err.Error(), "audio") {
		t.Fatalf("fresh task failed before analysis validation: %v", err)
	}
}

func TestCenterRunStreamingCompletionBoundary(t *testing.T) {
	for _, scenario := range []string{"fresh_zero", "resumed_zero", "analysis_error", "actual_plan_error"} {
		t.Run(scenario, func(t *testing.T) {
			s, policy, _ := centerCreateFixture(t)
			w := centerCreateRequest(s, policy.PolicyRef, "")
			if w.Code != 201 {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			tasks, err := s.taskDB.ListTasks(0)
			if err != nil || len(tasks) != 1 {
				t.Fatalf("tasks=%v err=%v", tasks, err)
			}
			tk := &tasks[0]
			cfg := configfixture.FullConfig()
			cfg.SrcDir, cfg.OutDir = tk.SrcDir, filepath.Join(t.TempDir(), "output")
			cfg.Concurrency.AutomaticConcurrency.Enabled = false
			cfg.Concurrency.TaskScheduling.VersionsPerTask = 1
			cfg.Encoding.AutomaticEncoding.Enabled = false
			cfg.Encoding.GPUColorPipeline.Enabled = false
			cfg.Encoding.Encoder.Codec = "libx264"
			cfg.Overlay.TemplateFusion.Enabled = false
			s.runner = ffmpeg.NewRunner(filepath.Join(s.exeDir, "bin"))
			identity := centerResumeExecution(t)
			snapshot := centerRunSnapshot(t)
			projection := localhighlight.Config{AnalysisChain: string(domain.AnalysisChainAudioTextStreamV1), HighlightAnalysisCfg: snapshot.Analysis}
			if scenario == "resumed_zero" || scenario == "actual_plan_error" {
				fingerprint, err := episode.Fingerprint([]domain.Episode{})
				if err != nil {
					t.Fatal(err)
				}
				streamStore := catalog.NewStreamStore(tk.WorkDir)
				if _, err := streamStore.Create("1", fingerprint, identity); err != nil {
					t.Fatal(err)
				}
				summary := domain.NewAnalysisSummary(0, projection.HighlightAnalysisCfg.Quality.MinHighlightScore, projection.HighlightAnalysisCfg.Quality.MinCompletenessScore)
				if err := streamStore.UpdateAnalysis(catalog.StreamAnalysisState{State: catalog.StreamStateExhausted, StopReason: "exhausted"}, summary); err != nil {
					t.Fatal(err)
				}
			}
			dependencies := pipeline.Dependencies{
				Scorer: unusedStreamProjectionScorer{t}, AudioPreparer: &fakeHighlightAudioPreparer{},
				AudioAnalyzer: &streamProjectionAnalyzer{},
				Media:         newFakeHighlightTaskMedia(),
				StreamingTranscriberFactory: func(string) transcript.StreamingTranscriber {
					t.Error("zero-episode fixture must not start transcription")
					return nil
				},
			}
			if scenario == "analysis_error" {
				dependencies.AudioAnalyzer = nil
			}
			if scenario == "actual_plan_error" {
				s.taskDB.Close()
			}
			events := make(chan engine.Event, 256)
			err = s.runHighlightStreaming(context.Background(), tk, cfg, nil, nil, events,
				engine.NewHighlightProgressEmitter(events), dependencies.Media.(highlightTaskMedia), identity,
				[]domain.Episode{}, dependencies, projection, snapshot, nil, nil)
			close(events)
			var collected []engine.Event
			for event := range events {
				collected = append(collected, event)
			}
			wantError := true // A target=1 center task with no outputs is insufficient, including resume.
			if (err != nil) != wantError {
				t.Fatalf("error=%v wantError=%v events=%+v", err, wantError, collected)
			}
			for _, event := range collected {
				if event.Type == engine.EvAllDone {
					t.Errorf("failed center task emitted success: %+v", event)
				}
			}
			if scenario != "actual_plan_error" && !strings.Contains(err.Error(), "highlight_output_shortfall") {
				t.Fatalf("中心任务缺口须如实报错: %v", err)
			}
			if scenario == "analysis_error" && !strings.Contains(err.Error(), "streaming analysis requires audio preparation and analysis") {
				t.Fatalf("analysis failure was replaced: %v", err)
			}
		})
	}
}
