package subtitletext

import (
	"context"
	"fmt"

	"fengshen-slicer/engine/internal/shared/subtitlecue"
)

// Orchestrator fixes the pipeline order: original cleanup -> optional center
// rewrite -> final OpenCC conversion. Dependencies are interfaces, not network
// clients, so disabled options perform zero model/converter calls.
type Orchestrator struct {
	Rewriter  Rewriter
	Converter Converter
}

func (o Orchestrator) Process(ctx context.Context, cues []Cue, rewrite bool, direction Conversion) ([]Cue, error) {
	if ctx == nil {
		return nil, fmt.Errorf("字幕文本处理缺少 context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := direction.Validate(); err != nil {
		return nil, err
	}
	if len(cues) == 0 {
		return nil, subtitlecue.ErrEmpty
	}

	result := append([]Cue(nil), cues...)
	for i := range result {
		original := result[i].SourceText
		if original == "" {
			original = result[i].FinalText
			result[i].SourceText = original
		}
		result[i].FinalText = CleanTranscriptText(original)
		if result[i].FinalText == "" {
			return nil, fmt.Errorf("%w: cue %q 清理后无有效台词", ErrRewriteInvalid, result[i].ID)
		}
	}
	if err := validateRewriteInputOrder(result); err != nil {
		return nil, err
	}

	if rewrite {
		if o.Rewriter == nil {
			return nil, fmt.Errorf("%w: 已启用台词微改但 Rewriter 未配置", ErrRewriteFailed)
		}
		// Do not expose the result slice to an adapter that might retain or
		// accidentally mutate it while constructing its request.
		requestCues := append([]Cue(nil), result...)
		rewritten, err := o.Rewriter.Rewrite(ctx, requestCues)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRewriteFailed, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := ApplyRewrite(result, rewritten); err != nil {
			return nil, err
		}
	}

	converter := o.Converter
	if converter == nil {
		converter = sharedOpenCC
	}
	if err := ConvertWith(result, direction, converter); err != nil {
		return nil, err
	}
	return result, nil
}

// Process is the package-level convenience form using OpenCC and the supplied
// center Rewriter. No fallback to original text occurs when rewriting fails.
func Process(ctx context.Context, cues []Cue, rewrite bool, direction Conversion, rewriter Rewriter) ([]Cue, error) {
	return (Orchestrator{Rewriter: rewriter}).Process(ctx, cues, rewrite, direction)
}
