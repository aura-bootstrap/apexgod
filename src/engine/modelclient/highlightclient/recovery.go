package highlightclient

import (
	"context"
	"errors"
	"sync"

	"fengshen-slicer/engine/highlight/audio"
	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/scoring"
	"fengshen-slicer/engine/highlight/transcript"
)

// Recoverable resolves every operation against the current same-binding session.
// Replacing a session never changes the frozen execution identity.
type Recoverable struct {
	mu     sync.RWMutex
	client *Client
}

func NewRecoverable(client *Client) *Recoverable {
	return &Recoverable{client: client}
}

func (r *Recoverable) current() *Client {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.client
}

func (r *Recoverable) Replace(next *Client) error {
	if next == nil {
		return errors.New("center_session_invalid")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil || !sameExecutionBindings(r.client, next) {
		return errors.New("center_binding_stale")
	}
	r.client = next
	return nil
}

func sameExecutionBindings(a, b *Client) bool {
	if a == nil || b == nil || len(a.bindings) != len(b.bindings) {
		return false
	}
	for key, binding := range a.bindings {
		if b.bindings[key] != binding {
			return false
		}
	}
	return true
}

type recoverableScorer struct {
	holder *Recoverable
	scene  string
}

func (s recoverableScorer) ScoreEvents(ctx context.Context, input scoring.CandidateInput) ([]*scoring.RawEvent, error) {
	client := s.holder.current()
	if client == nil {
		return nil, errors.New("center_session_invalid")
	}
	return client.Scorer(s.scene).ScoreEvents(ctx, input)
}

func (r *Recoverable) Scorer(scene string) scoring.Scorer {
	return recoverableScorer{holder: r, scene: scene}
}

type recoverableBatch struct {
	holder *Recoverable
	vad    bool
}

func (b recoverableBatch) backend() (*BatchTranscriber, error) {
	client := b.holder.current()
	if client == nil {
		return nil, errors.New("center_session_invalid")
	}
	return client.Transcriber(b.vad), nil
}

func (b recoverableBatch) Identity() string {
	backend, err := b.backend()
	if err != nil {
		return ""
	}
	return backend.Identity()
}

func (b recoverableBatch) Transcribe(ctx context.Context, episode domain.Episode, progress transcript.ProgressFunc) (domain.Transcript, error) {
	backend, err := b.backend()
	if err != nil {
		return domain.Transcript{}, err
	}
	return backend.Transcribe(ctx, episode, progress)
}

func (b recoverableBatch) TranscribeWithAudio(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, progress transcript.ProgressFunc) (domain.Transcript, error) {
	backend, err := b.backend()
	if err != nil {
		return domain.Transcript{}, err
	}
	return backend.TranscribeWithAudio(ctx, episode, prepared, progress)
}

func (r *Recoverable) Transcriber(vad bool) transcript.Transcriber {
	return recoverableBatch{holder: r, vad: vad}
}

type recoverableStream struct {
	holder *Recoverable
	vad    bool
}

func (s recoverableStream) backend() (*StreamingTranscriber, error) {
	client := s.holder.current()
	if client == nil {
		return nil, errors.New("center_session_invalid")
	}
	return client.StreamingTranscriber(s.vad), nil
}

func (s recoverableStream) Identity() string {
	backend, err := s.backend()
	if err != nil {
		return ""
	}
	return backend.Identity()
}

func (s recoverableStream) TranscribeStream(ctx context.Context, episode domain.Episode, prepared audio.PreparedAudio, options transcript.StreamOptions, emit func(transcript.StreamCommit) error) error {
	backend, err := s.backend()
	if err != nil {
		return err
	}
	return backend.TranscribeStream(ctx, episode, prepared, options, emit)
}

func (r *Recoverable) StreamingTranscriber(vad bool) transcript.StreamingTranscriber {
	return recoverableStream{holder: r, vad: vad}
}
