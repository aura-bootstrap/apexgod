package runtimeassets

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestReleaseInputFreesCapacityAndGuardsOwnership(t *testing.T) {
	s, e := newWithLimits(t.TempDir(), limits{wav: 4096, image: 4096, json: 4096, video: 4096, total: 4096, items: 2})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	b := wav()
	up := func() Asset {
		t.Helper()
		a, e := s.Upload(ctx, "task", "session", WAV, int64(len(b)), bytes.NewReader(b))
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	a, c := up(), up()
	if _, e = s.Upload(ctx, "task", "session", WAV, int64(len(b)), bytes.NewReader(b)); !errors.Is(e, ErrFull) {
		t.Fatalf("expected full, got %v", e)
	}
	for _, bad := range [][3]string{{"other", "session", a.ID()}, {"task", "other", a.ID()}, {"task", "session", "missing"}} {
		if e = s.ReleaseInput(bad[0], bad[1], bad[2]); !errors.Is(e, ErrForbidden) {
			t.Fatalf("release %v: %v", bad, e)
		}
	}
	if _, e = s.Upload(ctx, "task", "session", WAV, int64(len(b)), bytes.NewReader(b)); !errors.Is(e, ErrFull) {
		t.Fatalf("foreign release freed capacity: %v", e)
	}
	if e = s.ReleaseInput("task", "session", a.ID()); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Open(ctx, "task", a.ID()); e == nil {
		t.Fatal("released input still openable")
	}
	d := up()
	if e = s.ReleaseInput("task", "session", c.ID()); e != nil {
		t.Fatal(e)
	}
	r, e := s.CreateResult(ctx, "task", "session", WAV, int64(len(b)))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Write(b); e != nil {
		t.Fatal(e)
	}
	out, e := s.PublishResult(ctx, "task", r)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.ReleaseInput("task", "session", out.ID()); !errors.Is(e, ErrForbidden) {
		t.Fatalf("released output: %v", e)
	}
	if e = s.ReleaseInput("task", "session", d.ID()); e != nil {
		t.Fatal(e)
	}
	f, _, e := s.Download(ctx, "task", out.ID())
	if e != nil {
		t.Fatalf("output lost after input release: %v", e)
	}
	f.Close()
}
