package catalog

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
)

func validCatalog(taskID string) Catalog {
	return Catalog{
		SchemaVersion: SchemaVersion, TaskID: taskID, TaskMode: "highlight", InputFingerprint: strings.Repeat("a", 64),
		Execution: centerExecutionFromSnapshot(centerSnapshotFixture(domain.AnalysisChainAudioTextV1)),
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
	// prompt_version 是公开身份字段,不是提示词正文;泄露判据只认提示词载荷键。
	for _, forbidden := range []string{"api_key", "SecretARN", "SecretVersionID", "data:image", `"prompt":`, "prompt_text"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("catalog contains forbidden material %q: %s", forbidden, data)
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
}

func TestCenterCatalogRoundTripAndAmbiguousExecutionRejection(t *testing.T) {
	store := NewStore(t.TempDir())
	value := validCatalog("center-task")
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
		{name: "missing execution", mutate: func(c *Catalog) { c.Execution.ModelExecution = "" }},
		{name: "missing center identity", mutate: func(c *Catalog) { c.Execution.Center = nil }},
		{name: "zero center identity", mutate: func(c *Catalog) { c.Execution.Center = &CenterExecutionIdentity{} }},
		{name: "bad center hash", mutate: func(c *Catalog) { c.Execution.Center.SnapshotSHA256 = strings.Repeat("g", 64) }},
		{name: "stream chain on batch schema", mutate: func(c *Catalog) {
			c.Execution = centerExecutionFromSnapshot(centerSnapshotFixture(domain.AnalysisChainAudioTextStreamV1))
		}},
		{name: "legacy schema", mutate: func(c *Catalog) { c.SchemaVersion = 1 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalid := validCatalog("center-task")
			test.mutate(&invalid)
			if err := invalid.Validate(); err == nil {
				t.Fatal("invalid center catalog accepted")
			}
		})
	}
}

func TestEveryCenterExecutionFieldParticipatesInResumeIdentity(t *testing.T) {
	store := NewStore(t.TempDir())
	value := validCatalog("center-task")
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
		{name: "execution", mutate: func(e *Execution) { e.ModelExecution = "cloud" }},
		{name: "route", mutate: func(e *Execution) { e.ScoreRoute = "direct" }},
		{name: "snapshot hash", mutate: func(e *Execution) { e.Center.SnapshotSHA256 = strings.Repeat("f", 64) }},
		{name: "export duration", mutate: func(e *Execution) { e.Center.Export.DurationSec-- }},
		{name: "export policy version", mutate: func(e *Execution) { e.Center.Export.PolicyRef.Version++ }},
		{name: "center removed", mutate: func(e *Execution) { e.Center = nil }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			execution := value.Execution
			center := *execution.Center
			execution.Center = &center
			test.mutate(&execution)
			if _, err := store.Resume(value.TaskID, value.InputFingerprint, execution); !errors.Is(err, ErrInvalid) {
				t.Fatalf("changed execution resumed: %v", err)
			}
		})
	}
}

// TestHistoricalExecutionIdentitiesAreNotRepresentable 钉住断代边界:旧直连/云端
// 执行身份与旧 wire 字段一律不可表达,历史目录不得被静默升级或迁移。
func TestHistoricalExecutionIdentitiesAreNotRepresentable(t *testing.T) {
	for _, execution := range []domain.ModelExecution{"local", "cloud", "center"} {
		for _, route := range []domain.ScoreRoute{"loopback", "highlight_api", "direct", "center"} {
			if execution == domain.ModelExecutionCenter && route == domain.ScoreRouteCenter {
				continue
			}
			t.Run(string(execution)+"/"+string(route), func(t *testing.T) {
				value := validCatalog("historical-task")
				value.Execution.ModelExecution, value.Execution.ScoreRoute = execution, route
				if err := value.Validate(); !errors.Is(err, ErrAmbiguousExecution) {
					t.Fatalf("historical execution accepted: %v", err)
				}
			})
		}
	}
	for _, field := range []string{
		"server_config_ref", "development_config_version", "secret_revision",
		"local_config_version", "local_config_sha256", "local_vision",
	} {
		t.Run("wire/"+field, func(t *testing.T) {
			data, err := json.Marshal(validCatalog("historical-task"))
			if err != nil {
				t.Fatal(err)
			}
			var envelope map[string]json.RawMessage
			if err := json.Unmarshal(data, &envelope); err != nil {
				t.Fatal(err)
			}
			var execution map[string]json.RawMessage
			if err := json.Unmarshal(envelope["execution"], &execution); err != nil {
				t.Fatal(err)
			}
			execution[field] = json.RawMessage(`1`)
			envelope["execution"], err = json.Marshal(execution)
			if err != nil {
				t.Fatal(err)
			}
			data, err = json.Marshal(envelope)
			if err != nil {
				t.Fatal(err)
			}
			store := NewStore(t.TempDir())
			if err := os.WriteFile(store.Path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Load(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("removed wire field %q accepted: %v", field, err)
			}
		})
	}
}

func TestExecutionIdentityContainsNoSecretOrMediaFields(t *testing.T) {
	for _, modelType := range []reflect.Type{reflect.TypeOf(Execution{}), reflect.TypeOf(CenterExecutionIdentity{})} {
		for _, field := range reflect.VisibleFields(modelType) {
			switch field.Name {
			case "APIKey", "ApiKey", "Secret", "SecretKey", "SecretRevision", "ContactSheetPath", "Image", "ImageBase64", "WAVPath", "AudioPath", "BaseURL", "Provider", "Model":
				t.Fatalf("%s contains forbidden secret/media/direct-route field %s", modelType, field.Name)
			}
		}
	}
	data, err := json.Marshal(validCatalog("center-task").Execution)
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(data))
	for _, forbidden := range []string{"api_key", "authorization", "contact_sheet", "data:image", "base64", "wav_path", "plaintext", "base_url", "provider", "secret_revision"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("execution serialized forbidden material %q: %s", forbidden, data)
		}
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

func TestCatalogBytesAreNotMigratedOnLoad(t *testing.T) {
	store := NewStore(t.TempDir())
	value := validCatalog("center-task")
	if err := store.Create(value); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(store.Path)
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
	afterInfo, err := os.Stat(store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Fatalf("catalog was rewritten on load: %s", after)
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
		{name: "bad range", mutate: func(c *Catalog) { c.Selected[0].EndSec = c.Selected[0].StartSec }},
		{name: "empty task", mutate: func(c *Catalog) { c.TaskID = " " }},
		{name: "wrong mode", mutate: func(c *Catalog) { c.TaskMode = "traditional" }},
		{name: "bad fingerprint", mutate: func(c *Catalog) { c.InputFingerprint = "short" }},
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
	for _, body := range []string{`{"schema_version":2} trailing`, `{"schema_version":2,"unknown":true}`, `{"schema_version":2,"api_key":"secret"}`} {
		if err := os.WriteFile(store.Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Load(); err == nil {
			t.Fatalf("corrupt catalog accepted: %s", body)
		}
	}
}
