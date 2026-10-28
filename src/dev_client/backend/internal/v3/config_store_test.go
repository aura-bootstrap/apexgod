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
	if decoded.Fake.SubmitMode != SubmitImmediate || decoded.Fake.ImageError != FakeErrorNone || decoded.Fake.RefineError != FakeErrorNone || len(decoded.Templates) != 1 {
		t.Fatalf("unexpected fake defaults: %+v", decoded.Fake)
	}
	if decoded.Policy().Provider != "fake" || decoded.Policy().MaxSubmitAttempts != 1 || decoded.Policy().MaxArtifacts != 1 || !decoded.Policy().AllowsArtifact(contracts.ArtifactVideo) || decoded.Policy().AllowsArtifact(contracts.ArtifactSlicePlan) {
		t.Fatalf("unsafe provider policy: %+v", decoded.Policy())
	}
}

func TestConfigRejectsLegacySecretUnknownMissingNullAndTrailingValues(t *testing.T) {
	valid, _ := json.Marshal(DefaultConfig())
	object := func() map[string]any {
		var value map[string]any
		_ = json.Unmarshal(valid, &value)
		return value
	}
	mutate := func(change func(map[string]any)) []byte {
		value := object()
		change(value)
		data, _ := json.Marshal(value)
		return data
	}
	cases := map[string][]byte{
		"legacy contract": mutate(func(value map[string]any) { value["contract_version"] = 1 }),
		"legacy artifact kind": mutate(func(value map[string]any) {
			value["fake"].(map[string]any)["artifact_kind"] = "slice_plan"
		}),
		"legacy default prompt": mutate(func(value map[string]any) {
			value["generation"].(map[string]any)["default_prompt"] = "old prompt"
		}),
		"legacy material limit": mutate(func(value map[string]any) {
			value["render"].(map[string]any)["max_materials"] = 3
		}),
		"upstream endpoint": mutate(func(value map[string]any) { value["endpoint"] = "https://generation.example" }),
		"upstream token":    mutate(func(value map[string]any) { value["token"] = "secret" }),
		"template secret": mutate(func(value map[string]any) {
			value["templates"].([]any)[0].(map[string]any)["secret_arn"] = "arn:aws:secretsmanager:example"
		}),
		"template URL": mutate(func(value map[string]any) {
			value["templates"].([]any)[0].(map[string]any)["url"] = "https://deepseek.example"
		}),
		"missing required field": mutate(func(value map[string]any) {
			delete(value["render"].(map[string]any), "max_polls")
		}),
		"null required field": mutate(func(value map[string]any) {
			value["fake"].(map[string]any)["cancel_mode"] = nil
		}),
		"trailing JSON": append(append([]byte(nil), valid...), []byte(` {}`)...),
		"V2 seven-domain field": mutate(func(value map[string]any) {
			value["master"] = map[string]any{"src_dir": `C:\\old`}
		}),
		"non-object": []byte(`[]`),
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
	request := validCreateRequest(writeTestImage(t, parent), cfg)
	job, err := store.Create(request, cfg)
	if err != nil {
		t.Fatal(err)
	}
	request.Name = "queued must remain runnable"
	queued, err := store.Create(request, cfg)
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
	for _, forbidden := range []string{"legacy-must-not-be-read", "secret_arn", "upload_url", "required_headers", "real_chain_validated"} {
		if strings.Contains(string(content), forbidden) {
			t.Fatalf("V3 store contains forbidden data %q", forbidden)
		}
	}
	if !strings.Contains(string(content), `"offline_fake": true`) {
		t.Fatal("V3 store does not identify fake-only results")
	}
}

func TestJobSnapshotAndCorruptStoreFailClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	store, err := OpenJobStore(path)
	if err != nil {
		t.Fatal(err)
	}
	original := DefaultConfig()
	job, err := store.Create(validCreateRequest(writeTestImage(t, filepath.Dir(path)), original), original)
	if err != nil {
		t.Fatal(err)
	}
	changed := original
	changed.Generation.Resolution = "2K"
	changed.Templates[0].Name = "changed outside snapshot"
	if job.Config.Generation.Resolution == changed.Generation.Resolution || job.Config.Templates[0].Name == changed.Templates[0].Name {
		t.Fatal("job did not retain an independent immutable snapshot")
	}
	if err := os.WriteFile(path, []byte(`{"schema_version":2,"jobs":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJobStore(path); err == nil {
		t.Fatal("corrupt jobs file was silently repaired")
	}
}

func TestLegacyPromptJobStoreFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.json")
	legacy := []byte(`{"schema_version":1,"jobs":[{"id":"dev-legacy","prompt":"old text generation","materials":[]}]}`)
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJobStore(path); err == nil {
		t.Fatal("legacy Prompt/material job was migrated into the portrait chain")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(legacy) {
		t.Fatal("legacy job store was repaired or rewritten")
	}
}

func TestCreateRequiresDecodableImageAndExactTemplate(t *testing.T) {
	root := t.TempDir()
	store, err := OpenJobStore(filepath.Join(root, "jobs.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	imagePath := writeTestImage(t, root)
	request := validCreateRequest(imagePath, cfg)
	request.TemplateVersion++
	if _, err := store.Create(request, cfg); err == nil {
		t.Fatal("unavailable template id/version was trusted")
	}
	request = validCreateRequest(imagePath, cfg)
	request.ImagePath = filepath.Join(root, "not-image.png")
	if err := os.WriteFile(request.ImagePath, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(request, cfg); err == nil {
		t.Fatal("non-image bytes were accepted")
	}
}
