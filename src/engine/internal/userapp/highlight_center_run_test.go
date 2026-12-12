package userapp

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
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/episode"
	"fengshen-slicer/engine/highlight/finalize"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/highlight/pipeline"
	"fengshen-slicer/engine/highlight/plan"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
	"fengshen-slicer/engine/highlight/workspace"
	"fengshen-slicer/engine/internal/shared/centerproc"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
	integration "fengshen-slicer/engine/modelclient"
)

func centerRunSnapshot(t *testing.T) config.FrozenCenterExecution {
	t.Helper()
	s, policy, caps := centerCreateFixture(t)
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	snapshot, code := freezeCenterHighlight(public, policy, 60, caps, domain.CenterTimbreConfig{})
	if code != "" {
		t.Fatal(code)
	}
	return snapshot
}

func TestCenterTaskCompletionWaitsForFinalizationBeforeConsume(t *testing.T) {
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
			journal := centerActiveJournal(t, work, centerResumeExecution(t, domain.AnalysisChainAudioTextV1))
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

func TestCenterTaskCompletionDrainsAndPreservesTerminal(t *testing.T) {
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

func TestCenterStreamingAnalysisFailureDoesNotPublishCompletion(t *testing.T) {
	identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
	snapshot := centerRunSnapshot(t)
	snapshot.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
	cfg := config.Default()
	cfg.SrcDir, cfg.OutDir = t.TempDir(), filepath.Join(t.TempDir(), "output")
	work := t.TempDir()
	tk := &store.Task{ID: 1, SrcDir: cfg.SrcDir, WorkDir: work, Target: 1}
	events := make(chan engine.Event, 256)
	s := &server{runner: &ffmpeg.Runner{}}
	execution := config.HighlightExecutionSnapshot{
		AnalysisChain: string(domain.AnalysisChainAudioTextStreamV1),
		Analysis:      config.DefaultHighlightStreamAnalysis(config.DefaultHighlightCore().HighlightAnalysisCfg),
	}
	err := s.runHighlightStreaming(context.Background(), tk, cfg, nil, nil, events,
		engine.NewHighlightProgressEmitter(events), nil, identity, []domain.Episode{},
		pipeline.Dependencies{}, execution, snapshot, nil, nil)
	if err == nil {
		t.Fatal("invalid analysis dependencies accepted")
	}
	close(events)
	for event := range events {
		if event.Type == engine.EvAllDone {
			t.Fatalf("analysis failure published success: %s; err=%v", event.Msg, err)
		}
	}
	if !errors.Is(err, plan.ErrPreparationFailed) && !strings.Contains(err.Error(), "audio") {
		t.Fatalf("fresh task failed before analysis validation: %v", err)
	}
}

type centerStreamAnalyzer struct{ *highlightSimAudioAnalyzer }

func (a centerStreamAnalyzer) AnalyzeWithOptions(ctx context.Context, prepared audio.PreparedAudio, _ audio.AnalysisOptions) (audio.AudioAnalysis, error) {
	return a.Analyze(ctx, prepared)
}

type unusedCenterStreamScorer struct{ t *testing.T }

func (s unusedCenterStreamScorer) ScoreEvents(context.Context, scoring.CandidateInput) ([]*scoring.RawEvent, error) {
	s.t.Error("zero-episode fixture must not invoke scoring")
	return nil, errors.New("unexpected scoring")
}

func TestCenterStreamingCompletionBoundary(t *testing.T) {
	for _, scenario := range []string{"fresh_zero", "resumed_zero", "analysis_error", "planned_total_error"} {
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
			cfg := config.Default()
			cfg.SrcDir, cfg.OutDir = tk.SrcDir, filepath.Join(t.TempDir(), "output")
			s.runner = &ffmpeg.Runner{}
			identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
			snapshot := centerRunSnapshot(t)
			snapshot.AnalysisChain = string(domain.AnalysisChainAudioTextStreamV1)
			execution := config.HighlightExecutionSnapshot{
				AnalysisChain: string(domain.AnalysisChainAudioTextStreamV1),
				Analysis:      config.DefaultHighlightStreamAnalysis(config.DefaultHighlightCore().HighlightAnalysisCfg),
			}
			if scenario == "resumed_zero" || scenario == "planned_total_error" {
				fingerprint, err := episode.Fingerprint([]domain.Episode{})
				if err != nil {
					t.Fatal(err)
				}
				streamStore := catalog.NewStreamStore(tk.WorkDir)
				if _, err := streamStore.Create("1", fingerprint, identity); err != nil {
					t.Fatal(err)
				}
				summary := domain.NewAnalysisSummary(0, execution.Analysis.Quality.MinHighlightScore, execution.Analysis.Quality.MinCompletenessScore)
				if err := streamStore.UpdateAnalysis(catalog.StreamAnalysisState{State: catalog.StreamStateExhausted, StopReason: "exhausted"}, summary); err != nil {
					t.Fatal(err)
				}
			}
			dependencies := pipeline.Dependencies{
				Scorer: unusedCenterStreamScorer{t}, AudioPreparer: &highlightSimAudioPreparer{},
				AudioAnalyzer: centerStreamAnalyzer{&highlightSimAudioAnalyzer{}},
				Media:         &highlightSimMedia{},
				StreamingTranscriberFactory: func(string) transcript.StreamingTranscriber {
					t.Error("zero-episode fixture must not start transcription")
					return nil
				},
			}
			if scenario == "analysis_error" {
				dependencies.AudioAnalyzer = nil
			}
			if scenario == "planned_total_error" {
				s.taskDB.Close()
			}
			events := make(chan engine.Event, 256)
			err = s.runHighlightStreaming(context.Background(), tk, cfg, nil, nil, events,
				engine.NewHighlightProgressEmitter(events), dependencies.Media.(highlightTaskMedia), identity,
				[]domain.Episode{}, dependencies, execution, snapshot, nil, nil)
			close(events)
			var collected []engine.Event
			for event := range events {
				collected = append(collected, event)
			}
			wantError := true // A target=1 center task with no outputs is insufficient, including resume.
			if (err != nil) != wantError {
				t.Fatalf("error=%v wantError=%v events=%+v", err, wantError, collected)
			}
			done := 0
			for index, event := range collected {
				if event.Type != engine.EvAllDone {
					continue
				}
				done++
				if wantError || index != len(collected)-1 || event.Msg != "完成 0/0" || event.OverallPct == nil || *event.OverallPct != 1 {
					t.Errorf("invalid completion boundary: %+v", collected)
				}
			}
			if !wantError {
				stored, readErr := s.taskDB.GetTask(tk.ID)
				if done != 1 || readErr != nil || stored.PlannedTotal == nil || *stored.PlannedTotal != 0 {
					t.Fatalf("completion=%d stored=%+v err=%v", done, stored, readErr)
				}
			}
		})
	}
}

func TestCenterOutputCompletionUsesManifestAndPersistedDone(t *testing.T) {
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

type centerProbeFake struct {
	highlightTaskMedia
	err error
}

func (f *centerProbeFake) Probe(_ context.Context, _ string) (media.Info, error) {
	return media.Info{}, f.err
}

func TestCenterBatchOutputFailureCannotForwardQueueAllDone(t *testing.T) {
	for _, scenario := range []string{"validation_failure", "mark_done_failure", "partial", "success"} {
		t.Run(scenario, func(t *testing.T) {
			s, policy, _ := centerCreateFixture(t)
			if w := centerCreateRequest(s, policy.PolicyRef, ""); w.Code != 201 {
				t.Fatal(w.Body.String())
			}
			tasks, _ := s.taskDB.ListTasks(0)
			tk := tasks[0]
			tk.Target = 2
			snapshot := centerRunSnapshot(t)
			identity, err := centerCatalogExecution(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			episodes := []domain.Episode{}
			fingerprint, err := episode.Fingerprint(episodes)
			if err != nil {
				t.Fatal(err)
			}
			selected := []catalog.Selected{}
			for seq := 1; seq <= 2; seq++ {
				selected = append(selected, catalog.Selected{Seq: seq, HighlightID: fmt.Sprint(seq), EpisodeNumber: 1,
					SourcePath: "offline.mp4", StartSec: 0, EndSec: 60, Title: "fixture", Reason: "fixture", Score: .9,
					RawRelativePath: fmt.Sprintf("highlight_sources/E001_%04d.mp4", seq)})
			}
			if err := catalog.NewStore(tk.WorkDir).Create(catalog.Catalog{SchemaVersion: catalog.SchemaVersion, TaskID: fmt.Sprint(tk.ID),
				TaskMode: "highlight", InputFingerprint: fingerprint, Execution: identity, Selected: selected}); err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.OutDir = t.TempDir()
			probe := &centerProbeFake{}
			s.highlightRunSources = func(ctx context.Context, _ *config.Config, _ *ffmpeg.Runner, work, _ string, _ engine.Verifier, _ json.RawMessage, events chan<- engine.Event, sources []engine.SourceVersion, opts engine.SourceOptions) error {
				st, err := dedup.OpenStore(filepath.Join(work, "store"))
				if err != nil {
					return err
				}
				for _, source := range sources {
					output := filepath.Join(cfg.OutDir, fmt.Sprintf("%d.mp4", source.Seq))
					if err := os.WriteFile(output, []byte("offline fixture"), 0600); err != nil {
						return err
					}
					probe.err = nil
					if scenario == "validation_failure" || scenario == "partial" && source.Seq == 2 {
						probe.err = media.ErrInvalidExport
					}
					if err := opts.ValidateOutput(ctx, source, output); err != nil {
						_ = os.Remove(output)
						if err := st.MarkSkipped(source.Seq); err != nil {
							return err
						}
						events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Msg: "失败: validation"}
						continue
					}
					if err := opts.OnOutput(ctx, source, output); err != nil {
						return err
					}
					if scenario == "mark_done_failure" {
						if err := os.MkdirAll(filepath.Join(work, "store", "done.txt"), 0700); err != nil {
							return err
						}
						err := st.MarkDone(source.Seq)
						if err == nil {
							t.Fatal("MarkDone must fail")
						}
						if removeErr := os.Remove(filepath.Join(work, "store", "done.txt")); removeErr != nil {
							t.Fatal(removeErr)
						}
						return err
					}
					if err := st.MarkDone(source.Seq); err != nil {
						return err
					}
					events <- engine.Event{Type: engine.EvTaskDone, TaskID: source.Seq, Msg: "成功"}
				}
				events <- engine.Event{Type: engine.EvAllDone, Msg: "完成 2/2"} // Queue completion includes isolated failures.
				return nil
			}
			events := make(chan engine.Event, 256)
			err = runCenterTaskToCompletion(events, func(inner chan<- engine.Event) error {
				return s.runPreparedHighlight(context.Background(), &tk, cfg, nil, nil, inner, engine.NewHighlightProgressEmitter(inner),
					probe, identity, episodes, pipeline.Dependencies{}, config.HighlightExecutionSnapshot{AnalysisChain: snapshot.AnalysisChain}, snapshot, nil, nil)
			})
			close(events)
			done := 0
			for ev := range events {
				if ev.Type == engine.EvAllDone {
					done++
					if ev.Msg != "高光任务总结：处理成功 0 集，失败 0 集，成片 2/2 条" {
						t.Fatal(ev.Msg)
					}
				}
			}
			if scenario == "success" {
				if err != nil || done != 1 {
					t.Fatalf("err=%v done=%d", err, done)
				}
			} else if scenario == "partial" {
				if err != nil || done != 0 {
					t.Fatalf("有产出的逐版本失败应部分完成: err=%v done=%d", err, done)
				}
			} else if err == nil || done != 0 || !strings.Contains(err.Error(), "highlight_output_shortfall") {
				t.Fatalf("err=%v done=%d", err, done)
			}
		})
	}
}

func TestCenterCatalogCallerIdentity(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	identity, err := centerCatalogExecution(snapshot)
	if err != nil || identity.Center == nil || identity.Center.Export != snapshot.Export {
		t.Fatalf("identity=%+v err=%v", identity, err)
	}
	if schema, err := catalog.SchemaVersionForExecution(identity); err != nil || schema != catalog.SchemaVersion {
		t.Fatalf("schema=%d err=%v", schema, err)
	}
	changed := snapshot
	changed.Export.DurationSec = 37
	next, err := centerCatalogExecution(changed)
	if err != nil || next.Center.SnapshotSHA256 == identity.Center.SnapshotSHA256 {
		t.Fatal("duration omitted from identity")
	}
	changed = snapshot
	changed.Bindings = append([]config.CenterExecutionBinding(nil), snapshot.Bindings...)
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

type centerTimbreVerifier struct {
	core *config.CoreProfile
}

func (v *centerTimbreVerifier) Fetch(context.Context, json.RawMessage) (*config.CoreProfile, int64, error) {
	return v.core, 1, nil
}
func (*centerTimbreVerifier) Check(context.Context) error { return nil }

func TestCenterRunRejectsChangedTimbreBeforeMediaAndSession(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	core := config.DefaultCoreProfile()
	core.Dedup.AudioTimbre.Enabled = true
	core.Dedup.StemSeparation.Enabled = true
	s := &server{guard: &cardkey.Guard{}}
	err := s.runCenterHighlightTask(context.Background(), &store.Task{ID: 1}, config.DefaultLocal(), &centerTimbreVerifier{core: core}, nil, nil, nil, snapshot)
	if err == nil || err.Error() != "center_timbre_configuration_changed" || !reflect.DeepEqual(*core, config.CoreProfile{}) {
		t.Fatalf("err=%v core cleared=%v", err, reflect.DeepEqual(*core, config.CoreProfile{}))
	}
}

func TestCenterRunMergesServerBaseWithLocalOverrideEachRun(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	frozenIdentity, err := centerCatalogExecution(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	core := config.DefaultCoreProfile()
	core.Highlight.HighlightAnalysisCfg.Window.StatementPauseSec = 1.25
	core.Highlight.HighlightAnalysisCfg.Quality.MinHighlightsPerEpisode = 4
	core.Highlight.HighlightAnalysisCfg.Quality.MaxHighlightsPerEpisode = 9
	cfg := config.DefaultLocal()
	episodeMin := 2
	cfg.HighlightOverride = config.HighlightLocalOverrideCfg{Quality: config.HighlightQualityOverrideCfg{MinHighlightsPerEpisode: &episodeMin}}
	export := config.HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 5, Max: 40, Default: 30}}
	cfg.HighlightExportOverride = &export
	s := &server{guard: &cardkey.Guard{}}
	params := `{"highlight":{"local":{"subtitle_enabled":true,"scene_threshold":0.3}}}`
	s.applyRuntimeHighlightOverrides(&snapshot, core, cfg, params)
	if snapshot.Analysis.Window.StatementPauseSec != 1.25 || snapshot.Analysis.Quality.MaxHighlightsPerEpisode != 9 {
		t.Fatalf("服务器全量 base 未生效: %+v", snapshot.Analysis)
	}
	if snapshot.Analysis.Quality.MinHighlightsPerEpisode != 2 {
		t.Fatalf("本地覆盖层未恒胜: %+v", snapshot.Analysis)
	}
	if snapshot.ExportOverride == nil || *snapshot.ExportOverride != export.ExportDurationSeconds {
		t.Fatalf("本地成片时长覆盖未生效: %+v", snapshot.ExportOverride)
	}
	mergedIdentity, err := centerCatalogExecution(snapshot)
	if err != nil || mergedIdentity.Center.SnapshotSHA256 == frozenIdentity.Center.SnapshotSHA256 {
		t.Fatalf("执行身份未随运行时合并更新: %v", err)
	}
	// 第二次运行服务器改值:不依赖创建时冻结值,按本次下发重新叠加。
	core.Highlight.HighlightAnalysisCfg.Window.StatementPauseSec = 2.5
	s.applyRuntimeHighlightOverrides(&snapshot, core, cfg, params)
	if snapshot.Analysis.Window.StatementPauseSec != 2.5 || snapshot.Analysis.Quality.MinHighlightsPerEpisode != 2 {
		t.Fatalf("每次运行重新叠加失败: %+v", snapshot.Analysis)
	}
}

func TestCenterRunUsesServerExportWhenLocalOverrideAbsent(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	core := config.DefaultCoreProfile()
	core.Highlight.Export = &config.HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 3, Max: 20, Default: 20}}
	s := &server{guard: &cardkey.Guard{}}
	params := `{"highlight":{"local":{"subtitle_enabled":true,"scene_threshold":0.3}}}`

	s.applyRuntimeHighlightOverrides(&snapshot, core, config.DefaultLocal(), params)
	if snapshot.ExportOverride == nil || snapshot.ExportOverride.Min != 3 || snapshot.ExportOverride.Max != 20 || snapshot.ExportOverride.Default != 20 {
		t.Fatalf("服务器导出时长未进入运行时投影: %+v", snapshot.ExportOverride)
	}

	local := config.DefaultLocal()
	local.HighlightExportOverride = &config.HighlightExportCfg{ExportDurationSeconds: domain.ExportDurationSeconds{Min: 5, Max: 15, Default: 15}}
	s.applyRuntimeHighlightOverrides(&snapshot, core, local, params)
	if snapshot.ExportOverride == nil || snapshot.ExportOverride.Min != 5 || snapshot.ExportOverride.Max != 15 || snapshot.ExportOverride.Default != 15 {
		t.Fatalf("本地导出覆盖未胜过服务器值: %+v", snapshot.ExportOverride)
	}
}

func TestCenterRunLegacySnapshotFallsBackToDiskOverrides(t *testing.T) {
	root := t.TempDir()
	cfg := config.DefaultLocal()
	episodeMin := 0
	cfg.HighlightOverride = config.HighlightLocalOverrideCfg{Quality: config.HighlightQualityOverrideCfg{MinHighlightsPerEpisode: &episodeMin}, Window: config.HighlightWindowOverrideCfg{CandidateTargetSec: 20}}
	raw, err := config.MarshalLocal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{exeDir: root, cfgPath: filepath.Join(root, "config.json")}
	snapshot := centerRunSnapshot(t)
	core := config.DefaultCoreProfile()
	core.Highlight.HighlightAnalysisCfg.Quality.MinHighlightsPerEpisode = 4
	s.applyRuntimeHighlightOverrides(&snapshot, core, config.DefaultLocal(), `{}`)
	if snapshot.Analysis.Quality.MinHighlightsPerEpisode != 0 || snapshot.Analysis.Window.CandidateTargetSec != 20 {
		t.Fatalf("旧快照未回落当前 config.json 覆盖层: %+v", snapshot.Analysis)
	}
}

func TestCenterPipelineProjection(t *testing.T) {
	snapshot := centerRunSnapshot(t)
	snapshot.Analysis.Quality.CandidateWorkers = 3
	snapshot.Analysis.Quality.MaxCandidatesPerEpisode = 7
	options := pipeline.Options{CandidateWorkers: 1, MinHighlightScore: .9, MinCompletenessScore: .95}
	applyCenterPipelineOptions(&options, snapshot)
	if options.ExportDurationSec != 0 || options.ExportMinDurationSec != 3 || options.ExportMaxDurationSec != 60 || options.ExportFPS.Num != 30 || options.ExportFPS.Den != 1 || options.RequireLocalVision || options.AnalysisChain != domain.AnalysisChainAudioTextV1 || options.CandidateWorkers != 3 || options.MaxCandidatesPerEpisode != 7 || options.MinHighlightScore != .9 || options.MinCompletenessScore != .95 {
		t.Fatalf("projection=%+v", options)
	}
	snapshot.VisionEnabled = true
	applyCenterPipelineOptions(&options, snapshot)
	if !options.RequireLocalVision || !options.LocalVisionAvailable {
		t.Fatal("center enabled vision can degrade silently")
	}
}

func TestCenterExportOverrideFreezeAndProjection(t *testing.T) {
	s, policy, caps := centerCreateFixture(t)
	public, err := s.highlightManager().LoadPublic()
	if err != nil {
		t.Fatal(err)
	}
	base, code := freezeCenterHighlight(public, policy, 60, caps, domain.CenterTimbreConfig{})
	if code != "" {
		t.Fatal(code)
	}
	if base.ExportOverride != nil {
		t.Fatal("default config must not freeze a local override")
	}
	var options pipeline.Options
	applyCenterPipelineOptions(&options, base)
	if options.ExportMinDurationSec != policy.Policy.ExportDurationSeconds.Min || options.ExportMaxDurationSec != policy.Policy.ExportDurationSeconds.Max {
		t.Fatalf("server policy bounds not applied: %+v", options)
	}
	export := config.DefaultHighlightExport()
	export.ExportDurationSeconds = domain.ExportDurationSeconds{Min: 3, Max: 15, Default: 15}
	public.Export = &export
	overridden, code := freezeCenterHighlight(public, policy, 60, caps, domain.CenterTimbreConfig{})
	if code != "" {
		t.Fatal(code)
	}
	if overridden.ExportOverride == nil || *overridden.ExportOverride != export.ExportDurationSeconds {
		t.Fatalf("local override not frozen: %+v", overridden.ExportOverride)
	}
	if overridden.Export.PolicyRef != base.Export.PolicyRef || overridden.Export.Policy != base.Export.Policy {
		t.Fatal("local override mutated the hash-locked server policy")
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
}

func TestCenterJournalBlocksUnresolvedReplay(t *testing.T) {
	work := t.TempDir()
	identity, err := centerCatalogExecution(centerRunSnapshot(t))
	if err != nil {
		t.Fatal(err)
	}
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

func centerResumeSnapshot(t *testing.T, chain domain.AnalysisChain) config.FrozenCenterExecution {
	t.Helper()
	snapshot := centerRunSnapshot(t)
	if chain == domain.AnalysisChainAudioTextStreamV1 {
		snapshot.AnalysisChain = string(chain)
		snapshot.Analysis = config.DefaultHighlightStreamAnalysis(snapshot.Analysis)
		for i := range snapshot.Bindings {
			if snapshot.Bindings[i].Binding.Scene == "highlight.transcribe" {
				snapshot.Bindings[i].Component.ID = "whisper-stream"
				snapshot.Bindings[i].Component.Protocol = domain.CenterWhisperStreamProtocol
			}
		}
	}
	return snapshot
}

func centerResumeExecution(t *testing.T, chain domain.AnalysisChain) catalog.Execution {
	t.Helper()
	identity, err := centerCatalogExecution(centerResumeSnapshot(t, chain))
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
	if identity.AnalysisChain == domain.AnalysisChainAudioTextStreamV1 {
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
	store := catalog.NewStore(work)
	if err := store.Create(value); err != nil {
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

func TestCenterJournalCatalogResume(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		scenarios := []string{"matching", "snapshot_mismatch", "export_mismatch", "missing_center", "missing", "malformed", "invalid_selection"}
		if chain == domain.AnalysisChainAudioTextStreamV1 {
			scenarios = append(scenarios, "failed")
		}
		for _, scenario := range scenarios {
			t.Run(string(chain)+"/"+scenario, func(t *testing.T) {
				work := t.TempDir()
				identity := centerResumeExecution(t, chain)
				saved := identity
				center := *identity.Center
				saved.Center = &center
				if scenario == "snapshot_mismatch" {
					saved.Center.SnapshotSHA256 = strings.Repeat("e", 64)
				}
				if scenario == "export_mismatch" {
					saved.Center.Export.DurationSec--
				}
				state := catalog.StreamStateTargetReached
				if chain == domain.AnalysisChainAudioTextStreamV1 {
					state = catalog.StreamStateRunning
				}
				if scenario == "failed" {
					state = catalog.StreamStateFailed
				}
				_, _, path := centerResumeCatalog(t, work, saved, state)
				if scenario == "missing" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "malformed" {
					if err := os.WriteFile(path, []byte(`{"schema_version":`), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "missing_center" || scenario == "invalid_selection" {
					mutate := func(execution *catalog.Execution, selected []catalog.Selected) {
						if scenario == "missing_center" {
							execution.Center = nil
						} else {
							selected[0].RawRelativePath = "../escape.mp4"
						}
					}
					var value any
					if chain == domain.AnalysisChainAudioTextStreamV1 {
						loaded, err := catalog.NewStreamStore(work).Load()
						if err != nil {
							t.Fatal(err)
						}
						mutate(&loaded.Execution, loaded.Selected)
						value = loaded
					} else {
						loaded, err := catalog.NewStore(work).Load()
						if err != nil {
							t.Fatal(err)
						}
						mutate(&loaded.Execution, loaded.Selected)
						value = loaded
					}
					if err := catalog.WriteJSONAtomic(path, value); err != nil {
						t.Fatal(err)
					}
				}
				journal := centerActiveJournal(t, work, identity)
				if chain == domain.AnalysisChainAudioTextStreamV1 {
					journal.data.OwnerID = centerPreviousOwner()
					if err := journal.write(journal.data); err != nil {
						t.Fatal(err)
					}
				}
				restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
				if err != nil || !restored.data.Active {
					t.Fatalf("active journal not restored: %v", err)
				}
				err = restored.allowAnalysisResume(work, identity)
				if scenario == "matching" {
					if err != nil {
						t.Fatalf("validated catalog blocked: %v", err)
					}
				} else if err == nil || err.Error() != "center_job_outcome_unresolved" {
					t.Fatalf("%s did not fail closed: %v", scenario, err)
				}
				if !restored.data.Active {
					t.Fatal("resume gate cleared active journal")
				}
			})
		}
	}
}

func TestCenterJournalStreamCatalogStates(t *testing.T) {
	for _, state := range []string{catalog.StreamStateRunning, catalog.StreamStateFailed, catalog.StreamStateTargetReached, catalog.StreamStateExhausted} {
		t.Run(state, func(t *testing.T) {
			work := t.TempDir()
			identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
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

func TestCenterJournalUnexpectedExitRunningResume(t *testing.T) {
	for _, owner := range []string{"legacy", "previous"} {
		for _, state := range []integration.RuntimeState{"", "queued", "loading", "running", "failed", "cancelled"} {
			receipt := string(state)
			if state == "" {
				receipt = "without_receipt"
			}
			t.Run(owner+"/"+receipt, func(t *testing.T) {
				t.Setenv(integration.BaseURLEnv, "")
				work := t.TempDir()
				identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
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

func TestCenterJournalRunningResumeRequiresPreviousProcessAndOwnedCenter(t *testing.T) {
	for _, scenario := range []string{"same_owner", "external_center"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv(integration.BaseURLEnv, "")
			work := t.TempDir()
			identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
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

func TestCenterJournalTerminalResumeDoesNotRequireOrphanProof(t *testing.T) {
	for _, state := range []string{catalog.StreamStateTargetReached, catalog.StreamStateExhausted} {
		t.Run(state, func(t *testing.T) {
			t.Setenv(integration.BaseURLEnv, "http://127.0.0.1:18120")
			work := t.TempDir()
			identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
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

func TestCenterJournalUnexpectedExitKeepsOutcomeGuards(t *testing.T) {
	for _, scenario := range []string{"succeeded_unacknowledged", "unrelated_rejection", "unresolved_media", "completion_missing", "completion_corrupt"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv(integration.BaseURLEnv, "")
			work := t.TempDir()
			identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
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
				if err := journal.recordMedia(mediaJournalSnapshot(mediaJournalFixture("image.face"), "running", 1)); err != nil {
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

func TestCenterJournalSnapshotsWithoutCatalogRejectReplay(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		for _, state := range []integration.RuntimeState{"queued", "loading", "running", "succeeded", "failed", "cancelled"} {
			t.Run(string(chain)+"/"+string(state), func(t *testing.T) {
				work := t.TempDir()
				identity := centerResumeExecution(t, chain)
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
}

func TestCenterJournalRejectedJobResolvesOutcome(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		t.Run(string(chain), func(t *testing.T) {
			work := t.TempDir()
			identity := centerResumeExecution(t, chain)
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
		})
	}
}

func TestCenterJournalRejectionGuards(t *testing.T) {
	work := t.TempDir()
	identity := centerResumeExecution(t, domain.AnalysisChainAudioTextStreamV1)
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

func TestCenterJournalCatalogMediaUnresolved(t *testing.T) {
	for _, kind := range []string{"batch", catalog.StreamStateRunning, catalog.StreamStateFailed, catalog.StreamStateTargetReached, catalog.StreamStateExhausted} {
		for _, state := range []integration.RuntimeState{"", "queued", "loading", "running"} {
			t.Run(kind+"/"+string(state), func(t *testing.T) {
				chain := domain.AnalysisChainAudioTextStreamV1
				if kind == "batch" {
					chain = domain.AnalysisChainAudioTextV1
				}
				work := t.TempDir()
				identity := centerResumeExecution(t, chain)
				centerResumeCatalog(t, work, identity, kind)
				journal := centerActiveJournal(t, work, identity)
				receipt := mediaJournalFixture("image.face")
				if state != "" {
					receipt = mediaJournalSnapshot(receipt, state, 1)
				}
				if err := journal.recordMedia(receipt); err != nil {
					t.Fatal(err)
				}
				for _, active := range []bool{true, false} {
					next := journal.data
					next.Active = active
					if err := journal.write(next); err != nil {
						t.Fatal(err)
					}
					restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
					if err != nil {
						t.Fatal(err)
					}
					if err := restored.allowAnalysisResume(work, identity); err == nil || err.Error() != "center_job_outcome_unresolved" {
						t.Fatalf("unresolved media state=%q active=%v resumed: %v", state, active, err)
					}
				}
			})
		}
	}
}

func TestCenterJournalPlanResumeIdentity(t *testing.T) {
	for _, scenario := range []string{"matching", "task", "fingerprint"} {
		t.Run(scenario, func(t *testing.T) {
			work := t.TempDir()
			identity := centerResumeExecution(t, domain.AnalysisChainAudioTextV1)
			value, episodes, path := centerResumeCatalog(t, work, identity, "")
			journal := centerActiveJournal(t, work, identity)
			request := plan.Request{TaskID: "1", WorkDir: work, SourceFolder: work, Target: 1, Execution: identity, Episodes: episodes}
			if scenario == "task" {
				value.TaskID = "2"
				if err := value.Validate(); err != nil {
					t.Fatal(err)
				}
				if err := catalog.WriteJSONAtomic(path, value); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "fingerprint" {
				if err := os.WriteFile(episodes[0].VideoPath, []byte("changed input with different size"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// This gate checks the local analysis boundary, not task/input ownership.
			if err := journal.allowAnalysisResume(work, identity); err != nil {
				t.Fatal(err)
			}
			result, err := plan.Run(context.Background(), request)
			if scenario == "matching" {
				if err != nil || !result.Resumed || !reflect.DeepEqual(result.Catalog, value) {
					t.Fatalf("catalog was not resumed without analysis dependencies: %+v %v", result, err)
				}
			} else if !errors.Is(err, catalog.ErrInvalid) || !strings.Contains(err.Error(), "resume identity mismatch") {
				t.Fatalf("plan accepted wrong %s identity: %v", scenario, err)
			}
		})
	}
}

func TestCenterJournalRejectsCorruptStoredReceipts(t *testing.T) {
	base := integration.RuntimeSnapshot{ID: "job", TaskID: "1", SessionID: "session", RequestID: "request", Binding: centerSessionBindings()[0], BodySHA256: strings.Repeat("e", 64), State: "queued", Cursor: 1, CreatedAt: time.Now().UTC()}
	for _, scenario := range []string{"state", "digest", "task", "cursor", "timestamps", "owner", "owner_uppercase", "owner_short", "duplicate_job", "duplicate_request", "duplicate_json"} {
		t.Run(scenario, func(t *testing.T) {
			work := t.TempDir()
			data := centerJobJournalData{Schema: 1, TaskID: "1", SnapshotSHA256: strings.Repeat("d", 64), Active: true, Jobs: []integration.RuntimeSnapshot{base}}
			switch scenario {
			case "state":
				data.Jobs[0].State = "invented"
			case "digest":
				data.Jobs[0].BodySHA256 = "invalid"
			case "task":
				data.Jobs[0].TaskID = "2"
			case "cursor":
				data.Jobs[0].Cursor = 0
			case "timestamps":
				data.Jobs[0].State = "succeeded"
			case "owner":
				data.OwnerID = "not-a-process-owner"
			case "owner_uppercase":
				data.OwnerID = strings.Repeat("A", 32)
			case "owner_short":
				data.OwnerID = strings.Repeat("a", 31)
			case "duplicate_job":
				data.Jobs = append(data.Jobs, base)
			case "duplicate_request":
				next := base
				next.ID = "job2"
				data.Jobs = append(data.Jobs, next)
			}
			raw, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "duplicate_json" {
				raw = []byte(strings.Replace(string(raw), `"active":true`, `"active":false,"active":true`, 1))
			}
			if err := os.WriteFile(filepath.Join(work, "highlight_center_jobs.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := openCenterJobJournal(work, "1", data.SnapshotSHA256); err == nil {
				t.Fatal("corrupt receipts accepted")
			}
		})
	}
}

func TestCenterJournalWriteFailurePreservesMemory(t *testing.T) {
	base := integration.RuntimeSnapshot{ID: "job", TaskID: "1", SessionID: "session", RequestID: "request", Binding: centerSessionBindings()[0], BodySHA256: strings.Repeat("e", 64), State: "queued", Cursor: 1, CreatedAt: time.Now().UTC()}
	for _, operation := range []string{"begin", "finish", "append", "update"} {
		t.Run(operation, func(t *testing.T) {
			journal, err := openCenterJobJournal(t.TempDir(), "1", strings.Repeat("d", 64))
			if err != nil {
				t.Fatal(err)
			}
			if err := journal.record(base); err != nil {
				t.Fatal(err)
			}
			if operation == "finish" {
				if err := journal.begin(); err != nil {
					t.Fatal(err)
				}
			}
			before := journal.data
			before.Jobs = append([]integration.RuntimeSnapshot{}, journal.data.Jobs...)
			saved, err := os.ReadFile(journal.path)
			if err != nil {
				t.Fatal(err)
			}
			originalPath := journal.path
			journal.path = t.TempDir()
			switch operation {
			case "begin":
				err = journal.begin()
			case "finish":
				err = journal.finish()
			case "append":
				next := base
				next.ID, next.RequestID = "job2", "request2"
				err = journal.record(next)
			case "update":
				next := base
				next.State, next.Cursor = "running", 2
				err = journal.record(next)
			}
			if err == nil || !reflect.DeepEqual(journal.data, before) {
				t.Fatalf("failed %s mutated memory: %+v, %v", operation, journal.data, err)
			}
			after, readErr := os.ReadFile(originalPath)
			if readErr != nil || string(after) != string(saved) {
				t.Fatalf("previous journal changed: %v", readErr)
			}
		})
	}
}

func TestCenterJournalWriteLimits(t *testing.T) {
	for _, limit := range []string{"rows", "bytes"} {
		t.Run(limit, func(t *testing.T) {
			journal, err := openCenterJobJournal(t.TempDir(), "1", strings.Repeat("d", 64))
			if err != nil {
				t.Fatal(err)
			}
			before := journal.data
			next := before
			if limit == "rows" {
				next.Jobs = make([]integration.RuntimeSnapshot, 32769)
			} else {
				next.Jobs = make([]integration.RuntimeSnapshot, 32768)
				for i := range next.Jobs {
					next.Jobs[i] = integration.RuntimeSnapshot{ID: strings.Repeat("a", 128), TaskID: "1", SessionID: strings.Repeat("b", 128), RequestID: strings.Repeat("c", 128), Binding: centerSessionBindings()[0], BodySHA256: strings.Repeat("e", 64), State: "queued", Cursor: 1, CreatedAt: time.Now().UTC()}
				}
			}
			if err := journal.write(next); err == nil || err.Error() != "center_job_receipt_full" || !reflect.DeepEqual(journal.data, before) {
				t.Fatalf("%s limit not enforced atomically: %v", limit, err)
			}
			if _, err := os.Stat(journal.path); !os.IsNotExist(err) {
				t.Fatalf("oversized journal created: %v", err)
			}
		})
	}
}

func TestCenterJournalConcurrentReceiptsAndTerminalImmutability(t *testing.T) {
	work := t.TempDir()
	journal, err := openCenterJobJournal(work, "1", strings.Repeat("d", 64))
	if err != nil {
		t.Fatal(err)
	}
	base := integration.RuntimeSnapshot{TaskID: "1", SessionID: "session", RequestID: "request", Binding: centerSessionBindings()[0], BodySHA256: strings.Repeat("e", 64), State: "queued", Cursor: 1, CreatedAt: time.Now().UTC()}
	var wg sync.WaitGroup
	for _, id := range []string{"job1", "job2", "job3"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			snapshot := base
			snapshot.ID, snapshot.RequestID = id, "request-"+id
			if err := journal.record(snapshot); err != nil {
				t.Error(err)
			}
		}(id)
	}
	wg.Wait()
	finished := base
	finished.ID, finished.RequestID, finished.State, finished.Cursor = "job1", "request-job1", "succeeded", 2
	finished.FinishedAt = finished.CreatedAt.Add(time.Second)
	if err := journal.record(finished); err != nil {
		t.Fatal(err)
	}
	finished.State = "running"
	if err := journal.record(finished); err == nil {
		t.Fatal("terminal revived")
	}
	restored, err := openCenterJobJournal(work, "1", strings.Repeat("d", 64))
	if err != nil || len(restored.data.Jobs) != 3 {
		t.Fatalf("receipts=%+v err=%v", restored, err)
	}
	raw, err := os.ReadFile(journal.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal.path, append(raw, []byte(`{}`)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterJobJournal(work, "1", strings.Repeat("d", 64)); err == nil {
		t.Fatal("trailing journal accepted")
	}
}
