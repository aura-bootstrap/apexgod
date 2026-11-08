package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/generation_server/highlight/domain"
)

func validCatalog(taskID string) Catalog {
	return Catalog{
		SchemaVersion: LegacySchemaVersion, TaskID: taskID, TaskMode: "highlight", InputFingerprint: strings.Repeat("a", 64),
		Execution: Execution{ServerConfigRef: &ConfigRef{Track: "traditional", Version: 7, SHA256: strings.Repeat("b", 64), SecretRevision: "revision-7"}},
		Selected: []Selected{{
			Seq: 1, HighlightID: "E001-00000-000", EpisodeNumber: 1, SourcePath: `C:\episodes\E01.mp4`,
			SourceSize: 100, SourceMTimeNS: 123, StartSec: 1, EndSec: 10, Title: "完整事件", Score: 0.9,
			Reason: "完整铺垫", Tags: []string{"冲突"}, RawRelativePath: "highlight_sources/E001_0001.mp4",
		}},
		AnalysisSummary: domain.NewAnalysisSummary(1, 0.7, 0.8),
	}
}

func TestImmutableCatalogRoundTripResumeAndLeakCheck(t *testing.T) {
	store := NewStore(t.TempDir())
	value := validCatalog("task-1")
	if err := store.Create(value); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Resume("task-1", value.InputFingerprint, value.Execution)
	if err != nil || len(loaded.Selected) != 1 || loaded.Selected[0].Seq != 1 {
		t.Fatalf("resume failed: %+v %v", loaded, err)
	}
	value.TaskID = "changed"
	if err := store.Create(value); err == nil {
		t.Fatal("existing catalog was replaced")
	}
	loaded.TaskID = "changed"
	if _, err := store.Resume("task-1", loaded.InputFingerprint, loaded.Execution); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resume("task-1", strings.Repeat("c", 64), loaded.Execution); err == nil {
		t.Fatal("input fingerprint mismatch accepted")
	}
	data, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"api_key", "SecretARN", "SecretVersionID", "data:image", "prompt"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("catalog contains forbidden material %q: %s", forbidden, data)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
}

func audioTextCatalog(taskID string) Catalog {
	value := validCatalog(taskID)
	value.SchemaVersion = SchemaVersion
	value.Execution = Execution{
		DevelopmentConfigVersion: 7,
		AnalysisChain:            domain.AnalysisChainAudioTextV1,
		AudioFeatureSchema:       domain.AudioFeatureSchemaV1,
		PromptVersion:            domain.AudioTextPromptV1,
		ModelExecution:           domain.ModelExecutionLocal,
		ScoreRoute:               domain.ScoreRouteLoopback,
		LocalConfigVersion:       7,
		LocalConfigSHA256:        strings.Repeat("d", 64),
		LocalVision: &LocalVisionExecution{
			ConfigVersion: 2, ConfigSHA256: strings.Repeat("e", 64), Model: "vision", BaseURL: "http://127.0.0.1:11434/v1",
		},
	}
	return value
}

func TestAudioTextCatalogRoundTripAndAmbiguousExecutionRejection(t *testing.T) {
	store := NewStore(t.TempDir())
	value := audioTextCatalog("audio-task")
	if err := store.Create(value); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resume(value.TaskID, value.InputFingerprint, value.Execution); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*Catalog)
	}{
		{name: "missing chain", mutate: func(c *Catalog) { c.Execution.AnalysisChain = "" }},
		{name: "missing route", mutate: func(c *Catalog) { c.Execution.ScoreRoute = "" }},
		{name: "mixed legacy", mutate: func(c *Catalog) { c.SchemaVersion = LegacySchemaVersion }},
		{name: "missing public hash", mutate: func(c *Catalog) { c.Execution.LocalConfigSHA256 = "" }},
		{name: "local versions disagree", mutate: func(c *Catalog) { c.Execution.LocalConfigVersion++ }},
		{name: "local ref disagrees", mutate: func(c *Catalog) {
			c.Execution.ServerConfigRef = &ConfigRef{Track: "traditional", Version: 8, SHA256: strings.Repeat("d", 64)}
		}},
		{name: "cloud loopback", mutate: func(c *Catalog) { c.Execution.ModelExecution = domain.ModelExecutionCloud }},
		{name: "remote vision", mutate: func(c *Catalog) { c.Execution.LocalVision.BaseURL = "https://example.com/v1" }},
		{name: "vision query", mutate: func(c *Catalog) { c.Execution.LocalVision.BaseURL = "http://127.0.0.1:11434/v1?key=secret" }},
		{name: "vision empty query", mutate: func(c *Catalog) { c.Execution.LocalVision.BaseURL = "http://127.0.0.1:11434/v1?" }},
		{name: "direct versions disagree", mutate: func(c *Catalog) {
			c.Execution.ModelExecution = domain.ModelExecutionCloud
			c.Execution.ScoreRoute = domain.ScoreRouteDirect
			c.Execution.LocalVision = nil
			c.Execution.LocalConfigVersion++
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalid := audioTextCatalog("audio-task")
			test.mutate(&invalid)
			if err := invalid.Validate(); !errors.Is(err, ErrAmbiguousExecution) {
				t.Fatalf("expected ambiguous execution, got %v", err)
			}
		})
	}
}

func TestEveryAudioTextExecutionFieldParticipatesInResumeIdentity(t *testing.T) {
	store := NewStore(t.TempDir())
	value := audioTextCatalog("audio-task")
	if err := store.Create(value); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		mutate func(*Execution)
	}{
		{name: "chain", mutate: func(e *Execution) { e.AnalysisChain = domain.AnalysisChainLegacyContactSheetV1 }},
		{name: "audio schema", mutate: func(e *Execution) { e.AudioFeatureSchema = "changed" }},
		{name: "prompt", mutate: func(e *Execution) { e.PromptVersion = "changed" }},
		{name: "execution", mutate: func(e *Execution) { e.ModelExecution = domain.ModelExecutionCloud }},
		{name: "route", mutate: func(e *Execution) { e.ScoreRoute = domain.ScoreRouteDirect }},
		{name: "config version", mutate: func(e *Execution) { e.LocalConfigVersion++ }},
		{name: "config hash", mutate: func(e *Execution) { e.LocalConfigSHA256 = strings.Repeat("f", 64) }},
		{name: "vision model", mutate: func(e *Execution) { e.LocalVision.Model = "changed" }},
		{name: "vision endpoint", mutate: func(e *Execution) { e.LocalVision.BaseURL = "http://localhost:11434/v1" }},
		{name: "vision disabled", mutate: func(e *Execution) { e.LocalVision = nil }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			execution := value.Execution
			vision := *execution.LocalVision
			execution.LocalVision = &vision
			test.mutate(&execution)
			if _, err := store.Resume(value.TaskID, value.InputFingerprint, execution); !errors.Is(err, ErrInvalid) {
				t.Fatalf("changed execution resumed: %v", err)
			}
		})
	}
}

func TestLegacyWireRejectsExplicitZeroValueNewFields(t *testing.T) {
	for _, test := range []struct {
		name  string
		field string
		value any
	}{
		{name: "empty chain", field: "analysis_chain", value: ""},
		{name: "zero local version", field: "local_config_version", value: 0},
		{name: "null vision", field: "local_vision", value: nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(validCatalog("legacy-task"))
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatal(err)
			}
			decoded["execution"].(map[string]any)[test.field] = test.value
			data, err = json.Marshal(decoded)
			if err != nil {
				t.Fatal(err)
			}
			store := NewStore(t.TempDir())
			if err := os.WriteFile(store.Path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Load(); !errors.Is(err, ErrAmbiguousExecution) {
				t.Fatalf("explicit new field accepted: %v", err)
			}
		})
	}
}

func TestConcurrentCatalogCreateCommitsOnlyOneImmutableFile(t *testing.T) {
	store := NewStore(t.TempDir())
	const creators = 8
	start := make(chan struct{})
	errorsByCreator := make(chan error, creators)
	var wait sync.WaitGroup
	for range creators {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			errorsByCreator <- store.Create(validCatalog("task"))
		}()
	}
	close(start)
	wait.Wait()
	close(errorsByCreator)
	succeeded := 0
	for err := range errorsByCreator {
		if err == nil {
			succeeded++
		} else if !errors.Is(err, ErrInvalid) {
			t.Fatalf("unexpected concurrent create error: %v", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("concurrent creates succeeded %d times", succeeded)
	}
	if _, err := store.Load(); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyCatalogBytesAreNotMigrated(t *testing.T) {
	store := NewStore(t.TempDir())
	value := validCatalog("legacy-task")
	if err := store.Create(value); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || strings.Contains(string(after), "analysis_chain") {
		t.Fatalf("legacy catalog was migrated: %s", after)
	}
}

func TestCatalogRejectsCorruptionUnsafePathsAndIdentityMismatch(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*Catalog)
	}{
		{name: "sequence", mutate: func(c *Catalog) { c.Selected[0].Seq = 2 }},
		{name: "absolute raw", mutate: func(c *Catalog) { c.Selected[0].RawRelativePath = `C:\temp\raw.mp4` }},
		{name: "parent raw", mutate: func(c *Catalog) { c.Selected[0].RawRelativePath = "../raw.mp4" }},
		{name: "wrong track", mutate: func(c *Catalog) { c.Execution.ServerConfigRef.Track = "v3" }},
		{name: "bad range", mutate: func(c *Catalog) { c.Selected[0].EndSec = c.Selected[0].StartSec }},
	} {
		t.Run(test.name, func(t *testing.T) {
			value := validCatalog("task")
			test.mutate(&value)
			if err := value.Validate(); err == nil {
				t.Fatal("invalid catalog accepted")
			}
		})
	}
	store := NewStore(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(store.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"schema_version":1} trailing`, `{"schema_version":1,"unknown":true}`, `{"schema_version":2,"api_key":"secret"}`} {
		if err := os.WriteFile(store.Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(); err == nil {
			t.Fatalf("corrupt catalog accepted: %s", body)
		}
	}
}
