//go:build windows

package ffmpeg

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/shared/sysusage"
)

func TestResourceUsageTracksFFmpegChildMemory(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(t.TempDir(), "ffmpeg.exe")
	copyTestExecutable(t, exe, helper)
	cmd := exec.Command(helper, "-test.run=TestResourceUsageHelperProcess")
	cmd.Env = append(os.Environ(), "FENGSHEN_RESOURCE_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	runner := NewRunner(t.TempDir())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		usage := runner.ResourceUsage()
		if usage.Processes == 1 && usage.Memory > 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	usage := runner.ResourceUsage()
	t.Fatalf("ffmpeg child usage not sampled: %+v", usage)
}

func TestResourceUsageHelperProcess(t *testing.T) {
	if os.Getenv("FENGSHEN_RESOURCE_HELPER") != "1" {
		return
	}
	if spawn := os.Getenv("FENGSHEN_RESOURCE_SPAWN"); spawn != "" {
		env := []string{}
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "FENGSHEN_RESOURCE_SPAWN=") {
				env = append(env, e)
			}
		}
		cmd := exec.Command(spawn, "-test.run=TestResourceUsageHelperProcess")
		cmd.Env = env
		if err := cmd.Start(); err == nil {
			defer func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}()
		}
	}
	time.Sleep(30 * time.Second)
}

// 进程树口径:孙进程(子进程再拉起的后代)也必须计入 Processes 与 MEM。
func TestResourceUsageTracksGrandchildProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "ffmpeg.exe")
	copyTestExecutable(t, exe, parent)
	child := filepath.Join(t.TempDir(), "bin", "ffmpeg.exe")
	if err := os.MkdirAll(filepath.Dir(child), 0o755); err != nil {
		t.Fatal(err)
	}
	copyTestExecutable(t, exe, child)
	cmd := exec.Command(parent, "-test.run=TestResourceUsageHelperProcess")
	cmd.Env = append(os.Environ(), "FENGSHEN_RESOURCE_HELPER=1", "FENGSHEN_RESOURCE_SPAWN="+child)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		descendants := sysusage.DescendantPIDs(uint32(cmd.Process.Pid))
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		for pid := range descendants {
			if p, err := os.FindProcess(int(pid)); err == nil {
				_ = p.Kill()
			}
		}
	}()

	runner := NewRunner(t.TempDir())
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		usage := runner.ResourceUsage()
		if usage.Processes == 2 && usage.Memory > 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	usage := runner.ResourceUsage()
	t.Fatalf("grandchild usage not sampled: %+v", usage)
}

func copyTestExecutable(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
