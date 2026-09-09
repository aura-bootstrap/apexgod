//go:build windows

package ffmpeg

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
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
	time.Sleep(30 * time.Second)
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

func TestProcessMemoryReaders(t *testing.T) {
	workingSet, ok := processWorkingSetBytes(uint32(os.Getpid()))
	if !ok || workingSet == 0 {
		t.Fatalf("current process working set = %d, ok=%v", workingSet, ok)
	}
	total := totalPhysicalMemoryBytes()
	if total == 0 || total < workingSet {
		t.Fatalf("total physical memory = %d, working set = %d", total, workingSet)
	}
}

func TestMemoryUsagePercent(t *testing.T) {
	pids := map[uint32]bool{11: true, 22: true, 33: true}
	workingSets := map[uint32]uint64{
		11: 100,
		22: 300,
	}
	got := memoryUsagePercent(pids, 1000, func(pid uint32) (uint64, bool) {
		v, ok := workingSets[pid]
		return v, ok
	})
	if got != 40 {
		t.Fatalf("memory usage = %v, want 40", got)
	}
}

func TestMemoryUsagePercentZeroAndClamp(t *testing.T) {
	pids := map[uint32]bool{1: true}
	read := func(uint32) (uint64, bool) { return 200, true }
	if got := memoryUsagePercent(pids, 0, read); got != 0 {
		t.Fatalf("zero total memory = %v, want 0", got)
	}
	if got := memoryUsagePercent(pids, 100, read); got != 100 {
		t.Fatalf("usage must clamp to 100, got %v", got)
	}
}
