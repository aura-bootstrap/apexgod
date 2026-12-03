package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aura-bootstrap/fengshen_model_center/internal/componentprotocol"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeprocess"
	"github.com/coder/websocket"
)

type trackedStreamChild struct {
	*fakeChild
	closes atomic.Int32
	waits  atomic.Int32
}

func (c *trackedStreamChild) Wait() error {
	c.waits.Add(1)
	return c.fakeChild.Wait()
}

func (c *trackedStreamChild) Close() error {
	c.closes.Add(1)
	return c.fakeChild.Close()
}

type streamHarness struct {
	server   *Server
	http     *httptest.Server
	url      string
	model    string
	vadModel string
	startErr error
	newChild func() *fakeChild

	mu       sync.Mutex
	children []*trackedStreamChild
	contexts []context.Context
	limits   []Limits
}

func newStreamHarness(t *testing.T) *streamHarness {
	t.Helper()
	h := &streamHarness{model: filepath.Join(t.TempDir(), "asr.bin"), vadModel: filepath.Join(t.TempDir(), "vad.bin")}
	start := func(ctx context.Context, target string, args []string, lim Limits) (Child, error) {
		if h.startErr != nil {
			return nil, h.startErr
		}
		fake := newEchoChild()
		if h.newChild != nil {
			fake = h.newChild()
		}
		child := &trackedStreamChild{fakeChild: fake}
		h.mu.Lock()
		h.children = append(h.children, child)
		h.contexts = append(h.contexts, ctx)
		h.limits = append(h.limits, lim)
		h.mu.Unlock()
		return child, nil
	}
	s, err := New(Config{Mode: ModeWhisperStream, Target: fakeExe(t), WorkRoot: t.TempDir(), StartChild: start})
	if err != nil {
		t.Fatal(err)
	}
	h.server = s
	h.http = httptest.NewServer(s.Handler())
	h.url = "ws" + strings.TrimPrefix(h.http.URL, "http") + "/v1/stream"
	t.Cleanup(func() {
		_ = s.Close()
		h.http.Close()
	})
	return h
}

func (h *streamHarness) snapshot() ([]*trackedStreamChild, []context.Context, []Limits) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*trackedStreamChild(nil), h.children...), append([]context.Context(nil), h.contexts...), append([]Limits(nil), h.limits...)
}

func openStreamEpisode(t *testing.T, ctx context.Context, h *streamHarness, id string, episode int, duration float64, model string, vad bool) (*websocket.Conn, map[string]any) {
	t.Helper()
	if model == "" {
		model = h.model
	}
	c, _, err := websocket.Dial(ctx, h.url, &websocket.DialOptions{HTTPHeader: authHeader()})
	if err != nil {
		t.Fatal(err)
	}
	models := map[string]string{"whisper-asr": model}
	if vad {
		models["whisper-vad"] = h.vadModel
	}
	writeStreamJSON(t, ctx, c, map[string]any{
		"protocol": componentprotocol.StreamWSv1, "type": "start", "request_id": id,
		"episode_number": episode, "duration_sec": duration, "format": "s16le/16000/1",
		"models": models, "vad": vad,
	})
	return c, readStreamJSON(t, ctx, c)
}

func runStreamEpisode(t *testing.T, ctx context.Context, h *streamHarness, id string, episode int, duration float64) {
	t.Helper()
	c, response := openStreamEpisode(t, ctx, h, id, episode, duration, "", false)
	assertStreamResponse(t, response, "ready", id, episode, 0)
	writeStreamJSON(t, ctx, c, map[string]any{
		"protocol": componentprotocol.StreamWSv1, "type": "finalize", "request_id": id,
		"episode_number": episode, "revision": 1, "committed_through_sec": duration,
	})
	assertStreamResponse(t, readStreamJSON(t, ctx, c), "final", id, episode, 1)
	if err := c.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
}

func finishStreamEpisode(t *testing.T, ctx context.Context, c *websocket.Conn, id string, episode int, duration float64) {
	t.Helper()
	writeStreamJSON(t, ctx, c, map[string]any{
		"protocol": componentprotocol.StreamWSv1, "type": "finalize", "request_id": id,
		"episode_number": episode, "revision": 1, "committed_through_sec": duration,
	})
	assertStreamResponse(t, readStreamJSON(t, ctx, c), "final", id, episode, 1)
	if err := c.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
}

func writeStreamJSON(t *testing.T, ctx context.Context, c *websocket.Conn, value map[string]any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatal(err)
	}
}

func readStreamJSON(t *testing.T, ctx context.Context, c *websocket.Conn) map[string]any {
	t.Helper()
	_, raw, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func assertStreamResponse(t *testing.T, response map[string]any, typ, id string, episode int, revision uint64) {
	t.Helper()
	if response["type"] != typ || response["request_id"] != id || response["episode_number"] != float64(episode) || response["revision"] != float64(revision) {
		t.Fatalf("unexpected stream response: %#v", response)
	}
}

func TestStreamWorkerPersistentAcrossWebSockets(t *testing.T) {
	h := newStreamHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runStreamEpisode(t, ctx, h, "persistent-1", 1, 1)
	runStreamEpisode(t, ctx, h, "persistent-2", 2, 1)
	children, contexts, limits := h.snapshot()
	if len(children) != 1 || children[0].closes.Load() != 0 || children[0].waits.Load() != 0 {
		t.Fatalf("normal final must retain child: children=%d closes=%d waits=%d", len(children), children[0].closes.Load(), children[0].waits.Load())
	}
	if !reflect.DeepEqual(limits[0], streamLimits(4)) || limits[0].Buffer != 2<<20 {
		t.Fatalf("unexpected persistent limits: %+v", limits[0])
	}
	if err := contexts[0].Err(); err != nil {
		t.Fatalf("child inherited WebSocket lifetime: %v", err)
	}
	if err := h.server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := contexts[0].Err(); err == nil {
		t.Fatal("Server.Close did not cancel stream process context")
	}
	if children[0].closes.Load() != 1 {
		t.Fatalf("Server.Close calls=%d", children[0].closes.Load())
	}
}

func TestStreamWorkerBoundedReuse(t *testing.T) {
	t.Run("four episodes", func(t *testing.T) {
		h := newStreamHarness(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for episode := 1; episode <= 4; episode++ {
			runStreamEpisode(t, ctx, h, fmt.Sprintf("count-%d", episode), episode, 1)
		}
		c, response := openStreamEpisode(t, ctx, h, "count-5", 5, 1, "", false)
		defer c.Close(websocket.StatusNormalClosure, "")
		if response["error_code"] != "component_busy" {
			t.Fatalf("fifth episode response: %#v", response)
		}
		children, _, _ := h.snapshot()
		if len(children) != 1 || children[0].closes.Load() != 1 || children[0].waits.Load() != 0 {
			t.Fatalf("exhausted worker was not poisoned: %#v", response)
		}
		runStreamEpisode(t, ctx, h, "count-6", 6, 1)
		children, _, _ = h.snapshot()
		if len(children) != 2 {
			t.Fatalf("replacement worker count=%d", len(children))
		}
	})

	t.Run("declared duration", func(t *testing.T) {
		h := newStreamHarness(t)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for episode, duration := range []float64{1, 1, 2} {
			runStreamEpisode(t, ctx, h, fmt.Sprintf("duration-%d", episode+1), episode+1, duration)
		}
		c, response := openStreamEpisode(t, ctx, h, "duration-4", 4, .5, "", false)
		defer c.Close(websocket.StatusNormalClosure, "")
		if response["error_code"] != "component_busy" {
			t.Fatalf("duration overflow response: %#v", response)
		}
		children, _, _ := h.snapshot()
		if len(children) != 1 || children[0].closes.Load() != 1 {
			t.Fatalf("duration exhausted worker close=%d", children[0].closes.Load())
		}
	})
}

func TestStreamWorkerRejectsDifferentModelIdentity(t *testing.T) {
	for _, test := range []struct {
		name  string
		model bool
		vad   bool
	}{{"model path", true, false}, {"VAD binding", false, true}} {
		t.Run(test.name, func(t *testing.T) {
			h := newStreamHarness(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			runStreamEpisode(t, ctx, h, "identity-1", 1, 1)
			model := ""
			if test.model {
				model = filepath.Join(t.TempDir(), "other.bin")
			}
			c, response := openStreamEpisode(t, ctx, h, "identity-2", 2, 1, model, test.vad)
			_ = c.Close(websocket.StatusNormalClosure, "")
			if response["error_code"] != "component_request" {
				t.Fatalf("identity response: %#v", response)
			}
			runStreamEpisode(t, ctx, h, "identity-3", 3, 1)
			children, _, _ := h.snapshot()
			if len(children) != 1 || children[0].closes.Load() != 0 {
				t.Fatalf("identity rejection disturbed idle worker")
			}
		})
	}
}

func TestStreamWorkerConcurrentWebSocketCannotWrite(t *testing.T) {
	h := newStreamHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, response := openStreamEpisode(t, ctx, h, "concurrent-1", 1, 1, "", false)
	assertStreamResponse(t, response, "ready", "concurrent-1", 1, 0)
	second, response := openStreamEpisode(t, ctx, h, "concurrent-2", 2, 1, "", false)
	_ = second.Close(websocket.StatusNormalClosure, "")
	if response["error_code"] != "component_busy" {
		t.Fatalf("concurrent response: %#v", response)
	}
	finishStreamEpisode(t, ctx, first, "concurrent-1", 1, 1)
	runStreamEpisode(t, ctx, h, "concurrent-3", 3, 1)
	children, _, _ := h.snapshot()
	if len(children) != 1 || children[0].closes.Load() != 0 {
		t.Fatalf("concurrent rejection poisoned active worker")
	}
}

func TestStreamWorkerDisconnectPoisonsChild(t *testing.T) {
	h := newStreamHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, response := openStreamEpisode(t, ctx, h, "disconnect-1", 1, 1, "", false)
	assertStreamResponse(t, response, "ready", "disconnect-1", 1, 0)
	if err := c.Close(websocket.StatusNormalClosure, ""); err != nil {
		t.Fatal(err)
	}
	runStreamEpisode(t, ctx, h, "disconnect-2", 2, 1)
	children, _, _ := h.snapshot()
	if len(children) != 2 || children[0].closes.Load() != 1 {
		t.Fatalf("disconnect did not poison child: children=%d", len(children))
	}
}

func TestStreamWorkerStartFailureHasDistinctCode(t *testing.T) {
	h := newStreamHarness(t)
	h.startErr = errors.New("private native launch detail")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, response := openStreamEpisode(t, ctx, h, "start-failed", 1, 1, "", false)
	_ = c.Close(websocket.StatusNormalClosure, "")
	if response["error_code"] != "component_start_failed" {
		t.Fatalf("start failure response: %#v", response)
	}
	if raw, _ := json.Marshal(response); strings.Contains(string(raw), "private native launch detail") {
		t.Fatalf("start failure leaked private detail: %s", raw)
	}
}

func TestStreamWorkerExitFailureReturnsBoundedExitCode(t *testing.T) {
	h := newStreamHarness(t)
	h.newChild = func() *fakeChild {
		return &fakeChild{wait: func() error { return &runtimeprocess.ExitError{Code: 3221225477} }}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, response := openStreamEpisode(t, ctx, h, "exit-failed", 1, 1, "", false)
	_ = c.Close(websocket.StatusNormalClosure, "")
	if response["error_code"] != "component_failed" || response["exit_code"] != float64(3221225477) {
		t.Fatalf("exit failure response: %#v", response)
	}
	children, _, _ := h.snapshot()
	deadline := time.Now().Add(time.Second)
	for len(children) == 1 && children[0].closes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(children) != 1 || children[0].waits.Load() != 1 || children[0].closes.Load() != 1 {
		t.Fatalf("failed child must be waited and closed: children=%d waits=%v closes=%v", len(children), children[0].waits.Load(), children[0].closes.Load())
	}
}

func TestStreamWorkerExitWaitIsBounded(t *testing.T) {
	h := newStreamHarness(t)
	releaseWait := make(chan struct{})
	var closeOnce sync.Once
	h.newChild = func() *fakeChild {
		return &fakeChild{
			wait:  func() error { <-releaseWait; return &runtimeprocess.ExitError{Code: 3221225477} },
			close: func() error { closeOnce.Do(func() { close(releaseWait) }); return nil },
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, response := openStreamEpisode(t, ctx, h, "wait-timeout", 1, 1, "", false)
	_ = c.Close(websocket.StatusNormalClosure, "")
	if response["error_code"] != "component_failed" || response["exit_code"] != nil {
		t.Fatalf("unbounded or late exit detail crossed response: %#v", response)
	}
	children, _, _ := h.snapshot()
	if len(children) != 1 || children[0].waits.Load() != 1 {
		t.Fatalf("bounded wait was not attempted: %+v", children)
	}
}
