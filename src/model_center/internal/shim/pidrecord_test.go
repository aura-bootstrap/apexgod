package shim

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/pidland"
)

type fakePIDChild struct{ pid uint32 }

func (c *fakePIDChild) Stdin() io.WriteCloser { return nil }
func (c *fakePIDChild) Stdout() io.Reader     { return strings.NewReader("") }
func (c *fakePIDChild) Stderr() io.Reader     { return strings.NewReader("") }
func (c *fakePIDChild) Wait() error           { return nil }
func (c *fakePIDChild) Close() error          { return nil }
func (c *fakePIDChild) PID() uint32           { return c.pid }

type fakePlainChild struct{}

func (c *fakePlainChild) Stdin() io.WriteCloser { return nil }
func (c *fakePlainChild) Stdout() io.Reader     { return strings.NewReader("") }
func (c *fakePlainChild) Stderr() io.Reader     { return strings.NewReader("") }
func (c *fakePlainChild) Wait() error           { return nil }
func (c *fakePlainChild) Close() error          { return nil }

func TestRecordChildrenRegistersAndClearsComponentPID(t *testing.T) {
	state := t.TempDir()
	reg := pidland.New(state, true, "")
	base := func(ctx context.Context, target string, args []string, lim Limits) (Child, error) {
		return &fakePIDChild{pid: 4242}, nil
	}
	wrapped := recordChildren(base, reg, "llama")
	child, err := wrapped(context.Background(), "x.exe", nil, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state, "component-llama-4242.pid")
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "4242\n" {
		t.Fatalf("component pid not registered: %q %v", raw, err)
	}
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("component pid survived close: %v", err)
	}
}

func TestRecordChildrenSkipsFakeWithoutPID(t *testing.T) {
	state := t.TempDir()
	reg := pidland.New(state, true, "")
	base := func(ctx context.Context, target string, args []string, lim Limits) (Child, error) {
		return &fakePlainChild{}, nil
	}
	wrapped := recordChildren(base, reg, "haar")
	child, err := wrapped(context.Background(), "x.exe", nil, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	entries, err := os.ReadDir(state)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected pid files for PID-less fake: %v", entries)
	}
}
