package contracts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	DeepSeekModel = "deepseek-v4.1-flash"
	MiniMaxModel  = "MiniMax-H3"

	maxTemplateNameRunes = 256
	maxTemplateTextRunes = 16384
)

var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type PortraitVideoInput struct {
	Image           ImageRef `json:"image"`
	TemplateID      string   `json:"template_id"`
	TemplateVersion int64    `json:"template_version"`
	Resolution      string   `json:"resolution"`
	DurationSeconds int      `json:"duration_seconds"`
	Ratio           string   `json:"ratio"`
}

func (i PortraitVideoInput) Validate() error {
	if err := i.Image.Validate(); err != nil {
		return err
	}
	if !ValidIdentifier(i.TemplateID) || i.TemplateVersion <= 0 {
		return errors.New("template identity is invalid")
	}
	return validateVideoOutput(i.Resolution, i.DurationSeconds, i.Ratio)
}

type VideoGenerationInput struct {
	Image           ImageRef    `json:"image"`
	FinalPrompt     FinalPrompt `json:"final_prompt"`
	Resolution      string      `json:"resolution"`
	DurationSeconds int         `json:"duration_seconds"`
	Ratio           string      `json:"ratio"`
}

func (i VideoGenerationInput) Validate() error {
	if err := i.Image.Validate(); err != nil {
		return err
	}
	if err := i.FinalPrompt.Validate(); err != nil {
		return err
	}
	return validateVideoOutput(i.Resolution, i.DurationSeconds, i.Ratio)
}

func validateVideoOutput(resolution string, durationSeconds int, ratio string) error {
	switch resolution {
	case "480p", "768P", "1080p", "2K":
	default:
		return errors.New("resolution must be 480p, 768P, 1080p or 2K")
	}
	if durationSeconds < 4 || durationSeconds > 30 {
		return errors.New("duration_seconds must be from 4 through 30")
	}
	switch ratio {
	case "adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16":
		return nil
	default:
		return errors.New("ratio is not supported by the configured video API")
	}
}

type TextTemplate struct {
	ID                string `json:"id"`
	Version           int64  `json:"version"`
	Name              string `json:"name"`
	VisualRequirement string `json:"visual_requirement"`
	CameraRequirement string `json:"camera_requirement"`
	DialogueText      string `json:"dialogue_text"`
}

func (t TextTemplate) Validate() error {
	if !ValidIdentifier(t.ID) || t.Version <= 0 {
		return errors.New("template id or version is invalid")
	}
	if !validNonEmptyText(t.Name, maxTemplateNameRunes) {
		return errors.New("template name is empty or too long")
	}
	for name, value := range map[string]string{
		"visual_requirement": t.VisualRequirement,
		"camera_requirement": t.CameraRequirement,
		"dialogue_text":      t.DialogueText,
	} {
		if !validNonEmptyText(value, maxTemplateTextRunes) {
			return fmt.Errorf("template %s is empty or too long", name)
		}
	}
	return nil
}

type TemplateSnapshot = TextTemplate

type ImageRef struct {
	ImageID string `json:"image_id"`
	SHA256  string `json:"sha256"`
}

func (i ImageRef) Validate() error {
	if !ValidIdentifier(i.ImageID) || !sha256Pattern.MatchString(i.SHA256) {
		return errors.New("image reference is invalid")
	}
	return nil
}

type FinalPrompt struct {
	RefinedVisual     string `json:"refined_visual"`
	RefinedDialogue   string `json:"refined_dialogue"`
	CameraRequirement string `json:"camera_requirement"`
	Text              string `json:"text"`
}

func ComposeFinalPrompt(visual, dialogue, camera string) (FinalPrompt, error) {
	prompt := FinalPrompt{
		RefinedVisual: visual, RefinedDialogue: dialogue, CameraRequirement: camera,
		Text: "画面需求：\n" + visual + "\n\n人物台词：\n" + dialogue + "\n\n运镜需求：\n" + camera,
	}
	if err := prompt.Validate(); err != nil {
		return FinalPrompt{}, err
	}
	return prompt, nil
}

func (p FinalPrompt) Validate() error {
	if !validNonEmptyText(p.RefinedVisual, maxTemplateTextRunes) ||
		!validNonEmptyText(p.RefinedDialogue, maxTemplateTextRunes) ||
		!validNonEmptyText(p.CameraRequirement, maxTemplateTextRunes) {
		return errors.New("final prompt requires visual, dialogue and camera text")
	}
	expected := "画面需求：\n" + p.RefinedVisual + "\n\n人物台词：\n" + p.RefinedDialogue + "\n\n运镜需求：\n" + p.CameraRequirement
	if p.Text != expected {
		return errors.New("final prompt text does not match its three sections")
	}
	return nil
}

type ProviderExecutionConfig struct {
	URL       string `json:"url"`
	Model     string `json:"model"`
	SecretARN string `json:"secret_arn"`
}

func (c ProviderExecutionConfig) ValidateForModel(model string) error {
	return validateProviderExecution(c, model)
}

type ExecutionSnapshot struct {
	Template TemplateSnapshot        `json:"template"`
	DeepSeek ProviderExecutionConfig `json:"deepseek"`
	MiniMax  ProviderExecutionConfig `json:"minimax"`
}

func (s ExecutionSnapshot) Validate() error {
	if err := s.Template.Validate(); err != nil {
		return err
	}
	if err := validateProviderExecution(s.DeepSeek, DeepSeekModel); err != nil {
		return fmt.Errorf("deepseek execution: %w", err)
	}
	if err := validateProviderExecution(s.MiniMax, MiniMaxModel); err != nil {
		return fmt.Errorf("minimax execution: %w", err)
	}
	return nil
}

func validateProviderExecution(config ProviderExecutionConfig, model string) error {
	endpoint, err := url.Parse(config.URL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return errors.New("provider URL must be an HTTPS endpoint without credentials, query or fragment")
	}
	if config.Model != model {
		return errors.New("provider model is invalid")
	}
	if config.SecretARN == "" || len(config.SecretARN) > 2048 || strings.ContainsAny(config.SecretARN, " \t\r\n") {
		return errors.New("provider secret ARN is invalid")
	}
	return nil
}

type RefinementResult struct {
	TemplateHash      string      `json:"template_hash"`
	Model             string      `json:"model"`
	RefinedVisual     string      `json:"refined_visual"`
	RefinedDialogue   string      `json:"refined_dialogue"`
	FinalPrompt       FinalPrompt `json:"final_prompt"`
	UpstreamRequestID string      `json:"upstream_request_id,omitempty"`
	CreatedAt         time.Time   `json:"created_at"`
}

func NewRefinementResult(template TemplateSnapshot, refined RefineResult, createdAt time.Time) (RefinementResult, error) {
	canonical, err := json.Marshal(template)
	if err != nil {
		return RefinementResult{}, errors.New("template snapshot cannot be canonicalized")
	}
	digest := sha256.Sum256(canonical)
	prompt, err := ComposeFinalPrompt(refined.RefinedVisual, refined.RefinedDialogue, template.CameraRequirement)
	if err != nil {
		return RefinementResult{}, err
	}
	result := RefinementResult{
		TemplateHash: hex.EncodeToString(digest[:]), Model: DeepSeekModel,
		RefinedVisual: refined.RefinedVisual, RefinedDialogue: refined.RefinedDialogue,
		FinalPrompt: prompt, UpstreamRequestID: refined.UpstreamRequestID, CreatedAt: createdAt.UTC(),
	}
	if err := result.ValidateForTemplate(template); err != nil {
		return RefinementResult{}, err
	}
	return result, nil
}

func (r RefinementResult) Validate() error {
	if !sha256Pattern.MatchString(r.TemplateHash) || r.Model != DeepSeekModel || r.CreatedAt.IsZero() {
		return errors.New("refinement identity or timestamp is invalid")
	}
	if !validNonEmptyText(r.RefinedVisual, maxTemplateTextRunes) ||
		!validNonEmptyText(r.RefinedDialogue, maxTemplateTextRunes) {
		return errors.New("refined visual and dialogue are required")
	}
	if r.FinalPrompt.RefinedVisual != r.RefinedVisual || r.FinalPrompt.RefinedDialogue != r.RefinedDialogue {
		return errors.New("final prompt does not match refinement result")
	}
	if len(r.UpstreamRequestID) > 256 || strings.ContainsAny(r.UpstreamRequestID, "\r\n\x00") {
		return errors.New("upstream request id is invalid")
	}
	return r.FinalPrompt.Validate()
}

func (r RefinementResult) ValidateForTemplate(template TemplateSnapshot) error {
	if err := r.Validate(); err != nil {
		return err
	}
	canonical, err := json.Marshal(template)
	if err != nil {
		return errors.New("template snapshot cannot be canonicalized")
	}
	digest := sha256.Sum256(canonical)
	if r.TemplateHash != hex.EncodeToString(digest[:]) {
		return errors.New("refinement template hash does not match the execution snapshot")
	}
	if r.FinalPrompt.CameraRequirement != template.CameraRequirement {
		return errors.New("refinement changed the original camera requirement")
	}
	return nil
}

func validNonEmptyText(value string, maxRunes int) bool {
	return utf8.ValidString(value) && strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= maxRunes
}
