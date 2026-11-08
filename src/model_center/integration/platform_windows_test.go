//go:build windows

package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/model_center/safefs"
)

// Done is consulted by startupLock's contention select, after a failed real
// lock attempt. Signal that point so cancellation never depends on a sleep.
type startupLockWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c startupLockWaitContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestWindowsStartupLockCancellation(t *testing.T) {
	for _, mode := range []string{"cancel", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "startup.lock")
			held, err := safefs.Lock(path)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			ctx, cancel := context.WithCancel(context.Background())
			want := context.Canceled
			if mode == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 250*time.Millisecond)
				want = context.DeadlineExceeded
			}
			defer cancel()
			waiting := make(chan struct{}, 1)
			done := make(chan error, 1)
			go func() {
				lock, err := startupLock(startupLockWaitContext{ctx, waiting}, path)
				if lock != nil {
					_ = lock.Close()
				}
				done <- err
			}()
			select {
			case <-waiting:
			case err := <-done:
				t.Fatalf("returned before observing lock contention: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("did not attempt held lock")
			}
			if mode == "cancel" {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, want) {
					t.Fatalf("want %v, got %v", want, err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("startupLock ignored cancellation/deadline")
			}
			if other, err := safefs.Lock(path); err == nil {
				_ = other.Close()
				t.Fatal("cancelled waiter released the original owner's lock")
			}
			if err := held.Close(); err != nil {
				t.Fatal(err)
			}
			retryCtx, retryCancel := context.WithTimeout(context.Background(), time.Second)
			defer retryCancel()
			reacquired, err := startupLock(retryCtx, path)
			if err != nil {
				t.Fatalf("reacquire after owner release: %v", err)
			}
			if err := reacquired.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWindowsPipePeerAndFraming(t *testing.T) {
	dir := t.TempDir()
	name, e := pipeName(dir)
	if e != nil {
		t.Fatal(e)
	}
	p, e := listenPipe(name)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	if second, e := listenPipe(name); e == nil {
		second.Close()
		t.Fatal("second pipe instance accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- servePipe(ctx, p, func(rw io.ReadWriter) {
			var req handshakeRequest
			if readFrame(rw, &req) != nil {
				return
			}
			_ = writeFrame(rw, handshakeResponse{Schema: 1, Protocol: req.Protocol})
		})
	}()
	conn, pid, e := dialPipe(ctx, name)
	if e != nil {
		t.Fatal(e)
	}
	if pid != uint32(os.Getpid()) {
		t.Fatal(pid)
	}
	identity, e := queryProcess(pid)
	if e != nil || identity.FileID == "" || identity.Created == "" {
		t.Fatalf("identity: %+v %v", identity, e)
	}
	if e = writeFrame(conn, handshakeRequest{Schema: 1, Protocol: Protocol}); e != nil {
		t.Fatal(e)
	}
	var response handshakeResponse
	if e = readFrame(conn, &response); e != nil {
		t.Fatal(e)
	}
	conn.Close()
	if response.Protocol != Protocol {
		t.Fatal(response)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("pipe cancellation blocked")
	}
}
func TestWindowsInspectCacheDoesNotReadBinary(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "model-center")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	cfg := Config{InstallRoot: root, CenterSHA256: strings.Repeat("a", 64), DeliverySHA256: strings.Repeat("b", 64)}
	c := &Client{cfg: cfg}
	// Deliberately no EXE exists. An automatic first verification must stop at
	// unconfirmed rather than opening/hash-reading it.
	if e := os.WriteFile(c.delivery(), []byte("manifest"), 0600); e != nil {
		t.Fatal(e)
	}
	p := processIdentity{PID: 123, Image: c.exe(), Created: "creation", FileID: "file", Size: 99, Modified: 1}
	if e := c.verify(context.Background(), p, false); e != ErrUnconfirmed {
		t.Fatalf("first inspect: %v", e)
	}
	id, size, mod, e := metadata(c.delivery())
	if e != nil {
		t.Fatal(e)
	}
	deliveryStamp, e := stamp(c.delivery())
	if e != nil {
		t.Fatal(e)
	}
	c.cache = cacheEntry{Identity: p, Expected: cfg.CenterSHA256, Delivery: cfg.DeliverySHA256, DeliveryID: id, DeliverySize: size, DeliveryModified: mod, Files: map[string]fileStamp{c.delivery(): deliveryStamp}}
	if e = c.verify(context.Background(), p, false); e != nil {
		t.Fatalf("cached inspect read binary: %v", e)
	}
	p.Created = "reused-pid"
	if e = c.verify(context.Background(), p, false); e != ErrUnconfirmed {
		t.Fatal("PID reuse did not invalidate", e)
	}
}

func TestWindowsHostLifecycle(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(t.TempDir(), "private")
	h, e := NewHost(HostConfig{Config: Config{InstallRoot: root, Root: root, RootKind: "installed", DataDir: data}, Address: "127.0.0.1:18120", Build: "test-build"})
	if e != nil {
		t.Fatal(e)
	}
	if e = h.Register(); e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	raw, e := os.ReadFile(filepath.Join(data, DescriptorName))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(raw), "token") {
		t.Fatal("token leaked")
	}
	var desc Descriptor
	if e = json.Unmarshal(raw, &desc); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.ServeIPC(ctx) }()
	conn, pid, e := dialPipe(ctx, desc.PipeName)
	if e != nil {
		t.Fatal(e)
	}
	if pid != desc.PID {
		t.Fatal("PID binding")
	}
	req := handshakeRequest{Schema: 1, Protocol: Protocol, InstanceID: desc.InstanceID, RootKind: desc.RootKind, RootIdentity: desc.RootIdentity, DataIdentity: desc.DataIdentity}
	if e = writeFrame(conn, req); e != nil {
		t.Fatal(e)
	}
	var response handshakeResponse
	if e = readFrame(conn, &response); e != nil {
		t.Fatal(e)
	}
	conn.Close()
	httpReq := httptest.NewRequest("GET", "http://127.0.0.1:18120"+HealthPath, nil)
	httpReq.Header.Set(ReadOnlyHeader, response.Token)
	if !h.AuthorizeReadOnly(httpReq) {
		t.Fatal("IPC token rejected")
	}
	if e = h.Close(); e != nil {
		t.Fatal(e)
	}
	if h.AuthorizeReadOnly(httpReq) {
		t.Fatal("closed host accepted token")
	}
	if _, e = os.Stat(filepath.Join(data, DescriptorName)); !os.IsNotExist(e) {
		t.Fatal("descriptor not removed", e)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("ServeIPC did not close")
	}
}

func TestWindowsHostClosePreservesForeignDescriptor(t *testing.T) {
	for _, mode := range []string{"foreign", "malformed", "missing"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			data := filepath.Join(t.TempDir(), "private")
			h, err := NewHost(HostConfig{Config: Config{InstallRoot: root, Root: root, RootKind: "installed", DataDir: data}, Address: "127.0.0.1:18120", Build: "test-build"})
			if err != nil {
				t.Fatal(err)
			}
			if err := h.Register(); err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			path := filepath.Join(data, DescriptorName)
			var body []byte
			switch mode {
			case "foreign":
				desc := h.desc
				desc.InstanceID, err = randomID()
				if err != nil {
					t.Fatal(err)
				}
				if desc.InstanceID == h.desc.InstanceID {
					t.Fatal("fixture must identify a different instance")
				}
				body, err = json.Marshal(desc)
				if err != nil {
					t.Fatal(err)
				}
			case "malformed":
				body = []byte(`{"schema":1,"instance_id":`)
			case "missing":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			if body != nil {
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				if err := h.Close(); err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(path)
			if mode == "missing" {
				if !os.IsNotExist(err) {
					t.Fatal("Close recreated a missing descriptor", err)
				}
			} else if err != nil || string(got) != string(body) {
				t.Fatalf("Close changed a descriptor it does not own: %q, %v", got, err)
			}
			lock, err := safefs.Lock(filepath.Join(data, "instance.lock"))
			if err != nil {
				t.Fatal("Close retained its instance lock:", err)
			}
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWindowsHashExpectedAndReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "center.exe")
	if e := os.WriteFile(path, []byte("trusted"), 0600); e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256([]byte("trusted"))
	expected := hex.EncodeToString(sum[:])
	if e := hashFile(context.Background(), path, expected, 1024); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := hashFile(context.Background(), path, expected, 1024); e == nil {
		t.Fatal("digest mismatch accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if hashFile(ctx, path, expected, 1024) == nil {
		t.Fatal("cancelled hash accepted")
	}
}
