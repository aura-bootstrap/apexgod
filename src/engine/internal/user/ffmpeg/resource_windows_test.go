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

func TestResourceUsageSamplesWholeSystem(t *testing.T) {
	sampler := newResourceSampler()
	first := sampler.sample()
	if first.Memory <= 0 || first.Memory > 100 {
		t.Fatalf("系统内存占用应在 (0,100]: %+v", first)
	}
	if first.GPU < 0 || first.GPU > 100 {
		t.Fatalf("系统 GPU 占用应在 [0,100]: %+v", first)
	}

	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
		}
	}()
	time.Sleep(150 * time.Millisecond)
	usage := sampler.sample()
	close(done)
	if usage.CPU <= 0 || usage.CPU > 100 {
		t.Fatalf("忙循环后系统 CPU 应大于 0: %+v", usage)
	}
}

func TestGPUBusiestEngineAggregation(t *testing.T) {
	const luid = "_luid_0x00000000_0x0000f00c_phys_0"
	samples := []gpuEngineSample{
		{"pid_1" + luid + "_eng_0_engtype_3d", 17},
		{"pid_2" + luid + "_eng_0_engtype_3d", 5},
		{"pid_1" + luid + "_eng_6_engtype_videoencode", 55},
		{"pid_3" + luid + "_eng_2_engtype_copy", 0.5},
	}
	if got := gpuBusiestEngine(samples); got != 55 {
		t.Fatalf("最忙引擎口径应为 55,而非跨引擎求和 77.5: %v", got)
	}
	// 无法解析实例名时退回求和,避免整项归零。
	if got := gpuBusiestEngine([]gpuEngineSample{{"mystery", 12}, {"other", 3}}); got != 15 {
		t.Fatalf("未知实例名应求和兜底: %v", got)
	}
	if got := gpuBusiestEngine(nil); got != 0 {
		t.Fatalf("空采样应为 0: %v", got)
	}
	if got := gpuBusiestEngine([]gpuEngineSample{{"pid_9" + luid + "_eng_0_engtype_3d", 120}}); got != 100 {
		t.Fatalf("单引擎超限应截断到 100: %v", got)
	}
}
