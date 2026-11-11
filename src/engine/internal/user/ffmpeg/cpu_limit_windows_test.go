//go:build windows

package ffmpeg

import (
	"os/exec"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestSharedCPULimitJobUsesEightyPercentHardCap(t *testing.T) {
	job, err := sharedCPULimitJob()
	if err != nil {
		t.Fatal(err)
	}
	var info jobObjectCPURateControlInformation
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectCpuRateControlInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	); err != nil {
		t.Fatal(err)
	}
	wantFlags := uint32(jobObjectCPURateControlEnable | jobObjectCPURateControlHardCap)
	if info.ControlFlags != wantFlags || info.CPURate != cpuRateEightyPercentHundredths {
		t.Fatalf("CPU Job 配额异常: flags=%#x rate=%d", info.ControlFlags, info.CPURate)
	}
}

func TestStartCPULimitedCommand(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/d", "/c", "exit", "0")
	if err := startCPULimitedCommand(cmd); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
