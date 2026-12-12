//go:build windows

package centerproc

import (
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

type jobHandle struct{ h windows.Handle }

const centerProcessKillsCenterTree = true

// adoptJob 把中心放入 KILL_ON_CLOSE Job:引擎退出(含崩溃)句柄关闭即整树回收,
// 中心自建的 shim Job 嵌套其中,一并生效。
func adoptJob(cmd *exec.Cmd) (jobHandle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return jobHandle{}, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return jobHandle{}, err
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		windows.CloseHandle(job)
		return jobHandle{}, err
	}
	assignErr := windows.AssignProcessToJobObject(job, proc)
	windows.CloseHandle(proc)
	if assignErr != nil {
		windows.CloseHandle(job)
		return jobHandle{}, assignErr
	}
	return jobHandle{h: job}, nil
}

func (j jobHandle) close() {
	if j.h != 0 {
		windows.CloseHandle(j.h)
	}
}
