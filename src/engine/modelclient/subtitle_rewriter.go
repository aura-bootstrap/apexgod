package modelclient

import "context"

// Rewriter adapts final-cue DTOs to RuntimeClient without depending on the
// future subtitlecue/subtitleproc packages. All batches must succeed; source
// text is never substituted for a failed rewrite.
type Rewriter struct {
	Runtime   *RuntimeClient
	Session   *RuntimeSessionHandle
	Binding   ExecutionBindingRef
	Component ExecutionComponentRef
	Record    func(RuntimeSnapshot) error
	Complete  func(RuntimeCompletion) error
	Reject    func(RuntimeSnapshot, string) error
	Progress  func(RuntimeProgress) error
	BatchSize int
}

func (r *Rewriter) Rewrite(ctx context.Context, cues []SubtitleCue) ([]SubtitleCue, error) {
	if r == nil || r.Runtime == nil || r.Session == nil {
		return nil, ErrCenterUnavailable
	}
	if len(cues) == 0 {
		return nil, ErrSubtitleNoSpeech
	}
	origin := cues[0].Origin
	switch origin {
	case SubtitleOriginSidecar, SubtitleOriginHighlightTranscript, SubtitleOriginCenterASR:
	default:
		return nil, ErrSubtitleSourceInvalid
	}
	working, err := normalizeSubtitleCues(cues, origin)
	if err != nil {
		return nil, err
	}
	batchSize := r.BatchSize
	if batchSize == 0 {
		batchSize = 24
	}
	if batchSize < 1 || batchSize > 32 {
		return nil, ErrSubtitleRewriteInvalid
	}
	out := append([]SubtitleCue(nil), working...)
	for start := 0; start < len(working); start += batchSize {
		end := start + batchSize
		if end > len(working) {
			end = len(working)
		}
		wire := make([]RuntimeRewriteCue, end-start)
		for i := start; i < end; i++ {
			wire[i-start] = RuntimeRewriteCue{ID: working[i].ID, Text: working[i].SourceText}
			if i > 0 {
				wire[i-start].ContextBefore = working[i-1].SourceText
			}
			if i+1 < len(working) {
				wire[i-start].ContextAfter = working[i+1].SourceText
			}
		}
		result, err := r.Runtime.RewriteSubtitles(ctx, RewriteInput{
			Session: r.Session, Binding: r.Binding, Component: r.Component, Cues: wire,
			Record: r.Record, Complete: r.Complete, Reject: r.Reject, Progress: r.Progress,
		})
		if err != nil {
			return nil, err
		}
		if len(result.Items) != end-start {
			return nil, ErrSubtitleRewriteInvalid
		}
		for i := start; i < end; i++ {
			item := result.Items[i-start]
			if item.ID != working[i].ID || !runtimeRewriteText(item.Text) {
				return nil, ErrSubtitleRewriteInvalid
			}
			out[i].Text = item.Text
		}
		if r.Progress != nil {
			if err := r.Progress(RuntimeProgress{Stage: "cues", Completed: end, Total: len(working)}); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
