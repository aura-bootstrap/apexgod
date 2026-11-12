package contracts

import (
	"context"
	"errors"
	"strings"
)

type RefineRequest struct {
	JobID             string `json:"job_id"`
	Model             string `json:"model"`
	VisualRequirement string `json:"visual_requirement"`
	DialogueText      string `json:"dialogue_text"`
}

func (r RefineRequest) Validate() error {
	if !ValidIdentifier(r.JobID) || r.Model != DeepSeekModel {
		return errors.New("refinement job or model is invalid")
	}
	if !validNonEmptyText(r.VisualRequirement, maxTemplateTextRunes) ||
		!validNonEmptyText(r.DialogueText, maxTemplateTextRunes) {
		return errors.New("refinement visual and dialogue are required")
	}
	return nil
}

type RefineResult struct {
	RefinedVisual     string `json:"refined_visual"`
	RefinedDialogue   string `json:"refined_dialogue"`
	UpstreamRequestID string `json:"upstream_request_id,omitempty"`
}

func (r RefineResult) Validate() error {
	if !validNonEmptyText(r.RefinedVisual, maxTemplateTextRunes) ||
		!validNonEmptyText(r.RefinedDialogue, maxTemplateTextRunes) {
		return errors.New("refined visual and dialogue are required")
	}
	if len(r.UpstreamRequestID) > 256 || strings.ContainsAny(r.UpstreamRequestID, "\r\n\x00") {
		return errors.New("upstream request id is invalid")
	}
	return nil
}

type TextRefiner interface {
	Refine(context.Context, RefineRequest) (RefineResult, error)
}
