package v3

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/contracts"
)

func TestDefaultConfigAndStrictRoundTrip(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config is invalid: %v", err)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeConfig(data)
	if err != nil {
		t.Fatalf("default config does not round-trip: %v", err)
	}
	if decoded.Fake.SubmitMode != SubmitImmediate || decoded.Fake.ArtifactKind != string(contracts.ArtifactVideo) {
		t.Fatalf("unexpected fake defaults: %+v", decoded.Fake)
	}
	if decoded.Policy().Provider != "fake" || decoded.Policy().MaxSubmitAttempts != 1 || decoded.Policy().MaxArtifacts != 1 {
		t.Fatalf("unsafe provider policy: %+v", decoded.Policy())
	}
}

func TestConfigRejectsUnknownMissingNullAndTrailingValues(t *testing.T) {
	valid, _ := json.Marshal(DefaultConfig())
	var object map[string]any
	_ = json.Unmarshal(valid, &object)
	withEndpoint, _ := json.Marshal(map[string]any{
		"contract_version": 1, "fake": object["fake"], "generation": object["generation"], "render": object["render"],
		"endpoint": "https://generation.example", "token": "secret",
	})
	var missing map[string]any
	_ = json.Unmarshal(valid, &missing)
	delete(missing["render"].(map[string]any), "max_polls")
	missingData, _ := json.Marshal(missing)
	var nullValue map[string]any
	_ = json.Unmarshal(valid, &nullValue)
	nullValue["fake"].(map[string]any)["cancel_mode"] = nil
	nullData, _ := json.Marshal(nullValue)
	var v2 map[string]any
	_ = json.Unmarshal(valid, &v2)
	v2["master"] = map[string]any{"src_dir": `C:\\old`}
	v2Data, _ := json.Marshal(v2)

	cases := map[string][]byte{
		"unknown upstream fields": withEndpoint,
		"missing required field":  missingData,
		"null required field":     nullData,
		"trailing JSON":           append(append([]byte(nil), valid...), []byte(` {}`)...),
		"V2 seven-domain field":   v2Data,
		"non-object":              []byte(`[]`),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeConfig(data); err == nil {
				t.Fatal("strict V3 decoder accepted invalid config")
			}
		})
	}
}

func TestConfigStoreDoesNotRepairCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3", "config.json")
	store := OpenConfigStore(path)
	if _, err := store.Load(); err != nil {
		t.Fatalf("missing independent config should use defaults: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("loading defaults unexpectedly created or modified a file")
	}
	corrupt := []byte(`{"contract_version":1,"token":"do-not-migrate"}`)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("corrupt existing config silently fell back to defaults")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(corrupt) {
		t.Fatal("invalid config was repaired or migrated")
	}
	if err := store.Save(DefaultConfig()); err != nil {
		t.Fatalf("explicit strict save failed: %v", err)
	}
	if _, err := store.Load(); err != nil {
		t.Fatal(err)
	}
}

func TestIndependentDataFilesAndRestartReview(t *testing.T) {
	parent := t.TempDir()
	legacyConfig := filepath.Join(parent, "config.json")
	legacyDB := filepath.Join(parent, "tasks.db")
	legacyWorkspace := filepath.Join(parent, "workspace")
	if err := os.WriteFile(legacyConfig, []byte("legacy-must-not-be-read"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyDB, []byte("legacy-db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(legacyWorkspace, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "v3")
	configPath, jobsPath, artifactsRoot := DataPaths(root)
	if configPath != filepath.Join(root, "config.json") || jobsPath != filepath.Join(root, "jobs.json") || artifactsRoot != filepath.Join(root, "artifacts") {
		t.Fatal("V3 data paths are not independent")
	}
	if err := OpenConfigStore(configPath).Save(DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	store, err := OpenJobStore(jobsPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	job, err := store.Create(CreateJobRequest{Prompt: cfg.Generation.DefaultPrompt}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := store.Create(CreateJobRequest{Prompt: "queued must remain runnable"}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(job.ID, func(job *Job) error {
		job.Status = contracts.JobRunning
		job.SubmissionState = contracts.SubmissionAccepted
		job.ProviderRef = "fake-not-resumed"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenJobStore(jobsPath)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := reopened.Get(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != contracts.JobNeedsReview || recovered.SubmissionState != contracts.SubmissionUnknown {
		t.Fatalf("active job was blindly resumed: %+v", recovered)
	}
	if recovered.ProviderRef != "fake-not-resumed" {
		t.Fatal("review record lost its diagnostic fake reference")
	}
	recoveredQueued, err := reopened.Get(queued.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recoveredQueued.Status != contracts.JobQueued || recoveredQueued.SubmissionState != contracts.SubmissionNone || recoveredQueued.LastError != nil {
		t.Fatalf("unsubmitted queued job was incorrectly moved to review: %+v", recoveredQueued)
	}
	legacyAfter, _ := os.ReadFile(legacyConfig)
	dbAfter, _ := os.ReadFile(legacyDB)
	if string(legacyAfter) != "legacy-must-not-be-read" || string(dbAfter) != "legacy-db" {
		t.Fatal("V2 files were read, repaired or migrated")
	}
	for _, name := range []string{"tasks.db", "workspace"} {
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("V3 created legacy data path %s", name)
		}
	}
	content, _ := os.ReadFile(jobsPath)
	if strings.Contains(string(content), "legacy-must-not-be-read") {
		t.Fatal("V2 data leaked into V3 store")
	}
}

func TestJobSnapshotAndCorruptStoreFailClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	store, err := OpenJobStore(path)
	if err != nil {
		t.Fatal(err)
	}
	original := DefaultConfig()
	job, err := store.Create(CreateJobRequest{Prompt: "snapshot"}, original)
	if err != nil {
		t.Fatal(err)
	}
	changed := original
	changed.Generation.Width = 1280
	if job.Config.Generation.Width == changed.Generation.Width {
		t.Fatal("test setup did not change the snapshot")
	}
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"jobs":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJobStore(path); err == nil {
		t.Fatal("corrupt jobs file was silently repaired")
	}
}
