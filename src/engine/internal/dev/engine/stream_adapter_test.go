package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/highlight/catalog"
	"fengshen-slicer/engine/highlight/domain"
)

type mockSubmitter struct {
	submitted []SourceVersion
	closeErr  error
	submitErr error
	closed    bool
}

func (m *mockSubmitter) Submit(_ context.Context, sv SourceVersion) error {
	if m.closed {
		return ErrSourceQueueClosed
	}
	if m.submitErr != nil {
		return m.submitErr
	}
	m.submitted = append(m.submitted, sv)
	return nil
}

func (m *mockSubmitter) CloseAndWait(context.Context) error {
	m.closed = true
	return m.closeErr
}

func TestStreamOutputAdapterConvertsSelectedToSourceVersion(t *testing.T) {
	mock := &mockSubmitter{}
	adapter := NewStreamOutputAdapter(mock, "/work/dir")
	selected := catalog.Selected{
		Seq: 3, HighlightID: "E001-0003", EpisodeNumber: 1,
		SourcePath: "/videos/E001.mp4", StartSec: 45.5, EndSec: 55.5,
		Title: "测试高光", Score: 0.9, Reason: "测试", Tags: []string{"剧情"},
		RawRelativePath: "highlight_sources/E001_0003.mp4",
		SourceSize:      123, SourceMTimeNS: 456,
		SourceCut: &domain.SourceCutEvidence{Schema: 1, SourceVersion: "123:456"},
	}
	if err := adapter.Submit(context.Background(), selected); err != nil {
		t.Fatal(err)
	}
	if len(mock.submitted) != 1 {
		t.Fatalf("submitted = %d, want 1", len(mock.submitted))
	}
	got := mock.submitted[0]
	if got.SourceCut != selected.SourceCut || got.SourceIdentity != "123:456" {
		t.Fatalf("source evidence not forwarded: %+v", got)
	}
	if got.Seq != 3 || got.HighlightID != "E001-0003" {
		t.Fatalf("identity mismatch: %+v", got)
	}
	wantPath := filepath.Join("/work/dir", filepath.FromSlash("highlight_sources/E001_0003.mp4"))
	if got.Path != wantPath {
		t.Fatalf("path = %q, want %q", got.Path, wantPath)
	}
	if got.Duration != 10.0 || got.SourceStart != 45.5 || got.SourceEnd != 55.5 {
		t.Fatalf("timing mismatch: %+v", got)
	}
	if got.SourcePath != "/videos/E001.mp4" {
		t.Fatalf("source path = %q", got.SourcePath)
	}
	if got.CandidateFallback {
		t.Fatal("normal selection must not be marked as candidate fallback")
	}
}

func TestStreamOutputAdapterForwardsCandidateFallback(t *testing.T) {
	mock := &mockSubmitter{}
	adapter := NewStreamOutputAdapter(mock, "/work/dir")
	selected := catalog.Selected{
		Seq: 1, HighlightID: "E001-0001", EpisodeNumber: 1,
		SourcePath: "/videos/E001.mp4", StartSec: 10, EndSec: 20,
		Title: "保底候选", Score: 0, Reason: "每集保底", Tags: []string{"保底"},
		RawRelativePath: "highlight_sources/E001_0001.mp4",
		SourceSize:      123, SourceMTimeNS: 456,
		CandidateFallback: true,
	}
	if err := adapter.Submit(context.Background(), selected); err != nil {
		t.Fatal(err)
	}
	got := mock.submitted[0]
	if !got.CandidateFallback || got.SourceCut != nil {
		t.Fatalf("fallback marker/evidence not forwarded: %+v", got)
	}
}

func TestStreamOutputAdapterCloseAndWaitDelegates(t *testing.T) {
	mock := &mockSubmitter{closeErr: errors.New("close failed")}
	adapter := NewStreamOutputAdapter(mock, "/work")
	err := adapter.CloseAndWait(context.Background())
	if err == nil || err.Error() != "close failed" {
		t.Fatalf("CloseAndWait error = %v", err)
	}
	if !mock.closed {
		t.Fatal("CloseAndWait did not delegate")
	}
}

func TestStreamOutputAdapterSubmitAfterClose(t *testing.T) {
	mock := &mockSubmitter{}
	adapter := NewStreamOutputAdapter(mock, "/work")
	if err := adapter.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	err := adapter.Submit(context.Background(), catalog.Selected{
		Seq: 1, HighlightID: "E001-0001", EpisodeNumber: 1,
		SourcePath: "/v.mp4", StartSec: 0, EndSec: 10,
		Title: "t", Score: 0.5, Reason: "r", Tags: []string{"x"},
		RawRelativePath: "highlight_sources/E001_0001.mp4",
	})
	if !errors.Is(err, ErrSourceQueueClosed) {
		t.Fatalf("submit after close = %v, want ErrSourceQueueClosed", err)
	}
}
