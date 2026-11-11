package userapp

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	integration "fengshen-slicer/engine/modelclient"
)

type centerSessionFake struct {
	open   func(context.Context, string, []string, []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error)
	opens  atomic.Int32
	lastID string
	lastCa []string
	lastRe []integration.ExecutionBindingRef
}

func (f *centerSessionFake) OpenRuntimeSession(ctx context.Context, task string, capabilities []string, refs []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error) {
	f.opens.Add(1)
	f.lastID, f.lastCa, f.lastRe = task, capabilities, refs
	if f.open != nil {
		return f.open(ctx, task, capabilities, refs)
	}
	return new(integration.RuntimeSessionHandle), nil
}

func newCenterSessionFake() *centerSessionFake { return &centerSessionFake{} }

func centerSessionAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for value")
		var zero T
		return zero
	}
}

func centerSessionBindings() []integration.ExecutionBindingRef {
	return []integration.ExecutionBindingRef{
		{Scene: "highlight.transcribe", Revision: 1, SHA256: strings.Repeat("a", 64)},
		{Scene: "highlight.score", Revision: 2, SHA256: strings.Repeat("b", 64)},
	}
}

func TestCenterTaskSessionDerivesScopeFromBindings(t *testing.T) {
	fake := &centerSessionFake{}
	ran := false
	if err := withCenterTaskSession(context.Background(), fake, "task-1", centerSessionBindings(), func(_ context.Context, session *integration.RuntimeSessionHandle) error {
		ran = true
		if session == nil {
			t.Fatal("nil session")
		}
		return nil
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ran || fake.opens.Load() != 1 {
		t.Fatalf("ran=%v opens=%d", ran, fake.opens.Load())
	}
	if fake.lastID != "task-1" {
		t.Fatalf("task=%q", fake.lastID)
	}
	want := []string{"highlight.transcribe", "highlight.score"}
	if strings.Join(fake.lastCa, ",") != strings.Join(want, ",") {
		t.Fatalf("capabilities=%v", fake.lastCa)
	}
	if len(fake.lastRe) != 2 {
		t.Fatalf("bindings=%d", len(fake.lastRe))
	}
}

func TestCenterTaskSessionRejectsInvalidScope(t *testing.T) {
	valid := centerSessionBindings()
	run := func(context.Context, *integration.RuntimeSessionHandle) error { return nil }
	dup := append([]integration.ExecutionBindingRef(nil), valid...)
	dup[1].Scene = dup[0].Scene
	bad := centerSessionBindings()
	bad[0].SHA256 = "nothex"
	cases := []struct {
		name     string
		host     centerTaskSessionHost
		ctx      context.Context
		task     string
		bindings []integration.ExecutionBindingRef
		body     func(context.Context, *integration.RuntimeSessionHandle) error
	}{
		{name: "nil host", host: nil, ctx: context.Background(), task: "t", bindings: valid, body: run},
		{name: "nil ctx", host: &centerSessionFake{}, ctx: nil, task: "t", bindings: valid, body: run},
		{name: "nil run", host: &centerSessionFake{}, ctx: context.Background(), task: "t", bindings: valid, body: nil},
		{name: "empty task", host: &centerSessionFake{}, ctx: context.Background(), task: "", bindings: valid, body: run},
		{name: "long task", host: &centerSessionFake{}, ctx: context.Background(), task: strings.Repeat("a", 129), bindings: valid, body: run},
		{name: "bad task char", host: &centerSessionFake{}, ctx: context.Background(), task: "task 1", bindings: valid, body: run},
		{name: "no bindings", host: &centerSessionFake{}, ctx: context.Background(), task: "t", bindings: nil, body: run},
		{name: "duplicate scene", host: &centerSessionFake{}, ctx: context.Background(), task: "t", bindings: dup, body: run},
		{name: "invalid ref", host: &centerSessionFake{}, ctx: context.Background(), task: "t", bindings: bad, body: run},
	}
	for _, tc := range cases {
		err := withCenterTaskSession(tc.ctx, tc.host, tc.task, tc.bindings, tc.body)
		if err == nil || !strings.Contains(err.Error(), "center_session_scope_invalid") {
			t.Fatalf("%s: err=%v", tc.name, err)
		}
	}
}

func TestCenterTaskSessionPropagatesOpenFailure(t *testing.T) {
	fake := &centerSessionFake{open: func(context.Context, string, []string, []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error) {
		return nil, errors.New("center_unavailable")
	}}
	err := withCenterTaskSession(context.Background(), fake, "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		t.Fatal("run must not be called when open fails")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "center_session_open_failed") {
		t.Fatalf("err=%v", err)
	}
}

func TestCenterTaskSessionRejectsNilHandleAndHonoursCancellation(t *testing.T) {
	nilHandle := &centerSessionFake{open: func(context.Context, string, []string, []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error) {
		return nil, nil
	}}
	if err := withCenterTaskSession(context.Background(), nilHandle, "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		return nil
	}); err == nil || !strings.Contains(err.Error(), "center_session_invalid") {
		t.Fatalf("err=%v", err)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := withCenterTaskSession(cancelled, &centerSessionFake{}, "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		t.Fatal("run must not be called on a cancelled context")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}

func TestCenterTaskSessionReturnsRunError(t *testing.T) {
	sentinel := errors.New("boom")
	err := withCenterTaskSession(context.Background(), &centerSessionFake{}, "task-1", centerSessionBindings(), func(context.Context, *integration.RuntimeSessionHandle) error {
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err=%v", err)
	}
}