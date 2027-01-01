package catalog

import (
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

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/workspace"
)

func validStreamExecution() Execution {
	return centerExecutionFromSnapshot(centerSnapshotFixture(domain.AnalysisChainAudioTextStreamV1))
}

func createStreamStore(t *testing.T) (*StreamStore, string) {
	t.Helper()
	root := t.TempDir()
	store := NewStreamStore(root)
	if _, err := store.Create("stream-task", strings.Repeat("a", 64), validStreamExecution()); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "episode.mp4")
	if err := os.WriteFile(source, []byte("source-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	return store, source
}

func streamSelected(source string, episode int) Selected {
	return Selected{
		EpisodeNumber: episode,
		SourcePath:    source,
		StartSec:      1,
		EndSec:        12,
		Title:         "完整高光",
		Score:         0.9,
		Reason:        "冲突完整",
		Tags:          []string{"冲突"},
	}
}

func TestStreamCatalogAppendPreservesPrefixAndResumeIdentity(t *testing.T) {
	store, source := createStreamStore(t)
	first, err := store.AppendSelected(streamSelected(source, 1))
	if err != nil {
		t.Fatal(err)
	}
	if first.Seq != 1 || first.HighlightID != "E001-0001" || first.RawRelativePath != "highlight_sources/E001_0001.mp4" {
		t.Fatalf("unexpected first identity: %+v", first)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	if first.SourceSize != info.Size() || first.SourceMTimeNS != info.ModTime().UnixNano() {
		t.Fatalf("source identity was not frozen: %+v", first)
	}
	afterFirst, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.AppendSelected(streamSelected(source, 2))
	if err != nil {
		t.Fatal(err)
	}
	if second.Seq != 2 || second.HighlightID != "E002-0002" {
		t.Fatalf("unexpected second identity: %+v", second)
	}
	afterSecond, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterSecond.Selected[0], afterFirst.Selected[0]) {
		t.Fatalf("existing prefix changed:\n before=%+v\n  after=%+v", afterFirst.Selected[0], afterSecond.Selected[0])
	}
	if !afterSecond.CanResumeAnalysis() {
		t.Fatal("running stream cannot resume analysis")
	}
	if _, err := store.Resume("stream-task", strings.Repeat("a", 64), validStreamExecution()); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name        string
		task        string
		fingerprint string
		execution   Execution
	}{
		{name: "task", task: "other", fingerprint: strings.Repeat("a", 64), execution: validStreamExecution()},
		{name: "input", task: "stream-task", fingerprint: strings.Repeat("b", 64), execution: validStreamExecution()},
		{name: "execution", task: "stream-task", fingerprint: strings.Repeat("a", 64), execution: func() Execution {
			value := validStreamExecution()
			value.Center.SnapshotSHA256 = strings.Repeat("e", 64)
			return value
		}()},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := store.Resume(test.task, test.fingerprint, test.execution); !errors.Is(err, ErrInvalid) {
				t.Fatalf("identity mismatch resumed: %v", err)
			}
		})
	}
	if _, err := store.Create("stream-task", strings.Repeat("a", 64), validStreamExecution()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("existing stream catalog replaced: %v", err)
	}
}

func TestStreamCatalogCapacityFailureCanResumeWithoutSchemaChange(t *testing.T) {
	store, _ := createStreamStore(t)
	legacy := StreamAnalysisState{State: StreamStateFailed, StopReason: "streaming_backend_unavailable"}
	if err := store.UpdateAnalysis(legacy, domain.AnalysisSummary{}); err != nil {
		t.Fatal(err)
	}
	value, err := store.Resume("stream-task", strings.Repeat("a", 64), validStreamExecution())
	if err != nil || value.CanResumeAnalysis() {
		t.Fatalf("legacy failure resumed: %+v err=%v", value, err)
	}
	if err := store.UpdateAnalysis(StreamAnalysisState{State: StreamStateFailed, StopReason: "center_spool_full"}, value.AnalysisSummary); err != nil {
		t.Fatal(err)
	}
	value, err = store.Load()
	if err != nil || !value.CanResumeAnalysis() {
		t.Fatalf("capacity failure cannot resume: %+v err=%v", value, err)
	}
	if value.SchemaVersion != StreamSchemaVersion {
		t.Fatalf("schema changed to %d", value.SchemaVersion)
	}
}

func TestStreamCatalogTerminalStatesOnlyResumeOutput(t *testing.T) {
	for _, state := range []StreamAnalysisState{
		{State: StreamStateTargetReached, CurrentEpisode: 1, CommittedThroughSec: 30, StopReason: "target_reached"},
		{State: StreamStateExhausted, CurrentEpisode: 2, CommittedThroughSec: 60, StopReason: "exhausted"},
		{State: StreamStateFailed, CurrentEpisode: 1, CommittedThroughSec: 20, StopReason: "asr_failed"},
	} {
		t.Run(state.State, func(t *testing.T) {
			store, source := createStreamStore(t)
			if _, err := store.AppendSelected(streamSelected(source, 1)); err != nil {
				t.Fatal(err)
			}
			before, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			summary := domain.NewAnalysisSummary(2, 0.7, 0.8)
			summary.SelectedEvents = 1
			if err := store.UpdateAnalysis(state, summary); err != nil {
				t.Fatal(err)
			}
			after, err := store.Resume("stream-task", strings.Repeat("a", 64), validStreamExecution())
			if err != nil {
				t.Fatal(err)
			}
			if after.CanResumeAnalysis() || !reflect.DeepEqual(after.Selected, before.Selected) {
				t.Fatalf("terminal resume changed analysis or selection: %+v", after)
			}
			if _, err := store.AppendSelected(streamSelected(source, 2)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("terminal catalog accepted another highlight: %v", err)
			}
		})
	}
}

func TestStreamCatalogConcurrentAppendAllocatesUniqueContiguousSequences(t *testing.T) {
	store, source := createStreamStore(t)
	const count = 8
	start := make(chan struct{})
	errs := make(chan error, count)
	var wait sync.WaitGroup
	for index := range count {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, err := store.AppendSelected(streamSelected(source, index+1))
			errs <- err
		}()
	}
	close(start)
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	value, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for index, item := range value.Selected {
		if item.Seq != index+1 || seen[item.HighlightID] {
			t.Fatalf("invalid concurrent sequence at %d: %+v", index, item)
		}
		seen[item.HighlightID] = true
	}
}

func TestStreamCatalogRejectsCorruptionAndUnsafeFiles(t *testing.T) {
	store, source := createStreamStore(t)
	if _, err := store.AppendSelected(streamSelected(source, 1)); err != nil {
		t.Fatal(err)
	}
	valid, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(valid, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "old schema", mutate: func(value map[string]any) { value["schema_version"] = SchemaVersion }},
		{name: "duplicate id", mutate: func(value map[string]any) {
			selected := value["selected"].([]any)
			selected = append(selected, selected[0])
			value["selected"] = selected
		}},
		{name: "unsafe raw path", mutate: func(value map[string]any) {
			value["selected"].([]any)[0].(map[string]any)["raw_relative_path"] = "../raw.mp4"
		}},
		{name: "unknown field", mutate: func(value map[string]any) { value["api_key"] = "secret" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := map[string]any{}
			data, err := json.Marshal(decoded)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &candidate); err != nil {
				t.Fatal(err)
			}
			test.mutate(candidate)
			data, err = json.Marshal(candidate)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(store.Path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Load(); err == nil {
				t.Fatal("invalid stream catalog accepted")
			}
		})
	}
	if err := os.WriteFile(store.Path, valid, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(store.Path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(target, valid, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, store.Path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := store.Load(); !errors.Is(err, workspace.ErrUnsafePath) {
		t.Fatalf("linked catalog accepted: %v", err)
	}
}

func TestStreamCheckpointStablePrefixAndIdentity(t *testing.T) {
	store, _ := createStreamStore(t)
	identity := strings.Repeat("d", 64)
	executionSHA := strings.Repeat("f", 64)
	checkpoint := StreamCheckpoint{
		SourceIdentity:      identity,
		ExecutionSHA256:     executionSHA,
		CommittedThroughSec: 30,
		StableItems: []domain.TranscriptItem{
			{StartSec: 1, EndSec: 4, Text: "第一句", Words: []domain.TranscriptWord{}},
			{StartSec: 5, EndSec: 9, Text: "第二句", Words: []domain.TranscriptWord{}},
		},
		TerminalReason: "target_reached",
	}
	if err := store.SaveCheckpoint(checkpoint); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadCheckpoint(identity, executionSHA)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Complete || !reflect.DeepEqual(loaded.StableItems, checkpoint.StableItems) {
		t.Fatalf("partial checkpoint changed: %+v", loaded)
	}
	for _, test := range []struct {
		name      string
		source    string
		execution string
	}{
		{name: "source", source: strings.Repeat("b", 64), execution: executionSHA},
		{name: "execution", source: identity, execution: strings.Repeat("c", 64)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := store.LoadCheckpoint(test.source, test.execution); !errors.Is(err, ErrInvalid) {
				t.Fatalf("checkpoint identity mismatch accepted: %v", err)
			}
		})
	}
}

func TestStreamCheckpointRejectsHypothesisLikeOrInvalidTimeline(t *testing.T) {
	valid := StreamCheckpoint{
		SourceIdentity:      strings.Repeat("a", 64),
		ExecutionSHA256:     strings.Repeat("b", 64),
		CommittedThroughSec: 10,
		StableItems:         []domain.TranscriptItem{{StartSec: 1, EndSec: 4, Text: "稳定", Words: []domain.TranscriptWord{}}},
		TerminalReason:      "canceled",
	}
	for _, test := range []struct {
		name   string
		mutate func(*StreamCheckpoint)
	}{
		{name: "beyond committed prefix", mutate: func(c *StreamCheckpoint) { c.StableItems[0].EndSec = 11 }},
		{name: "empty hypothesis text", mutate: func(c *StreamCheckpoint) { c.StableItems[0].Text = " " }},
		{name: "unsorted", mutate: func(c *StreamCheckpoint) {
			c.StableItems = append(c.StableItems, domain.TranscriptItem{StartSec: 2, EndSec: 5, Text: "回退", Words: []domain.TranscriptWord{}})
		}},
		{name: "partial eof", mutate: func(c *StreamCheckpoint) { c.TerminalReason = "eof" }},
		{name: "complete without eof", mutate: func(c *StreamCheckpoint) { c.Complete = true }},
		{name: "unknown reason", mutate: func(c *StreamCheckpoint) { c.TerminalReason = "hypothesis" }},
		{name: "invalid source", mutate: func(c *StreamCheckpoint) { c.SourceIdentity = "source" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := valid
			candidate.StableItems = append([]domain.TranscriptItem{}, valid.StableItems...)
			test.mutate(&candidate)
			if err := candidate.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("invalid checkpoint accepted: %v", err)
			}
		})
	}
	complete := valid
	complete.Complete = true
	complete.TerminalReason = "eof"
	if err := complete.Validate(); err != nil {
		t.Fatalf("natural EOF checkpoint rejected: %v", err)
	}
}

func TestStreamCatalogJSONContainsNoSecretsOrHypothesis(t *testing.T) {
	store, _ := createStreamStore(t)
	data, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(data))
	for _, forbidden := range []string{"api_key", "authorization", "hypothesis", "whisper_stream_cli_path", "cache_directory", "audio_path", "video_path"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("stream catalog leaked %q: %s", forbidden, data)
		}
	}
}

func TestResumeStreamAllowsDeletedEpisodesAndRejectsChangedSurvivors(t *testing.T) {
	root := t.TempDir()
	store := NewStreamStore(root)
	exec := validStreamExecution()
	var episodes []domain.Episode
	for _, ep := range []int{1, 2, 3} {
		path := filepath.Join(root, fmt.Sprintf("E%03d.mp4", ep))
		if err := os.WriteFile(path, []byte(strings.Repeat("x", ep*10)), 0o600); err != nil {
			t.Fatal(err)
		}
		episodes = append(episodes, domain.Episode{EpisodeNumber: ep, VideoPath: path})
	}
	inputs, err := StreamEpisodeInputsFromEpisodes(episodes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWithInputs("task-1", strings.Repeat("a", 64), exec, inputs); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(episodes[0].VideoPath); err != nil {
		t.Fatal(err)
	}
	current, err := StreamEpisodeInputsFromEpisodes(episodes[1:])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResumeStream("task-1", exec, current); err != nil {
		t.Fatalf("deleted prefix rejected: %v", err)
	}
	if _, err := store.ResumeStream("other-task", exec, current); !errors.Is(err, ErrInvalid) {
		t.Fatalf("task mismatch = %v, want ErrInvalid", err)
	}
	mutatedExec := exec
	mutatedExec.PromptVersion = exec.PromptVersion + "-changed"
	if _, err := store.ResumeStream("task-1", mutatedExec, current); !errors.Is(err, ErrInvalid) {
		t.Fatalf("execution mismatch = %v, want ErrInvalid", err)
	}

	future := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(episodes[1].VideoPath, future, future); err != nil {
		t.Fatal(err)
	}
	changedCurrent, err := StreamEpisodeInputsFromEpisodes(episodes[1:])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResumeStream("task-1", exec, changedCurrent); !errors.Is(err, ErrInputChanged) {
		t.Fatalf("surviving mtime change = %v, want ErrInputChanged", err)
	}
}

func TestStreamCatalogProcessedLedgerAndLegacyResume(t *testing.T) {
	root := t.TempDir()
	store := NewStreamStore(root)
	exec := validStreamExecution()
	src1 := filepath.Join(root, "E001.mp4")
	src2 := filepath.Join(root, "E002.mp4")
	os.WriteFile(src1, []byte("one"), 0o600)
	os.WriteFile(src2, []byte("two-two"), 0o600)
	episodes := []domain.Episode{{EpisodeNumber: 1, VideoPath: src1}, {EpisodeNumber: 2, VideoPath: src2}}
	inputs, err := StreamEpisodeInputsFromEpisodes(episodes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWithInputs("task-ledger", strings.Repeat("c", 64), exec, inputs); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkEpisodeProcessed(inputs[1]); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkEpisodeProcessed(inputs[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkEpisodeProcessed(inputs[1]); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded.ProcessedEpisodeNumbers, []int{1, 2}) || loaded.Analysis.CurrentEpisode != 2 || loaded.Analysis.State != StreamStateRunning {
		t.Fatalf("unexpected ledger: %+v", loaded)
	}
	if err := store.UpdateAnalysis(StreamAnalysisState{State: StreamStateRunning}, domain.AnalysisSummary{}); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded.ProcessedEpisodeNumbers, []int{1, 2}) || reloaded.EpisodeInputs == nil {
		t.Fatalf("UpdateAnalysis lost ledger: %+v", reloaded)
	}
	legacyVal, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	legacyVal.EpisodeInputs = nil
	legacyVal.ProcessedEpisodeNumbers = nil
	legacyRaw, _ := json.Marshal(legacyVal)
	os.WriteFile(store.Path, legacyRaw, 0o600)
	legacyLoaded, err := store.Load()
	if err != nil || legacyLoaded.EpisodeInputs != nil {
		t.Fatalf("legacy catalog should decode nil EpisodeInputs: %+v %v", legacyLoaded, err)
	}

	legacyRoot := t.TempDir()
	legacyStore := NewStreamStore(legacyRoot)
	legacySrc := filepath.Join(legacyRoot, "E002.mp4")
	os.WriteFile(legacySrc, []byte("legacy-two"), 0o600)
	if _, err := legacyStore.Create("legacy-task", strings.Repeat("d", 64), exec); err != nil {
		t.Fatal(err)
	}
	sel, err := legacyStore.AppendSelected(streamSelected(legacySrc, 2))
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := legacyStore.Path
	legacyCat, err := legacyStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	legacyCat.EpisodeInputs = nil
	legacyCat.ProcessedEpisodeNumbers = nil
	legacyRaw, _ = json.Marshal(legacyCat)
	os.WriteFile(legacyPath, legacyRaw, 0o600)

	if _, err := legacyStore.ResumeStream("legacy-task", exec, nil); err != nil {
		t.Fatalf("legacy surviving unchanged source rejected: %v", err)
	}
	if err := os.Remove(legacySrc); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyStore.ResumeStream("legacy-task", exec, nil); err != nil {
		t.Fatalf("legacy deleted selected source rejected: %v", err)
	}
	os.WriteFile(legacySrc, []byte("legacy-two-changed-size"), 0o600)
	if _, err := legacyStore.ResumeStream("legacy-task", exec, nil); !errors.Is(err, ErrInputChanged) {
		t.Fatalf("legacy changed selected source = %v, want ErrInputChanged (sel=%+v)", err, sel)
	}

	bad := loaded
	bad.EpisodeInputs = []StreamEpisodeInput{inputs[0], inputs[0]}
	if err := bad.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate episode inputs accepted: %v", err)
	}
	bad = loaded
	bad.ProcessedEpisodeNumbers = []int{99}
	if err := bad.Validate(); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown processed episode accepted: %v", err)
	}
}
