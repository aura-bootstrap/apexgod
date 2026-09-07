//go:build windows

package ffmpeg

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	createSuspended                = 0x00000004
	jobObjectCPURateControlEnable  = 0x00000001
	jobObjectCPURateControlHardCap = 0x00000004
	cpuRateEightyPercentHundredths = 8000
)

type jobObjectCPURateControlInformation struct {
	ControlFlags uint32
	CPURate      uint32
}

var cpuLimitJob struct {
	sync.Once
	handle windows.Handle
	err    error
}

func sharedCPULimitJob() (windows.Handle, error) {
	cpuLimitJob.Do(func() {
		job, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			cpuLimitJob.err = fmt.Errorf("创建 CPU 限额 Job 失败: %w", err)
			return
		}
		info := jobObjectCPURateControlInformation{
			ControlFlags: jobObjectCPURateControlEnable | jobObjectCPURateControlHardCap,
			CPURate:      cpuRateEightyPercentHundredths,
		}
		if _, err = windows.SetInformationJobObject(
			job,
			windows.JobObjectCpuRateControlInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err != nil {
			windows.CloseHandle(job)
			cpuLimitJob.err = fmt.Errorf("设置 CPU 80%% 硬上限失败: %w", err)
			return
		}
		cpuLimitJob.handle = job
	})
	return cpuLimitJob.handle, cpuLimitJob.err
}

func startCPULimitedCommand(cmd *exec.Cmd) error {
	job, err := sharedCPULimitJob()
	if err != nil {
		return err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
	if err = cmd.Start(); err != nil {
		return err
	}
	fail := func(cause error) error {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return cause
	}
	process, openErr := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(cmd.Process.Pid),
	)
	if openErr != nil {
		return fail(fmt.Errorf("打开软编进程失败: %w", openErr))
	}
	assignErr := windows.AssignProcessToJobObject(job, process)
	windows.CloseHandle(process)
	if assignErr != nil {
		return fail(fmt.Errorf("软编进程加入 CPU 80%% 限额失败: %w", assignErr))
	}
	if err = resumeMainThread(uint32(cmd.Process.Pid)); err != nil {
		return fail(err)
	}
	return nil
}

func resumeMainThread(processID uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("枚举软编线程失败: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	if err = windows.Thread32First(snapshot, &entry); err != nil {
		return fmt.Errorf("读取软编线程失败: %w", err)
	}
	for {
		if entry.OwnerProcessID == processID {
			thread, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if openErr != nil {
				return fmt.Errorf("打开软编主线程失败: %w", openErr)
			}
			_, resumeErr := windows.ResumeThread(thread)
			windows.CloseHandle(thread)
			if resumeErr != nil {
				return fmt.Errorf("恢复已限额软编进程失败: %w", resumeErr)
			}
			return nil
		}
		if err = windows.Thread32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return fmt.Errorf("未找到软编主线程")
}
