package v3

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/v3engine"
)

var _ v3engine.DevelopmentCatalog = (*Repository)(nil)

func repositoryInput(id string) TemplateInput {
	return TemplateInput{
		ID: id, Name: "本地模板 " + id,
		VisualRequirement: "人物正脸，室内自然光。",
		CameraRequirement: "固定中近景。",
		DialogueText:      "这是一段本地模板台词。",
		Generation:        DefaultDevelopmentGenerationConfig(),
	}
}

func openTestRepository(t *testing.T) (*Repository, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v3", "repository.json")
	repository, err := OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	return repository, path
}

func TestDevelopmentGenerationConfigAcceptsOfficialRanges(t *testing.T) {
	if defaults := DefaultDevelopmentGenerationConfig(); defaults.DurationSeconds != 8 {
		t.Fatalf("default duration = %d, want 8", defaults.DurationSeconds)
	}
	for _, resolution := range []string{"480p", "768P", "1080p", "2K"} {
		config := DefaultDevelopmentGenerationConfig()
		config.Resolution = resolution
		if err := config.Validate(); err != nil {
			t.Errorf("official resolution %q rejected: %v", resolution, err)
		}
	}
	for _, ratio := range []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"} {
		config := DefaultDevelopmentGenerationConfig()
		config.Ratio = ratio
		if err := config.Validate(); err != nil {
			t.Errorf("official ratio %q rejected: %v", ratio, err)
		}
	}
	for _, duration := range []int{4, 30} {
		config := DefaultDevelopmentGenerationConfig()
		config.DurationSeconds = duration
		if err := config.Validate(); err != nil {
			t.Errorf("official duration %d rejected: %v", duration, err)
		}
	}
}

func TestRepositoryCRUDPaginationAndDeleteRetainsHistory(t *testing.T) {
	repository, path := openTestRepository(t)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("opening a missing repository unexpectedly wrote a file")
	}
	first, err := repository.Create(repositoryInput("template-a"))
	if err != nil {
		t.Fatal(err)
	}
	if first.Template.Version != 1 || first.SavedAt.IsZero() {
		t.Fatalf("invalid initial revision: %+v", first)
	}
	if _, err := repository.Create(repositoryInput("template-a")); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("duplicate id was accepted: %v", err)
	}
	for _, id := range []string{"template-b", "template-c"} {
		if _, err := repository.Create(repositoryInput(id)); err != nil {
			t.Fatal(err)
		}
	}
	page, err := repository.Summaries("TEMPLATE-", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 3 || len(page.Templates) != 2 || page.Templates[0].ID != "template-a" || page.Templates[1].ID != "template-b" {
		t.Fatalf("unexpected first summary page: %+v", page)
	}
	page, err = repository.Summaries("", 2, 2)
	if err != nil || len(page.Templates) != 1 || page.Templates[0].ID != "template-c" {
		t.Fatalf("unexpected second summary page: %+v, %v", page, err)
	}
	empty, err := repository.Summaries("", 3, 2)
	if err != nil || empty.Total != 3 || len(empty.Templates) != 0 || empty.Templates == nil {
		t.Fatalf("out-of-range page is not a stable empty page: %+v, %v", empty, err)
	}

	edited := repositoryInput("template-a")
	edited.Name = "第二版"
	edited.VisualRequirement = "更新后的画面要求。"
	second, err := repository.Update("template-a", edited)
	if err != nil {
		t.Fatal(err)
	}
	if second.Template.Version != 2 {
		t.Fatalf("edit did not increment version: %+v", second)
	}
	old, err := repository.Detail("template-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	if old.Template.Name != first.Template.Name || old.Template.VisualRequirement != first.Template.VisualRequirement {
		t.Fatal("editing mutated the first immutable revision")
	}
	generation := second.Generation
	generation.Resolution = "2K"
	generation.Credits = 2
	generation.AutoDownload = false
	third, err := repository.SaveGeneration("template-a", generation)
	if err != nil {
		t.Fatal(err)
	}
	if third.Template.Version != 3 || third.Generation != generation {
		t.Fatalf("generation save did not create a complete revision: %+v", third)
	}
	if err := repository.Delete("template-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Summaries("template-a", 1, 20); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Detail("template-a", 3); err != nil {
		t.Fatalf("delete destroyed historical detail: %v", err)
	}
	if _, err := repository.Create(repositoryInput("template-a")); !errors.Is(err, ErrTemplateExists) {
		t.Fatalf("deleted id was reused despite retained history: %v", err)
	}
	reopened, err := OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Detail("template-a", 1); err != nil {
		t.Fatalf("history did not survive restart: %v", err)
	}
	page, err = reopened.Summaries("", 1, 20)
	if err != nil || page.Total != 2 {
		t.Fatalf("deleted template is still current after restart: %+v, %v", page, err)
	}
}

func TestRepositoryHistoryRollbackDuplicateAndDiffSnapshots(t *testing.T) {
	repository, _ := openTestRepository(t)
	repository.now = func() time.Time { return time.Date(2026, 10, 20, 1, 2, 3, 0, time.UTC) }
	first, err := repository.Create(repositoryInput("history-template"))
	if err != nil {
		t.Fatal(err)
	}
	edited := repositoryInput("history-template")
	edited.Name = "edited"
	edited.Generation.Credits = 3
	if _, err := repository.Update("history-template", edited); err != nil {
		t.Fatal(err)
	}
	generation := edited.Generation
	generation.OutputResolution = "1080P"
	if _, err := repository.SaveGeneration("history-template", generation); err != nil {
		t.Fatal(err)
	}
	history, err := repository.History("history-template")
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 3 || history[0].Version != 3 || history[2].Version != 1 {
		t.Fatalf("history is not newest first: %+v", history)
	}
	before, after, err := repository.DiffSnapshots("history-template", 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, first) || after.Generation.OutputResolution != "1080P" {
		t.Fatalf("diff sides are not complete frozen revisions: before=%+v after=%+v", before, after)
	}
	detailJSON, err := repository.DetailJSON("history-template", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"template"`, `"generation"`, `"visual_requirement"`, `"auto_download"`} {
		if !strings.Contains(string(detailJSON), field) {
			t.Fatalf("history detail JSON lacks %s: %s", field, detailJSON)
		}
	}
	rolledBack, err := repository.Rollback("history-template", 1)
	if err != nil {
		t.Fatal(err)
	}
	if rolledBack.Template.Version != 4 || rolledBack.Template.Name != first.Template.Name || rolledBack.Generation != first.Generation {
		t.Fatalf("rollback did not append the selected content as a new version: %+v", rolledBack)
	}
	history, _ = repository.History("history-template")
	if len(history) != 4 || history[0].Version != 4 {
		t.Fatalf("rollback rewrote rather than appended history: %+v", history)
	}
	stillFirst, _ := repository.Detail("history-template", 1)
	if !reflect.DeepEqual(stillFirst, first) {
		t.Fatal("rollback changed the source revision")
	}
	duplicate, err := repository.DuplicateVersion("history-template", 1, "history-copy")
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.Template.Version != 1 || duplicate.Template.Name != first.Template.Name || duplicate.Generation != first.Generation {
		t.Fatalf("historical duplicate is incorrect: %+v", duplicate)
	}
}

func TestRepositoryExportImportPasteAndStrictGenerationFields(t *testing.T) {
	source, _ := openTestRepository(t)
	created, err := source.Create(repositoryInput("exported-template"))
	if err != nil {
		t.Fatal(err)
	}
	exported, err := source.Export("exported-template", 1)
	if err != nil {
		t.Fatal(err)
	}
	pasted, err := source.Paste(exported, "pasted-template")
	if err != nil {
		t.Fatal(err)
	}
	if pasted.Template.Version != 1 || pasted.Template.ID != "pasted-template" || pasted.Generation != created.Generation {
		t.Fatalf("paste did not create an independent v1 template: %+v", pasted)
	}
	destination, _ := openTestRepository(t)
	imported, err := destination.Import(exported)
	if err != nil {
		t.Fatal(err)
	}
	if imported.Template.ID != "exported-template" || imported.Template.Version != 1 || imported.Template.Name != created.Template.Name {
		t.Fatalf("import did not recreate the exported template: %+v", imported)
	}

	var object map[string]any
	if err := json.Unmarshal(exported, &object); err != nil {
		t.Fatal(err)
	}
	generation := object["generation"].(map[string]any)
	if len(generation) != 6 {
		t.Fatalf("generation export contains unexpected fields: %+v", generation)
	}
	for _, forbidden := range []string{"url", "model", "api_key", "secret_arn"} {
		t.Run("reject "+forbidden, func(t *testing.T) {
			copy := make(map[string]any, len(object))
			for key, value := range object {
				copy[key] = value
			}
			generationCopy := make(map[string]any, len(generation)+1)
			for key, value := range generation {
				generationCopy[key] = value
			}
			generationCopy[forbidden] = "https://provider.example/secret"
			copy["generation"] = generationCopy
			data, _ := json.Marshal(copy)
			if _, err := destination.Import(data); err == nil {
				t.Fatalf("provider field %s was accepted", forbidden)
			}
		})
	}
}

func TestDevelopmentSnapshotIsFrozenAcrossEditDeleteAndCallerMutation(t *testing.T) {
	repository, _ := openTestRepository(t)
	created, err := repository.Create(repositoryInput("snapshot-template"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := repository.Snapshot("snapshot-template", 1)
	if err != nil {
		t.Fatal(err)
	}
	originalJSON := string(before.Config)
	edited := repositoryInput("snapshot-template")
	edited.Name = "new current name"
	edited.DialogueText = "new current dialogue"
	edited.Generation.Resolution = "2K"
	edited.Generation.AutoDownload = false
	if _, err := repository.Update("snapshot-template", edited); err != nil {
		t.Fatal(err)
	}
	if err := repository.Delete("snapshot-template"); err != nil {
		t.Fatal(err)
	}
	after, err := repository.Snapshot("snapshot-template", 1)
	if err != nil {
		t.Fatal(err)
	}
	if after.Template != created.Template || string(after.Config) != originalJSON || !after.AutoDownload {
		t.Fatalf("old generation snapshot changed after edit/delete: before=%+v after=%+v", before, after)
	}
	var frozen DevelopmentGenerationConfig
	if err := json.Unmarshal(after.Config, &frozen); err != nil {
		t.Fatal(err)
	}
	if frozen != created.Generation {
		t.Fatalf("snapshot config is incomplete: %+v", frozen)
	}
	after.Config[0] = '['
	after.Template.Name = "caller mutation"
	again, err := repository.Snapshot("snapshot-template", 1)
	if err != nil {
		t.Fatal(err)
	}
	if string(again.Config) != originalJSON || again.Template.Name != created.Template.Name {
		t.Fatal("caller was able to mutate repository history through a returned snapshot")
	}
}

func TestRepositoryRejectsInvalidConfigAndDoesNotRepairCorruption(t *testing.T) {
	repository, path := openTestRepository(t)
	invalid := repositoryInput("invalid-config")
	invalid.Generation.Credits = 0
	if _, err := repository.Create(invalid); err == nil {
		t.Fatal("invalid generation config was accepted")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("invalid save wrote a repository file")
	}
	valid, err := repository.Create(repositoryInput("valid"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), data...)
	corrupt = append(corrupt, []byte(" {}")...)
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRepository(path); !errors.Is(err, ErrInvalidRepository) {
		t.Fatalf("corrupt repository was silently accepted: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(corrupt) {
		t.Fatal("corrupt repository was repaired or rewritten")
	}
	if _, err := repository.Detail("valid", valid.Template.Version); err != nil {
		t.Fatal("failed external write changed the open repository's in-memory state")
	}
}

func TestRepositoryPersistenceFailureDoesNotExposeUnsavedRevision(t *testing.T) {
	repository, path := openTestRepository(t)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Create(repositoryInput("not-saved")); err == nil {
		t.Fatal("saving over a directory unexpectedly succeeded")
	}
	page, err := repository.Summaries("", 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 0 {
		t.Fatalf("failed persistence exposed an unsaved template: %+v", page)
	}
}
