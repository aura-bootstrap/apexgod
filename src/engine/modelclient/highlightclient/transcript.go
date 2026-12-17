package highlightclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/transcript"
	integration "fengshen-slicer/engine/modelclient"
)

// BatchTranscriber also exposes Identity for the existing transcript cache.
type BatchTranscriber struct {
	client *Client
	vad    bool
}
type StreamingTranscriber struct {
	client *Client
	vad    bool
}

var _ transcript.Transcriber = (*BatchTranscriber)(nil)
var _ transcript.PreparedAudioTranscriber = (*BatchTranscriber)(nil)
var _ transcript.StreamingTranscriber = (*StreamingTranscriber)(nil)

func (c *Client) Transcriber(vad bool) *BatchTranscriber { return &BatchTranscriber{c, vad} }
func (c *Client) StreamingTranscriber(vad bool) *StreamingTranscriber {
	return &StreamingTranscriber{c, vad}
}
func identity(c *Client, component string, vad bool) string {
	b, e := c.binding("highlight.transcribe", component)
	if e != nil {
		return ""
	}
	raw, _ := json.Marshal(struct {
		Binding Binding
		VAD     bool
	}{b, vad})
	sum := sha256.Sum256(raw)
	return "model-center:" + component + ":" + hex.EncodeToString(sum[:])
}
func (t *BatchTranscriber) Identity() string     { return identity(t.client, "whisper-batch", t.vad) }
func (t *StreamingTranscriber) Identity() string { return identity(t.client, "whisper-stream", t.vad) }
func (t *BatchTranscriber) Transcribe(ctx context.Context, _ domain.Episode, _ transcript.ProgressFunc) (domain.Transcript, error) {
	if e := ctx.Err(); e != nil {
		return domain.Transcript{}, e
	}
	return domain.Transcript{}, ErrPreparedAudioRequired
}
func (t *BatchTranscriber) TranscribeWithAudio(ctx context.Context, ep domain.Episode, p audio.PreparedAudio, progress transcript.ProgressFunc) (domain.Transcript, error) {
	b, e := t.client.binding("highlight.transcribe", "whisper-batch")
	if e != nil {
		return domain.Transcript{}, e
	}
	id, e := requestID()
	if e != nil {
		return domain.Transcript{}, e
	}
	a, e := t.client.uploadPrepared(ctx, ep, p)
	if e != nil {
		return domain.Transcript{}, e
	}
	body := integration.RuntimeBody{Component: b.Component, Transcribe: &integration.RuntimeTranscribeInput{AssetID: a.ID, VAD: t.vad, EpisodeNumber: ep.EpisodeNumber}}
	result, e := t.client.run(ctx, b, id, body, func(v integration.RuntimeEvent) (bool, error) {
		if v.Commit != nil {
			return false, errResult
		}
		if progress != nil && v.Progress != nil {
			percent := 0
			if v.Progress.Total > 0 {
				percent = int(float64(v.Progress.Completed) / float64(v.Progress.Total) * 100)
			}
			progress(v.Progress.Stage, percent)
		}
		return false, nil
	}, func(r integration.RuntimeResult) error {
		if r.Stream != nil || r.Events != nil || r.Media != nil || r.Face != "" || len(r.Items) == 0 || !validItems(r.Items, 0, audioDuration(p)) {
			return errResult
		}
		items, e := mapItems(r.Items)
		if e != nil || (domain.Transcript{Source: t.Identity(), Items: items}).Validate() != nil {
			return errResult
		}
		return nil
	})
	if e != nil {
		return domain.Transcript{}, e
	}
	duration := audioDuration(p)
	if result.Stream != nil || result.Events != nil || result.Media != nil || result.Face != "" || len(result.Items) == 0 || !validItems(result.Items, 0, duration) {
		return domain.Transcript{}, errResult
	}
	items, e := mapItems(result.Items)
	if e != nil {
		return domain.Transcript{}, e
	}
	out := domain.Transcript{Source: t.Identity(), Items: items}
	if out.Source == "" || out.Validate() != nil {
		return domain.Transcript{}, errResult
	}
	return out, nil
}

// TranscribeSubtitleCues reuses the established batch upload, job, receipt and
// timestamp validation path, then performs only the final-cue DTO adaptation.
func (t *BatchTranscriber) TranscribeSubtitleCues(ctx context.Context, ep domain.Episode, p audio.PreparedAudio, progress transcript.ProgressFunc) ([]integration.SubtitleCue, error) {
	transcribed, err := t.TranscribeWithAudio(ctx, ep, p, progress)
	if err != nil {
		return nil, err
	}
	items := make([]integration.RuntimeTranscriptItem, len(transcribed.Items))
	for i, item := range transcribed.Items {
		items[i] = integration.RuntimeTranscriptItem{StartSec: item.StartSec, EndSec: item.EndSec, Text: item.Text, Probability: item.Probability}
		for _, word := range item.Words {
			items[i].Words = append(items[i].Words, integration.RuntimeTranscriptWord{StartSec: word.StartSec, EndSec: word.EndSec, Text: word.Text, Probability: word.Probability})
		}
	}
	return integration.SubtitleCuesFromTranscript(items, audioDuration(p))
}

func audioDuration(p audio.PreparedAudio) float64 {
	d := p.DurationSec
	if p.MediaDurationSec > 0 && p.MediaDurationSec < d {
		d = p.MediaDurationSec
	}
	return d
}
func mapItems(items []integration.RuntimeTranscriptItem) ([]domain.TranscriptItem, error) {
	raw, e := json.Marshal(items)
	if e != nil {
		return nil, errResult
	}
	var out []domain.TranscriptItem
	if json.Unmarshal(raw, &out) != nil {
		return nil, errResult
	}
	return out, nil
}
func validItems(items []integration.RuntimeTranscriptItem, start, end float64) bool {
	if len(items) > 16384 {
		return false
	}
	last := start
	for _, i := range items {
		if !domain.ValidRange(i.StartSec, i.EndSec) || i.StartSec < last || i.EndSec > end || strings.TrimSpace(i.Text) == "" || !validProbability(i.Probability) {
			return false
		}
		last = i.EndSec
		wordEnd := i.StartSec
		for _, w := range i.Words {
			if !domain.ValidRange(w.StartSec, w.EndSec) || w.StartSec < wordEnd || w.EndSec > i.EndSec || strings.TrimSpace(w.Text) == "" || !validProbability(w.Probability) {
				return false
			}
			wordEnd = w.EndSec
		}
	}
	return true
}
func validProbability(p *float64) bool { return p == nil || domain.Finite(*p) && *p >= 0 && *p <= 1 }

type streamUploadError struct{ err error }

func (e *streamUploadError) Error() string { return e.err.Error() }
func (e *streamUploadError) Unwrap() error { return e.err }

// TranscribeStream normalizes legacy zero options before freezing typed options.
// Zero tolerance and finalize delay in otherwise populated options remain explicit.
func (t *StreamingTranscriber) TranscribeStream(ctx context.Context, ep domain.Episode, p audio.PreparedAudio, options transcript.StreamOptions, emit func(transcript.StreamCommit) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if options == (transcript.StreamOptions{}) {
		options = transcript.DefaultStreamOptions()
	}
	options = options.WithDefaults()
	if options.Validate() != nil {
		return errInput
	}
	if emit == nil {
		return errInput
	}
	b, e := t.client.binding("highlight.transcribe", "whisper-stream")
	if e != nil {
		return e
	}
	id, e := requestID()
	if e != nil {
		return e
	}
	a, e := t.client.uploadPrepared(ctx, ep, p)
	if e != nil {
		return &streamUploadError{err: e}
	}
	frozenOptions := integration.RuntimeStreamOptions(options)
	body := integration.RuntimeBody{Component: b.Component, Transcribe: &integration.RuntimeTranscribeInput{AssetID: a.ID, Stream: true, VAD: t.vad, EpisodeNumber: ep.EpisodeNumber, Options: &frozenOptions}}
	var last *integration.RuntimeStreamCommit
	var all []integration.RuntimeTranscriptItem
	var sequence uint64
	matchesCumulative := func(stream *integration.RuntimeStreamCommit) bool {
		if last == nil || !last.Final || stream == nil {
			return false
		}
		cumulative := *last
		cumulative.Items = all
		if len(all) == 0 && len(stream.Items) == 0 {
			cumulative.Items = stream.Items
		}
		return reflect.DeepEqual(&cumulative, stream)
	}
	result, e := t.client.run(ctx, b, id, body, func(v integration.RuntimeEvent) (bool, error) {
		if sequence == ^uint64(0) || v.Sequence != sequence+1 {
			return false, errResult
		}
		sequence = v.Sequence
		if v.Commit == nil {
			return false, nil
		}
		commit := v.Commit
		if commit.EpisodeNumber != ep.EpisodeNumber || commit.Revision == 0 || !domain.Finite(commit.CommittedThroughSec) || commit.CommittedThroughSec < 0 || commit.CommittedThroughSec > p.DurationSec || !validItems(commit.Items, 0, commit.CommittedThroughSec) {
			return false, errResult
		}
		if last != nil && (last.Final || commit.Revision <= last.Revision || commit.CommittedThroughSec < last.CommittedThroughSec || !validItems(commit.Items, last.CommittedThroughSec, commit.CommittedThroughSec)) {
			return false, errResult
		}
		if commit.Final && math.Abs(commit.CommittedThroughSec-p.DurationSec) > 1e-9 {
			return false, errResult
		}
		raw, e := json.Marshal(commit)
		if e != nil {
			return false, errResult
		}
		var owned integration.RuntimeStreamCommit
		if json.Unmarshal(raw, &owned) != nil {
			return false, errResult
		}
		last = &owned
		all = append(all, owned.Items...)
		if len(all) > 16384 || !validItems(all, 0, p.DurationSec) {
			return false, errResult
		}
		items, e := mapItems(commit.Items)
		if e != nil {
			return false, e
		}
		e = emit(transcript.StreamCommit{EpisodeNumber: commit.EpisodeNumber, Revision: commit.Revision, CommittedThroughSec: commit.CommittedThroughSec, Items: items, Final: commit.Final})
		return e != nil, e
	}, func(r integration.RuntimeResult) error {
		if !matchesCumulative(r.Stream) || r.Items != nil || r.Events != nil || r.Media != nil || r.Face != "" || !validItems(all, 0, p.DurationSec) {
			return errResult
		}
		items, e := mapItems(all)
		if e != nil || (domain.Transcript{Source: t.Identity(), Items: items}).Validate() != nil {
			return errResult
		}
		return nil
	})
	if e != nil {
		return streamingBackendFailure(e)
	}
	// Result.Stream must match the observed final identity and all ordered SSE items.
	// The cumulative result cannot repair an SSE gap. The bound is the WAV length,
	// same as the SSE checks: the untrimmed WAV can outlast the container by a few
	// milliseconds and whisper timestamps quantize to WAV frames, so bounding by
	// the container here would reject items the SSE path already accepted.
	if !matchesCumulative(result.Stream) || result.Items != nil || result.Events != nil || result.Media != nil || result.Face != "" || !validItems(all, 0, p.DurationSec) {
		return transcript.NewStreamFailure("center_result_invalid", errResult)
	}
	if len(all) == 0 {
		return transcript.ErrNoSpeech
	}
	items, e := mapItems(all)
	if e != nil {
		return e
	}
	if (domain.Transcript{Source: t.Identity(), Items: items}).Validate() != nil {
		return errResult
	}
	return nil
}

// streamingBackendFailure preserves stable episode diagnostics and promotes only
// permanent model/binding/component/protocol or lost-session classes to fatal.
func streamingBackendFailure(err error) error {
	if err == nil {
		return nil
	}
	var failure *jobFailure
	if errors.As(err, &failure) {
		code := failure.FailureCode()
		switch code {
		case "center_whisper_window_unstable":
			return errors.Join(transcript.ErrStreamWindowUnstable, transcript.NewStreamFailure(code, err))
		case "center_model_incompatible", "center_binding_stale", "center_component_missing", "center_protocol_unsupported":
			return errors.Join(transcript.ErrStreamingBackendUnavailable, transcript.NewStreamFailure(code, err))
		default:
			return transcript.NewStreamFailure(code, err)
		}
	}
	var httpFailure *integration.RuntimeHTTPError
	if errors.As(err, &httpFailure) {
		code := httpFailure.Code
		switch code {
		case "center_model_incompatible", "center_binding_stale", "center_component_missing", "center_protocol_unsupported",
			"center_session_expired", "center_session_denied", "center_closed":
			return errors.Join(transcript.ErrStreamingBackendUnavailable, transcript.NewStreamFailure(code, err))
		case "center_spool_full":
			return transcript.NewStreamFailure(code, err)
		}
	}
	if errors.Is(err, errResult) {
		return transcript.NewStreamFailure("center_result_invalid", err)
	}
	var submit *streamSubmitError
	if errors.As(err, &submit) {
		return transcript.NewStreamFailure("center_stream_submit_failed", err)
	}
	var upload *streamUploadError
	if errors.As(err, &upload) {
		return transcript.NewStreamFailure("center_stream_upload_failed", err)
	}
	return transcript.NewStreamFailure("center_stream_transport_failed", err)
}
