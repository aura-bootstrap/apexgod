package contracts

import (
	"strings"
	"testing"
	"time"
)

func validPortraitInput() PortraitVideoInput {
	return PortraitVideoInput{
		Image:      ImageRef{ImageID: "image-1", SHA256: strings.Repeat("a", 64)},
		TemplateID: "template-1", TemplateVersion: 3,
		Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
	}
}

func validTemplate() TextTemplate {
	return TextTemplate{
		ID: "template-1", Version: 3, Name: "海边帆船",
		VisualRequirement: "清晨海边的帆船", CameraRequirement: "缓慢推近人物正脸", DialogueText: "今天出航。",
	}
}

func TestPortraitVideoInputRequiresImageTemplateAndSupportedOutput(t *testing.T) {
	if err := validPortraitInput().Validate(); err != nil {
		t.Fatalf("valid portrait input rejected: %v", err)
	}
	for _, resolution := range []string{"480p", "768P", "1080p", "2K"} {
		input := validPortraitInput()
		input.Resolution = resolution
		if err := input.Validate(); err != nil {
			t.Errorf("official resolution %q rejected: %v", resolution, err)
		}
	}
	for _, duration := range []int{4, 30} {
		input := validPortraitInput()
		input.DurationSeconds = duration
		if err := input.Validate(); err != nil {
			t.Errorf("official duration %d rejected: %v", duration, err)
		}
	}
	for _, ratio := range []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"} {
		input := validPortraitInput()
		input.Ratio = ratio
		if err := input.Validate(); err != nil {
			t.Errorf("official ratio %q rejected: %v", ratio, err)
		}
	}
	for _, test := range []struct {
		name   string
		change func(*PortraitVideoInput)
	}{
		{"missing image", func(input *PortraitVideoInput) { input.Image.ImageID = "" }},
		{"uppercase hash", func(input *PortraitVideoInput) { input.Image.SHA256 = strings.Repeat("A", 64) }},
		{"missing template", func(input *PortraitVideoInput) { input.TemplateID = "" }},
		{"template version", func(input *PortraitVideoInput) { input.TemplateVersion = 0 }},
		{"resolution", func(input *PortraitVideoInput) { input.Resolution = "1080P" }},
		{"duration", func(input *PortraitVideoInput) { input.DurationSeconds = 31 }},
		{"ratio", func(input *PortraitVideoInput) { input.Ratio = "2:1" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := validPortraitInput()
			test.change(&input)
			if err := input.Validate(); err == nil {
				t.Fatal("invalid portrait input was accepted")
			}
		})
	}
}

func TestVideoGenerationInputRequiresSameImageAndCompletePrompt(t *testing.T) {
	prompt, err := ComposeFinalPrompt("微调画面", "微调台词", "原始运镜")
	if err != nil {
		t.Fatal(err)
	}
	portrait := validPortraitInput()
	input := VideoGenerationInput{
		Image: portrait.Image, FinalPrompt: prompt, Resolution: portrait.Resolution,
		DurationSeconds: portrait.DurationSeconds, Ratio: portrait.Ratio,
	}
	if err := input.Validate(); err != nil {
		t.Fatalf("valid video generation input rejected: %v", err)
	}
	input.FinalPrompt.RefinedDialogue = "另一段台词"
	if err := input.Validate(); err == nil {
		t.Fatal("inconsistent final prompt was accepted")
	}
	input = VideoGenerationInput{
		FinalPrompt: prompt, Resolution: portrait.Resolution,
		DurationSeconds: portrait.DurationSeconds, Ratio: portrait.Ratio,
	}
	if err := input.Validate(); err == nil {
		t.Fatal("text-only generation input was accepted")
	}
}

func TestTextTemplateRequiresSixBusinessFields(t *testing.T) {
	if err := validTemplate().Validate(); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	for _, test := range []struct {
		name   string
		change func(*TextTemplate)
	}{
		{"id", func(template *TextTemplate) { template.ID = "../template" }},
		{"version", func(template *TextTemplate) { template.Version = 0 }},
		{"name", func(template *TextTemplate) { template.Name = " " }},
		{"visual", func(template *TextTemplate) { template.VisualRequirement = "" }},
		{"camera", func(template *TextTemplate) { template.CameraRequirement = "" }},
		{"dialogue", func(template *TextTemplate) { template.DialogueText = "" }},
		{"text limit", func(template *TextTemplate) { template.DialogueText = strings.Repeat("界", 16385) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			template := validTemplate()
			test.change(&template)
			if err := template.Validate(); err == nil {
				t.Fatal("invalid template was accepted")
			}
		})
	}
}

func TestFinalPromptPreservesRefinedTextAndOriginalCamera(t *testing.T) {
	prompt, err := ComposeFinalPrompt("微调后的画面", "微调后的台词", "原始运镜")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt.Text, "微调后的画面") || !strings.Contains(prompt.Text, "微调后的台词") ||
		!strings.Contains(prompt.Text, "原始运镜") {
		t.Fatalf("final prompt lost a required section: %q", prompt.Text)
	}
	prompt.Text = strings.Replace(prompt.Text, "原始运镜", "改写运镜", 1)
	if err := prompt.Validate(); err == nil {
		t.Fatal("final prompt text inconsistent with camera section was accepted")
	}
	for _, sections := range [][3]string{{"", "台词", "运镜"}, {"画面", "", "运镜"}, {"画面", "台词", ""}} {
		if _, err := ComposeFinalPrompt(sections[0], sections[1], sections[2]); err == nil {
			t.Fatalf("final prompt with a missing section was accepted: %#v", sections)
		}
	}
}

func TestNewRefinementResultBindsTemplateAndOriginalCamera(t *testing.T) {
	template := validTemplate()
	result, err := NewRefinementResult(template, RefineResult{
		RefinedVisual: "微调画面", RefinedDialogue: "微调台词", UpstreamRequestID: "request-1",
	}, time.Date(2026, 10, 28, 1, 2, 3, 0, time.FixedZone("test", 8*60*60)))
	if err != nil {
		t.Fatal(err)
	}
	if err := result.ValidateForTemplate(template); err != nil {
		t.Fatalf("bound refinement rejected: %v", err)
	}
	if result.FinalPrompt.CameraRequirement != template.CameraRequirement || result.CreatedAt.Location() != time.UTC {
		t.Fatalf("refinement lost camera or UTC timestamp: %#v", result)
	}
	other := template
	other.VisualRequirement = "另一模板"
	if err := result.ValidateForTemplate(other); err == nil {
		t.Fatal("refinement was accepted for a different template")
	}
	result.FinalPrompt.CameraRequirement = "改写运镜"
	if err := result.ValidateForTemplate(template); err == nil {
		t.Fatal("refinement with changed camera text was accepted")
	}
}

func TestExecutionSnapshotAndRefinementResultValidateBoundConfiguration(t *testing.T) {
	prompt, err := ComposeFinalPrompt("画面", "台词", "原始运镜")
	if err != nil {
		t.Fatal(err)
	}
	execution := ExecutionSnapshot{
		Template: validTemplate(),
		DeepSeek: ProviderExecutionConfig{URL: "https://deepseek.example/v1/chat/completions", Model: DeepSeekModel, SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:deepseek"},
		MiniMax:  ProviderExecutionConfig{URL: "https://minimax.example", Model: MiniMaxModel, SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax"},
	}
	if err := execution.Validate(); err != nil {
		t.Fatalf("valid execution snapshot rejected: %v", err)
	}
	execution.DeepSeek.Model = MiniMaxModel
	if err := execution.Validate(); err == nil {
		t.Fatal("cross-provider model was accepted")
	}
	refinement := RefinementResult{
		TemplateHash: strings.Repeat("b", 64), Model: DeepSeekModel,
		RefinedVisual: "画面", RefinedDialogue: "台词", FinalPrompt: prompt,
		UpstreamRequestID: "request-1", CreatedAt: time.Now().UTC(),
	}
	if err := refinement.Validate(); err != nil {
		t.Fatalf("valid refinement rejected: %v", err)
	}
	refinement.FinalPrompt.RefinedDialogue = "另一段台词"
	if err := refinement.Validate(); err == nil {
		t.Fatal("refinement inconsistent with final prompt was accepted")
	}
}
