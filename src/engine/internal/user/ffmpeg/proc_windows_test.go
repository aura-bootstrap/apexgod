//go:build windows

package ffmpeg

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestHiddenCommandUsesProcessTreeCancellation(t *testing.T) {
	cmd := HiddenCommand(context.Background(), "ffmpeg", "-version")
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&createNewProcessGroup == 0 || cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatalf("process creation flags = %+v", cmd.SysProcAttr)
	}
	if cmd.Cancel == nil || cmd.WaitDelay != 2*time.Second {
		t.Fatalf("tree cancellation is not configured: Cancel=%v WaitDelay=%v", cmd.Cancel != nil, cmd.WaitDelay)
	}
}

func TestFFmpegProcessTreeHelper(t *testing.T) {
	mode := os.Getenv("FENGSHEN_FFMPEG_HELPER")
	if mode == "" {
		return
	}
	if mode == "grandchild" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestFFmpegProcessTreeHelper$")
	child.Env = append(os.Environ(), "FENGSHEN_FFMPEG_HELPER=grandchild")
	child.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Printf("%d\n", child.Process.Pid)
	_ = os.Stdout.Sync()
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func processStillRunning(pid int) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	return code == 259
}

func TestRealContextKillsWindowsProcessTree(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := HiddenCommand(ctx, os.Args[0], "-test.run=^TestFFmpegProcessTreeHelper$")
	cmd.Env = append(os.Environ(), "FENGSHEN_FFMPEG_HELPER=child")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("helper did not start grandchild: %v: %s", err, stderr.String())
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 0 {
		t.Fatalf("grandchild pid %q: %v", line, err)
	}
	if !processStillRunning(pid) {
		t.Fatalf("grandchild %d was not running before cancellation", pid)
	}
	defer func() {
		if processStillRunning(pid) {
			killer := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
			killer.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
			_ = killer.Run()
		}
	}()
	cancel()
	_ = cmd.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for processStillRunning(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if processStillRunning(pid) {
		t.Fatalf("grandchild %d survived context process-tree cancellation", pid)
	}
}
