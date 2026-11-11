package userapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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

	"fengshen-slicer/generation_server/highlight/catalog"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/workspace"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/engine"
	integration "fengshen-slicer/engine/modelclient"
	"fengshen-slicer/engine/modelclient/mediaclient"
)

func mediaJournalFixture(scene string) mediaclient.Receipt {
	component := map[string]string{"timbre.separate": "demucs-runner", "timbre.convert": "seedvc-runner", "image.face": "haar-consumer"}[scene]
	b := mediaclient.Binding{
		Binding:   integration.ExecutionBindingRef{Scene: scene, Revision: 1, SHA256: strings.Repeat("a", 64)},
		Component: integration.ExecutionComponentRef{ID: component, Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: "test/v1"},
	}
	r := mediaclient.Receipt{TaskID: "1", SessionID: "session", RequestID: "request", Binding: b, Body: integration.RuntimeBody{Component: b.Component}}
	switch scene {
	case "timbre.separate":
		r.Body.Separate = &integration.RuntimeAssetInput{AssetID: "asset"}
	case "timbre.convert":
		r.Body.Convert = &integration.RuntimeConvertInput{AssetID: "asset", ReferenceAssetID: "reference"}
	case "image.face":
		r.Body.Face = &integration.RuntimeAssetInput{AssetID: "asset"}
	}
	return r
}

func mediaJournalSnapshot(r mediaclient.Receipt, state integration.RuntimeState, cursor uint64) mediaclient.Receipt {
	// Match integration.RuntimeClient.Submit's frozen envelope, not the HTTP envelope.
	raw, _ := json.Marshal(struct {
		Binding integration.ExecutionBindingRef
		Body    integration.RuntimeBody
	}{r.Binding.Binding, r.Body})
	sum := sha256.Sum256(raw)
	r.Snapshot = &integration.RuntimeSnapshot{ID: "job-" + r.RequestID, TaskID: r.TaskID, SessionID: r.SessionID, RequestID: r.RequestID, Binding: r.Binding.Binding, BodySHA256: hex.EncodeToString(sum[:]), State: state, Cursor: cursor, CreatedAt: time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)}
	if state.Terminal() {
		r.Snapshot.FinishedAt = r.Snapshot.CreatedAt.Add(time.Second)
	}
	return r
}

func newMediaJournal(t *testing.T) *centerJobJournal {
	t.Helper()
	j, err := openCenterJobJournal(t.TempDir(), "1", strings.Repeat("d", 64))
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func recordMediaJournal(t *testing.T, j *centerJobJournal, r mediaclient.Receipt) error {
	t.Helper()
	return j.recordMedia(r)
}

func readMediaJournal(t *testing.T, j *centerJobJournal) []mediaclient.Receipt {
	t.Helper()
	raw, err := os.ReadFile(j.path)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Media []mediaclient.Receipt `json:"media_requests"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	return saved.Media
}

func TestCenterMediaJournalSourceCleanupGuard(t *testing.T) {
	for _, tc := range []struct {
		name    string
		state   integration.RuntimeState
		ack     bool
		blocked bool
	}{
		{name: "empty"},
		{name: "intent", blocked: true},
		{name: "running", state: "running", blocked: true},
		{name: "unacked", state: "succeeded", blocked: true},
		{name: "acked", state: "succeeded", ack: true},
		{name: "failed", state: "failed"},
		{name: "cancelled", state: "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newMediaJournal(t)
			if tc.name != "empty" {
				r := mediaJournalFixture("timbre.separate")
				if tc.state != "" {
					r = mediaJournalSnapshot(r, tc.state, 1)
					r.Snapshot.Acknowledged = tc.ack
				}
				j.data.MediaRequests = []centerMediaReceipt{{TaskID: r.TaskID, SessionID: r.SessionID, RequestID: r.RequestID, Binding: r.Binding, Body: r.Body, Snapshot: r.Snapshot}}
			}
			err := j.beforeSourceCleanup()
			if tc.blocked {
				if err == nil || err.Error() != "center_job_outcome_unresolved" {
					t.Fatalf("guard error=%v", err)
				}
			} else if err != nil {
				t.Fatalf("guard error=%v", err)
			}
		})
	}
}

func TestCenterMediaJournalDirectoryBarrierFailures(t *testing.T) {
	for _, stage := range []string{"intent", "completion", "existing_completion", "journal"} {
		t.Run(stage, func(t *testing.T) {
			j := newMediaJournal(t)
			r := mediaJournalFixture("image.face")
			persist := j.persist
			failure := errors.New("injected directory flush failure")
			if stage != "intent" {
				if err := j.recordMedia(r); err != nil {
					t.Fatal(err)
				}
				r = mediaJournalSnapshot(r, "succeeded", 2)
				if err := j.recordMedia(r); err != nil {
					t.Fatal(err)
				}
				r.Completion = &integration.RuntimeCompletion{Snapshot: *r.Snapshot, Body: r.Body, Result: integration.RuntimeResult{Component: r.Binding.Component, Face: integration.RuntimeFrontal}}
				if stage == "existing_completion" {
					if err := j.recordMedia(r); err != nil {
						t.Fatal(err)
					}
				}
			}
			before, _ := json.Marshal(j.data)
			calls := 0
			j.persist = func(path, root string) error {
				calls++
				if stage == "journal" && path != j.path {
					return persist(path, root)
				}
				return failure
			}
			if err := j.recordMedia(r); !errors.Is(err, failure) || calls == 0 {
				t.Fatalf("barrier failure ignored: %v calls=%d", err, calls)
			}
			after, _ := json.Marshal(j.data)
			if !bytes.Equal(before, after) {
				t.Fatal("failed publication advanced in-memory journal")
			}
			if stage != "intent" && j.beforeSourceCleanup() == nil {
				t.Fatal("failed publication authorized source cleanup")
			}
			j.persist = persist
			if err := j.recordMedia(r); err != nil {
				t.Fatal("failed to reestablish directory barrier", err)
			}
		})
	}
}

func TestCenterMediaJournalIntentOwnedAndDurable(t *testing.T) {
	for _, scene := range []string{"timbre.separate", "timbre.convert", "image.face"} {
		t.Run(scene, func(t *testing.T) {
			j := newMediaJournal(t)
			r := mediaJournalFixture(scene)
			if err := recordMediaJournal(t, j, r); err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(r)
			saved := readMediaJournal(t, j)
			got, _ := json.Marshal(saved[0])
			if len(saved) != 1 || !bytes.Equal(got, want) || saved[0].Snapshot != nil {
				t.Fatal("POST intent not durably retained")
			}
			switch scene {
			case "timbre.separate":
				r.Body.Separate.AssetID = "mutated"
			case "timbre.convert":
				r.Body.Convert.ReferenceAssetID = "mutated"
			case "image.face":
				r.Body.Face.AssetID = "mutated"
			}
			if err := j.begin(); err != nil {
				t.Fatal(err)
			}
			got, _ = json.Marshal(readMediaJournal(t, j)[0])
			if !bytes.Equal(got, want) {
				t.Fatal("caller owns persisted pointers")
			}
			if _, err := openCenterJobJournal(filepath.Dir(j.path), "1", j.data.SnapshotSHA256); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCenterMediaJournalValidation(t *testing.T) {
	cases := map[string]func(*mediaclient.Receipt){
		"task":               func(r *mediaclient.Receipt) { r.TaskID = "2" },
		"session":            func(r *mediaclient.Receipt) { r.SessionID = "bad/session" },
		"request":            func(r *mediaclient.Receipt) { r.RequestID = "" },
		"binding":            func(r *mediaclient.Receipt) { r.Binding.Binding.Revision = 0 },
		"component":          func(r *mediaclient.Receipt) { r.Binding.Component.ID = "llama-runtime" },
		"body_component":     func(r *mediaclient.Receipt) { r.Body.Component.Version = "v2" },
		"body_asset":         func(r *mediaclient.Receipt) { r.Body.Separate.AssetID = "C:/secret.wav" },
		"extra_body":         func(r *mediaclient.Receipt) { r.Body.Face = &integration.RuntimeAssetInput{AssetID: "asset"} },
		"no_body":            func(r *mediaclient.Receipt) { r.Body.Separate = nil },
		"snapshot_task":      func(r *mediaclient.Receipt) { r.Snapshot.TaskID = "2" },
		"snapshot_session":   func(r *mediaclient.Receipt) { r.Snapshot.SessionID = "other" },
		"snapshot_request":   func(r *mediaclient.Receipt) { r.Snapshot.RequestID = "other" },
		"snapshot_binding":   func(r *mediaclient.Receipt) { r.Snapshot.Binding.Revision++ },
		"snapshot_hash":      func(r *mediaclient.Receipt) { r.Snapshot.BodySHA256 = strings.Repeat("c", 64) },
		"snapshot_cursor":    func(r *mediaclient.Receipt) { r.Snapshot.Cursor = 0 },
		"snapshot_state":     func(r *mediaclient.Receipt) { r.Snapshot.State = "invented" },
		"snapshot_timestamp": func(r *mediaclient.Receipt) { r.Snapshot.State = "succeeded" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			j := newMediaJournal(t)
			r := mediaJournalSnapshot(mediaJournalFixture("timbre.separate"), "queued", 1)
			mutate(&r)
			before, _ := json.Marshal(j.data)
			if err := recordMediaJournal(t, j, r); err == nil {
				t.Fatal("invalid receipt accepted")
			}
			after, _ := json.Marshal(j.data)
			if !bytes.Equal(before, after) {
				t.Fatal("invalid receipt mutated memory")
			}
			if _, err := os.Stat(j.path); !os.IsNotExist(err) {
				t.Fatal("invalid receipt written")
			}
		})
	}
	for _, pitch := range []int{-25, 25} {
		j := newMediaJournal(t)
		r := mediaJournalFixture("timbre.convert")
		r.Body.Convert.Pitch = pitch
		if err := recordMediaJournal(t, j, r); err == nil {
			t.Fatal("invalid pitch accepted")
		}
	}
}

func TestCenterMediaJournalTransitionsAndAtomicFailure(t *testing.T) {
	j := newMediaJournal(t)
	intent := mediaJournalFixture("timbre.separate")
	if err := recordMediaJournal(t, j, intent); err != nil {
		t.Fatal(err)
	}
	if err := recordMediaJournal(t, j, intent); err != nil {
		t.Fatal(err)
	}
	queued := mediaJournalSnapshot(intent, "queued", 2)
	if err := recordMediaJournal(t, j, queued); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"body", "binding", "component", "nil", "job", "created", "cursor"} {
		t.Run(change, func(t *testing.T) {
			r := mediaJournalSnapshot(mediaJournalFixture("timbre.separate"), "running", 3)
			switch change {
			case "body":
				r.Body.Separate.AssetID = "different"
			case "binding":
				r.Binding.Binding.Revision++
			case "component":
				r.Binding.Component.Version = "v2"
				r.Body.Component = r.Binding.Component
			case "nil":
				r.Snapshot = nil
			case "job":
				r.Snapshot.ID = "different"
			case "created":
				r.Snapshot.CreatedAt = r.Snapshot.CreatedAt.Add(time.Second)
			case "cursor":
				r.Snapshot.Cursor = 1
			}
			if err := recordMediaJournal(t, j, r); err == nil {
				t.Fatal("conflict accepted")
			}
		})
	}
	terminal := mediaJournalSnapshot(intent, "succeeded", 4)
	original := j.path
	before, _ := json.Marshal(j.data)
	oldDisk, _ := os.ReadFile(original)
	j.path = t.TempDir()
	if err := recordMediaJournal(t, j, terminal); err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	after, _ := json.Marshal(j.data)
	disk, _ := os.ReadFile(original)
	if !bytes.Equal(before, after) || !bytes.Equal(oldDisk, disk) {
		t.Fatal("failed update changed receipt")
	}
	j.path = original
	if err := recordMediaJournal(t, j, terminal); err != nil {
		t.Fatal(err)
	}
	terminal.Snapshot.State = "running"
	if err := j.begin(); err != nil {
		t.Fatal(err)
	}
	if readMediaJournal(t, j)[0].Snapshot.State != "succeeded" {
		t.Fatal("snapshot pointer not owned")
	}
	if err := recordMediaJournal(t, j, terminal); err == nil {
		t.Fatal("terminal revived")
	}
	terminal.Snapshot.State = "failed"
	if err := recordMediaJournal(t, j, terminal); err == nil {
		t.Fatal("terminal changed")
	}
}

func TestCenterMediaJournalResumeAndFinishFailClosed(t *testing.T) {
	for _, chain := range []domain.AnalysisChain{domain.AnalysisChainAudioTextV1, domain.AnalysisChainAudioTextStreamV1} {
		for _, state := range []integration.RuntimeState{"", "queued", "running", "succeeded", "failed", "cancelled"} {
			t.Run(string(chain)+"/"+string(state), func(t *testing.T) {
				identity, err := centerCatalogExecution(centerRunSnapshot(t))
				if err != nil {
					t.Fatal(err)
				}
				identity.AnalysisChain = chain
				work := t.TempDir()
				if chain == domain.AnalysisChainAudioTextStreamV1 {
					value := catalog.StreamCatalog{SchemaVersion: catalog.StreamSchemaVersion, TaskID: "1", TaskMode: "highlight", InputFingerprint: strings.Repeat("a", 64), Execution: identity, Analysis: catalog.StreamAnalysisState{State: catalog.StreamStateTargetReached, StopReason: "target_reached"}}
					if err := value.Validate(); err != nil {
						t.Fatal(err)
					}
					if err := catalog.WriteJSONAtomic(catalog.NewStreamStore(work).Path, value); err != nil {
						t.Fatal(err)
					}
				} else {
					value := catalog.Catalog{SchemaVersion: catalog.SchemaVersion, TaskID: "1", TaskMode: "highlight", InputFingerprint: strings.Repeat("a", 64), Execution: identity}
					if err := catalog.NewStore(work).Create(value); err != nil {
						t.Fatal(err)
					}
				}
				j, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
				if err != nil {
					t.Fatal(err)
				}
				r := mediaJournalFixture("image.face")
				if state != "" {
					r = mediaJournalSnapshot(r, state, 1)
				}
				if err := recordMediaJournal(t, j, r); err != nil {
					t.Fatal(err)
				}
				for _, active := range []bool{false, true} {
					next := j.data
					next.Active = active
					if err := j.write(next); err != nil {
						t.Fatal(err)
					}
					restored, err := openCenterJobJournal(work, "1", identity.Center.SnapshotSHA256)
					if err != nil {
						t.Fatal(err)
					}
					if err := restored.allowAnalysisResume(work, identity); (err == nil) != (state.Terminal() && state != "succeeded") {
						t.Fatalf("resume state=%q active=%v: %v", state, active, err)
					}
					if err := restored.finish(); (err == nil) != (state.Terminal() && state != "succeeded") {
						t.Fatalf("finish state=%q: %v", state, err)
					}
					if !state.Terminal() && restored.data.Active != active {
						t.Fatal("rejected finish changed active")
					}
				}
			})
		}
	}
}

func TestCenterMediaJournalStoredValidationAndLegacy(t *testing.T) {
	for _, scenario := range []string{"legacy", "valid", "task", "hash", "duplicate_request", "duplicate_job", "analysis_collision", "unknown_field"} {
		t.Run(scenario, func(t *testing.T) {
			j := newMediaJournal(t)
			r := mediaJournalSnapshot(mediaJournalFixture("image.face"), "succeeded", 3)
			rows := []mediaclient.Receipt{r}
			if scenario == "task" {
				rows[0].TaskID = "2"
			}
			if scenario == "hash" {
				rows[0].Snapshot.BodySHA256 = strings.Repeat("e", 64)
			}
			if scenario == "duplicate_request" {
				rows = append(rows, r)
			}
			if scenario == "duplicate_job" {
				other := r
				other.RequestID = "other"
				snap := *r.Snapshot
				snap.RequestID = "other"
				other.Snapshot = &snap
				rows = append(rows, other)
			}
			if scenario == "analysis_collision" {
				j.data.Jobs = []integration.RuntimeSnapshot{*r.Snapshot}
			}
			base, _ := json.Marshal(j.data)
			var fields map[string]json.RawMessage
			_ = json.Unmarshal(base, &fields)
			if scenario != "legacy" {
				fields["media_requests"], _ = json.Marshal(rows)
			}
			if scenario == "unknown_field" {
				fields["media_requests"] = json.RawMessage(strings.Replace(string(fields["media_requests"]), `"TaskID":`, `"token":"secret","TaskID":`, 1))
			}
			raw, _ := json.Marshal(fields)
			if err := os.WriteFile(j.path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			_, err := openCenterJobJournal(filepath.Dir(j.path), "1", j.data.SnapshotSHA256)
			if (err == nil) != (scenario == "valid" || scenario == "legacy") {
				t.Fatalf("scenario %s: %v", scenario, err)
			}
		})
	}
}

func TestCenterMediaJournalConcurrent(t *testing.T) {
	j := newMediaJournal(t)
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := mediaJournalFixture("image.face")
			r.RequestID = fmt.Sprintf("request-%d", i)
			if err := recordMediaJournal(t, j, r); err != nil {
				t.Error(err)
				return
			}
			r = mediaJournalSnapshot(r, "succeeded", 2)
			r.Completion = &integration.RuntimeCompletion{Snapshot: *r.Snapshot, Body: r.Body, Result: integration.RuntimeResult{Component: r.Binding.Component, Face: integration.RuntimeFrontal}}
			r.Snapshot.Acknowledged = true
			if err := recordMediaJournal(t, j, r); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if len(readMediaJournal(t, j)) != 24 {
		t.Fatal("concurrent receipt lost")
	}
	if err := j.finish(); err != nil {
		t.Fatal(err)
	}
}

func TestCenterCompleteResultPrivateBoundedAndTamperChecked(t *testing.T) {
	j := newMediaJournal(t)
	r := mediaJournalSnapshot(mediaJournalFixture("image.face"), "succeeded", 4)
	if err := j.recordMedia(r); err != nil {
		t.Fatal(err)
	}
	r.Completion = &integration.RuntimeCompletion{Snapshot: *r.Snapshot, Body: r.Body, Result: integration.RuntimeResult{Component: r.Binding.Component, Face: integration.RuntimeFrontal}}
	if err := j.recordMedia(r); err != nil {
		t.Fatal(err)
	}
	path, err := j.completionPath(r.Snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > centerCompletionLimit {
		t.Fatal("missing/big result", err)
	}
	journalRaw, _ := os.ReadFile(j.path)
	if bytes.Contains(journalRaw, []byte(`"Completion"`)) || bytes.Contains(journalRaw, []byte(`"face":"frontal"`)) {
		t.Fatal("result embedded in shared journal")
	}
	if err := j.recordMedia(r); err != nil {
		t.Fatal("non-idempotent receipt", err)
	}
	other := *r.Completion
	other.Result.Face = integration.RuntimeProfile
	if err := j.recordCompletion(other); err == nil {
		t.Fatal("accepted non-admitted result")
	}
	r.Snapshot.Acknowledged = true
	if err := j.recordMedia(r); err != nil {
		t.Fatal(err)
	}
	if _, err := openCenterJobJournal(filepath.Dir(j.path), j.data.TaskID, j.data.SnapshotSHA256); err != nil {
		t.Fatal(err)
	}
	for _, changed := range [][]byte{bytes.Replace(raw, []byte(`"face":"frontal"`), []byte(`"face":"profile"`), 1), append(raw, make([]byte, centerCompletionLimit)...)} {
		if err := os.WriteFile(path, changed, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := j.loadCompletion(*r.Snapshot); err == nil {
			t.Fatal("accepted corrupt/oversized result")
		}
		if _, err := openCenterJobJournal(filepath.Dir(j.path), j.data.TaskID, j.data.SnapshotSHA256); err == nil {
			t.Fatal("reopened invalid acknowledged result")
		}
	}
	if _, err := j.completionPath("../outside"); err == nil {
		t.Fatal("unsafe result filename")
	}
}

func TestCenterMediaJournalAnalysisCollisionRejected(t *testing.T) {
	for _, collision := range []string{"request", "job"} {
		t.Run(collision, func(t *testing.T) {
			j := newMediaJournal(t)
			r := mediaJournalSnapshot(mediaJournalFixture("image.face"), "succeeded", 2)
			if err := recordMediaJournal(t, j, r); err != nil {
				t.Fatal(err)
			}
			before, _ := json.Marshal(j.data)
			s := *r.Snapshot
			if collision == "request" {
				s.ID = "different-job"
			} else {
				s.RequestID = "different-request"
			}
			if err := j.record(s); err == nil {
				t.Fatal("analysis receipt collided with media receipt")
			}
			after, _ := json.Marshal(j.data)
			if !bytes.Equal(before, after) {
				t.Fatal("rejected collision mutated memory")
			}
		})
	}
}

// This fixture reaches the public queues without bookend, hardware or media probes.
func mediaJournalQueueConfig() *config.Config {
	c := config.Default()
	c.Project, c.SrcDir, c.OutDir = "t", ".", "."
	c.Clip.Cropping.Mode = "full"
	c.Clip.Cropping.WindowDurationSec.Min = 300
	c.Clip.Cropping.WindowDurationSec.Max = 330
	c.Clip.Bookends = config.BookendsCfg{}
	c.Encoding.Encoder.Codec = "libx264"
	c.Encoding.AutomaticEncoding.Enabled = false
	c.Encoding.GPUColorPipeline.Enabled = false
	c.Concurrency.AutomaticConcurrency.Enabled = false
	c.Concurrency.TaskScheduling.VersionsPerTask = 1
	c.Dedup.AudioTimbre.Enabled = false
	c.Overlay.TemplateFusion.Enabled = false
	return c
}

func mediaJournalQueueWAV(t *testing.T, work string) (string, []byte) {
	t.Helper()
	dir, err := workspace.CreateSourceDir(work, "source_1")
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "timbre")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// A complete mono PCM WAV, including the RIFF size and all sample bytes.
	var wav bytes.Buffer
	wav.WriteString("RIFF")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(36+320))
	wav.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(16000), uint32(32000), uint16(2), uint16(16)} {
		if err := binary.Write(&wav, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}
	wav.WriteString("data")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(320))
	wav.Write(bytes.Repeat([]byte{0x12, 0x34}, 160))
	path := filepath.Join(dir, "master_audio.wav")
	if err := os.WriteFile(path, wav.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path, wav.Bytes()
}

func TestCenterMediaJournalPublicSourceQueues(t *testing.T) {
	for _, dynamic := range []bool{false, true} {
		for _, outcome := range []string{"intent", "running", "unknownAck", "acked", "failed", "cancelled"} {
			t.Run(fmt.Sprintf("dynamic=%t/%s", dynamic, outcome), func(t *testing.T) {
				j := newMediaJournal(t)
				work := filepath.Dir(j.path)
				wav, sentinel := mediaJournalQueueWAV(t, work)
				cfg := mediaJournalQueueConfig()
				if errs := cfg.Validate(); len(errs) != 0 {
					t.Fatalf("invalid offline fixture: %v", errs)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				events := make(chan engine.Event, 4096)
				entered, released, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
				guardCalled := make(chan struct{})
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(released) }) }
				defer release()
				prepareErr := errors.New("offline prepare failure")
				var observed []engine.Event
				drain := func() {
					for {
						select {
						case event := <-events:
							observed = append(observed, event)
						default:
							return
						}
					}
				}
				opts := engine.SourceOptions{
					PrepareSource: func(_ context.Context, source engine.SourceVersion) (engine.SourceVersion, error) {
						r := mediaJournalFixture("image.face")
						if err := j.recordMedia(r); err != nil {
							t.Error(err)
							return source, err
						}
						if outcome != "intent" {
							r = mediaJournalSnapshot(r, "running", 1)
							if err := j.recordMedia(r); err != nil {
								t.Error(err)
								return source, err
							}
						}
						if outcome != "intent" && outcome != "running" {
							state := integration.RuntimeState("succeeded")
							if outcome == "failed" || outcome == "cancelled" {
								state = integration.RuntimeState(outcome)
							}
							r = mediaJournalSnapshot(r, state, 2)
							if state == "succeeded" {
								r.Completion = &integration.RuntimeCompletion{Snapshot: *r.Snapshot, Body: r.Body, Result: integration.RuntimeResult{Component: r.Binding.Component, Face: integration.RuntimeFrontal}}
							}
							if err := j.recordMedia(r); err != nil {
								t.Error(err)
								return source, err
							}
							if outcome == "acked" {
								r.Snapshot.Acknowledged = true
								if err := j.recordMedia(r); err != nil {
									t.Error(err)
									return source, err
								}
							}
						}
						return source, prepareErr
					},
					OnFailure: func(ctx context.Context, _ engine.SourceVersion, stage engine.SourceFailureStage, err error) {
						if stage != engine.SourceStagePrepare || !errors.Is(err, prepareErr) {
							t.Errorf("failure stage=%s err=%v", stage, err)
						}
						close(entered)
						select {
						case <-released:
						case <-ctx.Done():
						}
						close(exited)
					},
					BeforeSourceCleanup: func() error {
						close(guardCalled)
						select {
						case <-exited:
						default:
							t.Error("journal guard ran before worker callback returned")
						}
						store, err := dedup.OpenStore(filepath.Join(work, "store"))
						if err != nil {
							t.Error(err)
						} else if pending := store.Pending(1); len(pending) != 0 {
							t.Errorf("guard preceded worker's MarkSkipped: %v", pending)
						}
						drain()
						for _, event := range observed {
							if event.Type == engine.EvAllDone {
								t.Error("AllDone published before journal guard and cleanup")
							}
						}
						if got, err := os.ReadFile(wav); err != nil || !bytes.Equal(got, sentinel) {
							t.Errorf("WAV changed before guard: %v", err)
						}
						return j.beforeSourceCleanup()
					},
				}
				source := engine.SourceVersion{Seq: 1, Path: "unused-offline.mp4"}
				result := make(chan error, 1)
				if dynamic {
					queue, err := engine.NewDynamicSourceQueue(ctx, cfg, nil, work, "b", nil, nil, events, opts, 1)
					if err != nil {
						t.Fatal(err)
					}
					if err := queue.Submit(ctx, source); err != nil {
						t.Fatal(err)
					}
					go func() {
						err := queue.CloseAndWait(ctx)
						if again := queue.CloseAndWait(ctx); again != err {
							t.Errorf("repeat close changed result: %v / %v", err, again)
						}
						result <- err
					}()
				} else {
					go func() {
						result <- engine.RunSources(ctx, cfg, nil, work, "b", nil, nil, events, []engine.SourceVersion{source}, opts)
					}()
				}
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("worker did not reach barrier")
				}
				select {
				case <-guardCalled:
					t.Error("guard ran while worker was blocked")
				default:
				}
				release()
				var runErr error
				select {
				case runErr = <-result:
				case <-ctx.Done():
					t.Fatal("queue did not finish")
				}
				select {
				case <-guardCalled:
				default:
					t.Fatal("queue skipped journal guard")
				}
				blocked := outcome == "intent" || outcome == "running" || outcome == "unknownAck"
				if blocked {
					if runErr == nil || runErr.Error() != "center_job_outcome_unresolved" {
						t.Errorf("queue error=%v", runErr)
					}
					if got, err := os.ReadFile(wav); err != nil || !bytes.Equal(got, sentinel) {
						t.Errorf("unresolved WAV not retained intact: %v", err)
					}
				} else {
					if runErr != nil {
						t.Errorf("allowed queue error=%v", runErr)
					}
					if _, err := os.Stat(filepath.Join(work, "source_1")); !os.IsNotExist(err) {
						t.Errorf("allowed source not cleaned: %v", err)
					}
				}
				drain()
				allDone, taskDone := 0, 0
				for _, event := range observed {
					if event.Type == engine.EvAllDone {
						allDone++
						if event.Msg != "完成 1/1" {
							t.Errorf("completion=%q", event.Msg)
						}
					}
					if event.Type == engine.EvTaskDone {
						taskDone++
					}
				}
				wantDone := 1
				if blocked {
					wantDone = 0
				}
				if allDone != wantDone || taskDone != 1 {
					t.Errorf("AllDone=%d want=%d TaskDone=%d want=1", allDone, wantDone, taskDone)
				}
				if _, err := openCenterJobJournal(work, j.data.TaskID, j.data.SnapshotSHA256); err != nil {
					t.Errorf("cleanup damaged durable journal: %v", err)
				}
			})
		}
	}
}

func TestCenterMediaJournalAggregateLimits(t *testing.T) {
	for _, scenario := range []string{"rows", "bytes", "analysis_append", "append_failure"} {
		t.Run(scenario, func(t *testing.T) {
			j := newMediaJournal(t)
			r := mediaJournalFixture("image.face")
			if err := recordMediaJournal(t, j, r); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "rows":
				j.data.Jobs = make([]integration.RuntimeSnapshot, 32767)
			case "analysis_append":
				j.data.Jobs = make([]integration.RuntimeSnapshot, 32767)
			case "bytes":
				j.data.Jobs = []integration.RuntimeSnapshot{{Code: strings.Repeat("x", 16<<20)}}
			case "append_failure":
				j.path = t.TempDir()
			}
			before, _ := json.Marshal(j.data)
			var err error
			if scenario == "analysis_append" {
				s := mediaJournalSnapshot(r, "queued", 1).Snapshot
				s.ID, s.RequestID = "analysis-job", "analysis-request"
				err = j.record(*s)
			} else {
				r.RequestID = "new-request"
				err = recordMediaJournal(t, j, r)
			}
			after, _ := json.Marshal(j.data)
			if err == nil || !reflect.DeepEqual(before, after) {
				t.Fatalf("%s not atomic: %v", scenario, err)
			}
		})
	}
}
