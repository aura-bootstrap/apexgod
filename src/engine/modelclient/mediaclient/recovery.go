package mediaclient

import (
	"context"
	"errors"
	"sync"
)

// RecoverableModels keeps timbre operations on the current same-binding session.
type RecoverableModels struct {
	mu     sync.RWMutex
	client *Client
}

func NewRecoverableModels(client *Client) *RecoverableModels {
	return &RecoverableModels{client: client}
}

func (r *RecoverableModels) current() *Client {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.client
}

func (r *RecoverableModels) Replace(next *Client) error {
	if next == nil {
		return errors.New("center_session_invalid")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client == nil || len(r.client.bindings) != len(next.bindings) {
		return errors.New("center_binding_stale")
	}
	for key, binding := range r.client.bindings {
		if next.bindings[key] != binding {
			return errors.New("center_binding_stale")
		}
	}
	r.client = next
	return nil
}

func (r *RecoverableModels) Separate(ctx context.Context, sourceWAV, vocalsWAV, accompanimentWAV string) (string, error) {
	client := r.current()
	if client == nil {
		return "", errors.New("center_session_invalid")
	}
	return client.Separate(ctx, sourceWAV, vocalsWAV, accompanimentWAV)
}

func (r *RecoverableModels) Convert(ctx context.Context, sourceWAV, referenceWAV, outputWAV string) error {
	client := r.current()
	if client == nil {
		return errors.New("center_session_invalid")
	}
	return client.Convert(ctx, sourceWAV, referenceWAV, outputWAV)
}
