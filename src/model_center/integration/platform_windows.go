//go:build windows

package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"fengshen-slicer/model_center/safefs"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var advapi = syscall.NewLazyDLL("advapi32.dll")
var createNamedPipe = kernel.NewProc("CreateNamedPipeW")
var connectNamedPipe = kernel.NewProc("ConnectNamedPipe")
var getPipePID = kernel.NewProc("GetNamedPipeServerProcessId")
var queryImage = kernel.NewProc("QueryFullProcessImageNameW")
var cancelIO = kernel.NewProc("CancelIoEx")
var convertSD = advapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
var localFree = kernel.NewProc("LocalFree")

func platformSupported() error { return nil }

// Reject every reparse component, not just the final executable. Integration
// uses fixed local delivery paths and has no reason to follow junctions.
func platformCheckPath(path string) error {
	for current := filepath.Clean(path); ; current = filepath.Dir(current) {
		st, err := os.Lstat(current)
		if err != nil {
			return err
		}
		attr, ok := st.Sys().(*syscall.Win32FileAttributeData)
		if !ok || attr.FileAttributes&0x400 != 0 {
			return errors.New("center_reparse_denied")
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	return nil
}
func currentSID() (string, error) {
	var token syscall.Token
	process, e := syscall.GetCurrentProcess()
	if e != nil {
		return "", e
	}
	if e := syscall.OpenProcessToken(process, syscall.TOKEN_QUERY, &token); e != nil {
		return "", e
	}
	defer token.Close()
	u, e := token.GetTokenUser()
	if e != nil {
		return "", e
	}
	return u.User.Sid.String()
}
func pipeName(data string) (string, error) {
	sid, e := currentSID()
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256([]byte(sid + "\x00" + strings.ToLower(filepath.Clean(data))))
	return `\\.\pipe\fengshen-model-center-` + hex.EncodeToString(sum[:16]), nil
}
func queryProcess(pid uint32) (processIdentity, error) {
	var out processIdentity
	h, e := syscall.OpenProcess(0x1000, false, pid)
	if e != nil {
		return out, e
	}
	defer syscall.CloseHandle(h)
	var created, exit, kernelTime, user syscall.Filetime
	if e = syscall.GetProcessTimes(h, &created, &exit, &kernelTime, &user); e != nil {
		return out, e
	}
	if exit.HighDateTime != 0 || exit.LowDateTime != 0 {
		return out, errors.New("center_process_exited")
	}
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	r, _, ce := queryImage.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return out, ce
	}
	image := syscall.UTF16ToString(buf[:n])
	id, size, mod, e := metadata(image)
	if e != nil {
		return out, e
	}
	out = processIdentity{PID: pid, Created: fmt.Sprintf("%08x%08x", created.HighDateTime, created.LowDateTime), Image: image, FileID: id, Size: size, Modified: mod}
	return out, nil
}
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200, HideWindow: true}
}
func startupLock(ctx context.Context, path string) (io.Closer, error) {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		l, e := safefs.Lock(path)
		if e == nil {
			return l, nil
		}
		if !errors.Is(e, syscall.Errno(32)) && !errors.Is(e, syscall.Errno(33)) {
			return nil, e
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}

type winPipe struct {
	mu     sync.Mutex
	h      syscall.Handle
	closed bool
}

func (p *winPipe) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	cancelIO.Call(uintptr(p.h), 0)
	return syscall.CloseHandle(p.h)
}
func (p *winPipe) handle() (syscall.Handle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, os.ErrClosed
	}
	return p.h, nil
}
func (p *winPipe) Read(b []byte) (int, error) {
	h, e := p.handle()
	if e != nil {
		return 0, e
	}
	var n uint32
	e = syscall.ReadFile(h, b, &n, nil)
	return int(n), e
}
func (p *winPipe) Write(b []byte) (int, error) {
	h, e := p.handle()
	if e != nil {
		return 0, e
	}
	var n uint32
	e = syscall.WriteFile(h, b, &n, nil)
	return int(n), e
}
func listenPipe(name string) (io.Closer, error) {
	sid, e := currentSID()
	if e != nil {
		return nil, e
	}
	// Protected DACL grants only the current user; reject remote clients and
	// require the first instance so a squatted pipe is never silently reused.
	text, e := syscall.UTF16PtrFromString("D:P(A;;GA;;;" + sid + ")")
	if e != nil {
		return nil, e
	}
	var sd uintptr
	r, _, ce := convertSD.Call(uintptr(unsafe.Pointer(text)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if r == 0 {
		return nil, ce
	}
	defer localFree.Call(sd)
	sa := syscall.SecurityAttributes{Length: uint32(unsafe.Sizeof(syscall.SecurityAttributes{})), SecurityDescriptor: sd}
	p, _ := syscall.UTF16PtrFromString(name)
	h, _, ce := createNamedPipe.Call(uintptr(unsafe.Pointer(p)), 0x00000003|0x00080000, 0x00000008, 1, 16384, 16384, 2000, uintptr(unsafe.Pointer(&sa)))
	if h == uintptr(syscall.InvalidHandle) {
		return nil, ce
	}
	return &winPipe{h: syscall.Handle(h)}, nil
}
func servePipe(ctx context.Context, closer io.Closer, handler func(io.ReadWriter)) error {
	p := closer.(*winPipe)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			p.Close()
		case <-stop:
		}
	}()
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		h, e := p.handle()
		if e != nil {
			return e
		}
		// PIPE_NOWAIT is deliberately not used: blocking I/O is bounded by a
		// watchdog which cancels and closes a stalled pipe. This fails closed.
		done := make(chan error, 1)
		go func() {
			r, _, ce := connectNamedPipe.Call(uintptr(h), 0)
			if r == 0 && ce != syscall.Errno(535) {
				done <- ce
				return
			}
			done <- nil
		}()
		select {
		case <-ctx.Done():
			p.Close()
			return ctx.Err()
		case e = <-done:
			if e != nil {
				return e
			}
		}
		timer := time.AfterFunc(2*time.Second, func() { p.Close() })
		handler(p)
		// Drain the response before disconnecting; otherwise Windows discards
		// unread bytes. The same watchdog bounds a client that never reads.
		kernel.NewProc("FlushFileBuffers").Call(uintptr(h))
		timer.Stop()
		r, _, ce := kernel.NewProc("DisconnectNamedPipe").Call(uintptr(h))
		if r == 0 {
			return ce
		}
	}
}
func dialPipe(ctx context.Context, name string) (io.ReadWriteCloser, uint32, error) {
	var p *winPipe
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if e := ctx.Err(); e != nil {
			return nil, 0, e
		}
		ptr, _ := syscall.UTF16PtrFromString(name)
		h, e := syscall.CreateFile(ptr, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, 0, 0)
		if e == nil {
			p = &winPipe{h: h}
			break
		}
		if e != syscall.Errno(231) {
			return nil, 0, e
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-tick.C:
		}
	}
	var pid uint32
	r, _, e := getPipePID.Call(uintptr(p.h), uintptr(unsafe.Pointer(&pid)))
	if r == 0 {
		p.Close()
		return nil, 0, e
	}
	timer := time.AfterFunc(2*time.Second, func() { p.Close() })
	return &timedPipe{winPipe: p, timer: timer}, pid, nil
}

type timedPipe struct {
	*winPipe
	timer *time.Timer
}

func (p *timedPipe) Close() error { p.timer.Stop(); return p.winPipe.Close() }
