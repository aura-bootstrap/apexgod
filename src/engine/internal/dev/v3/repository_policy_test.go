package v3

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/cardkey"
)

// tightenedPolicy 收紧后的本地生成策略：仅 768P、时长 5..10、仅 9:16、
// 成品仅 original/1080P。默认模板选择（768P/8/9:16/original）恰在范围内。
func tightenedPolicy() cardkey.LocalGenerationConfig {
	policy := cardkey.DefaultLocalGenerationConfig()
	policy.Resolutions = []string{"768P"}
	policy.ResolutionCredits = map[string]int{"768P": 1}
	policy.DurationSeconds = cardkey.V3DurationConfig{Min: 5, Max: 10, Default: 8}
	policy.AllowedRatios = []string{"9:16"}
	policy.AllowedOutputResolutions = []string{"original", "1080P"}
	policy.DefaultOutputResolution = "original"
	return policy
}

func fullRangeInput(id string) TemplateInput {
	input := repositoryInput(id)
	input.Generation = DevelopmentGenerationConfig{
		Resolution: "2K", Credits: 2, DurationSeconds: 30, Ratio: "16:9",
		OutputResolution: "4K", AutoDownload: true,
	}
	return input
}

func TestRepositoryMutationReadsLocalGenerationPolicy(t *testing.T) {
	dir := t.TempDir()
	repository, err := OpenRepository(filepath.Join(dir, "repository.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cardkey.SaveLocalGenerationConfig(dir, tightenedPolicy()); err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Create(repositoryInput("in-policy")); err != nil {
		t.Fatalf("策略内模板被拒: %v", err)
	}
	for name, mutate := range map[string]func(*DevelopmentGenerationConfig){
		"resolution":    func(g *DevelopmentGenerationConfig) { g.Resolution = "1080p" },
		"duration low":  func(g *DevelopmentGenerationConfig) { g.DurationSeconds = 4 },
		"duration high": func(g *DevelopmentGenerationConfig) { g.DurationSeconds = 11 },
		"ratio":         func(g *DevelopmentGenerationConfig) { g.Ratio = "16:9" },
		"output":        func(g *DevelopmentGenerationConfig) { g.OutputResolution = "4K" },
	} {
		t.Run(name, func(t *testing.T) {
			input := repositoryInput("out-" + strings.ReplaceAll(name, " ", "-"))
			mutate(&input.Generation)
			_, err := repository.Create(input)
			if err == nil || !strings.Contains(err.Error(), "policy") && !strings.Contains(err.Error(), "duration_seconds") {
				t.Fatalf("策略外选择未被策略门禁拒绝: %v", err)
			}
			update := input
			update.ID = "in-policy"
			if _, err := repository.Update("in-policy", update); err == nil {
				t.Fatal("策略外选择被更新")
			}
			if _, err := repository.SaveGeneration("in-policy", input.Generation); err == nil {
				t.Fatal("策略外选择被 SaveGeneration 接受")
			}
		})
	}
	// 策略收紧前导出的完整范围模板，Import/Paste 同样被当前策略拦截。
	exported, err := repository.Export("in-policy", 1)
	if err != nil {
		t.Fatal(err)
	}
	var wideExport templateExport
	if err := decodeRepositoryValue(exported, "export", &wideExport, "schema_version", "template", "generation"); err != nil {
		t.Fatal(err)
	}
	wideExport.Template.ID = "wide-imported"
	wideExport.Generation = fullRangeInput("wide").Generation
	wideBytes, err := json.Marshal(wideExport)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Import(wideBytes); err == nil {
		t.Fatal("策略外 Import 被接受")
	}
	if _, err := repository.Paste(wideBytes, "pasted"); err == nil {
		t.Fatal("策略外 Paste 被接受")
	}
}

func TestRepositoryPolicyTighteningKeepsHistoryOpenable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repository.json")
	repository, err := OpenRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Create(fullRangeInput("legacy")); err != nil {
		t.Fatal(err)
	}
	if err := cardkey.SaveLocalGenerationConfig(dir, tightenedPolicy()); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenRepository(path)
	if err != nil {
		t.Fatalf("策略收紧后历史仓库不可打开: %v", err)
	}
	detail, err := reopened.Detail("legacy", 1)
	if err != nil || detail.Generation != fullRangeInput("legacy").Generation {
		t.Fatalf("历史修订被改写: %+v %v", detail, err)
	}
	if _, err := reopened.Snapshot("legacy", 1); err != nil {
		t.Fatalf("历史快照不可读: %v", err)
	}
	if _, err := reopened.Create(fullRangeInput("new-wide")); err == nil {
		t.Fatal("收紧后仍接受策略外新模板")
	}
	edit := fullRangeInput("legacy")
	edit.Name = "改名不改选择"
	if _, err := reopened.Update("legacy", edit); err == nil {
		t.Fatal("收紧后编辑未传导策略")
	}
	if _, err := reopened.Rollback("legacy", 1); err == nil {
		t.Fatal("收紧后回滚旧选择未受策略门禁")
	}
	if _, err := reopened.Create(repositoryInput("new-in-policy")); err != nil {
		t.Fatalf("策略内新模板被拒: %v", err)
	}
}

func TestRepositoryPolicyMissingOrInvalidFallsBackToDefaults(t *testing.T) {
	dir := t.TempDir()
	repository, err := OpenRepository(filepath.Join(dir, "repository.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repository.Create(fullRangeInput("no-policy-file")); err != nil {
		t.Fatalf("缺失策略应回退默认完整范围: %v", err)
	}
	if _, err := os.Stat(cardkey.LocalGenerationConfigPath(dir)); err != nil {
		t.Fatalf("缺失策略应落一份默认值: %v", err)
	}

	broken := t.TempDir()
	if err := os.WriteFile(cardkey.LocalGenerationConfigPath(broken), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	brokenRepo, err := OpenRepository(filepath.Join(broken, "repository.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := brokenRepo.Create(fullRangeInput("invalid-policy-file")); err != nil {
		t.Fatalf("非法策略应回退默认完整范围: %v", err)
	}
}

func TestValidateWithinBoundaries(t *testing.T) {
	policy := tightenedPolicy()
	base := repositoryInput("boundary").Generation
	for _, duration := range []int{5, 10} {
		config := base
		config.DurationSeconds = duration
		if err := config.ValidateWithin(policy); err != nil {
			t.Fatalf("边界时长 %d 被拒: %v", duration, err)
		}
	}
	for _, credits := range []int{1, 1000000} {
		config := base
		config.Credits = credits
		if err := config.ValidateWithin(policy); err != nil {
			t.Fatalf("边界 credit %d 被拒: %v", credits, err)
		}
	}
	for _, credits := range []int{0, 1000001} {
		config := base
		config.Credits = credits
		if err := config.ValidateWithin(policy); err == nil {
			t.Fatalf("越界 credit %d 被接受", credits)
		}
	}
	empty := cardkey.LocalGenerationConfig{}
	if err := base.ValidateWithin(empty); err == nil {
		t.Fatal("空策略清单应拒绝一切选择")
	}
}
