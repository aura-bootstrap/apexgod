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
		descendants := descendantPIDs(uint32(cmd.Process.Pid))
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

// 无子任务进程时采样仍含引擎自身:忙循环后 CPU 与 MEM 均应为正。
func TestResourceUsageIncludesSelfWithoutChildren(t *testing.T) {
	runner := NewRunner(t.TempDir())
	first := runner.ResourceUsage()
	if first.Processes != 0 {
		t.Skipf("环境存在 ffmpeg 后代子进程,跳过: %+v", first)
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
	}
	usage := runner.ResourceUsage()
	if usage.Processes != 0 {
		t.Skipf("采样期间出现子进程,跳过: %+v", usage)
	}
	if usage.CPU <= 0 {
		t.Fatalf("空闲无子进程时 CPU 应含引擎自身: %+v", usage)
	}
	if usage.Memory <= 0 {
		t.Fatalf("空闲无子进程时 MEM 应含引擎自身: %+v", usage)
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

// CPU/GPU/MEM 三项口径:引擎自身 + 进程树全部后代子进程;withSelf 不得改动入参集合。
func TestWithSelfIncludesEnginePID(t *testing.T) {
	pids := map[uint32]bool{11: true, 22: true}
	all := withSelf(pids, 7)
	if len(pids) != 2 {
		t.Fatalf("入参集合被改动: %v", pids)
	}
	if !all[7] || !all[11] || !all[22] || len(all) != 3 {
		t.Fatalf("withSelf = %v, want {7,11,22}", all)
	}
	read := func(pid uint32) (uint64, bool) {
		return map[uint32]uint64{7: 100, 11: 200, 22: 300}[pid], true
	}
	// (100+200+300)/2000 = 30%
	if got := memoryUsagePercent(all, 2000, read); got != 30 {
		t.Fatalf("引擎+子进程内存占比 = %v, want 30", got)
	}
	// 空闲(无子任务进程)时只算引擎自身,不为 0
	if got := memoryUsagePercent(withSelf(nil, 7), 2000, read); got != 5 {
		t.Fatalf("空闲时应只算引擎自身 = %v, want 5", got)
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
