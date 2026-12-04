//go:build windows

package media

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	createNewProcessGroup = 0x00000200
	createNoWindow        = 0x08000000
)

func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | createNoWindow,
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		// FFmpeg may spawn children (filters, helper tools). taskkill /T is the
		// Windows-supported way to terminate the complete tree; a direct
		// TerminateProcess fallback still guarantees the root cannot survive.
		killer := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		killer.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
		err := killer.Run()
		if err == nil {
			return nil
		}
		h, openErr := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if openErr != nil {
			return errors.Join(err, openErr)
		}
		defer windows.CloseHandle(h)
		return errors.Join(err, windows.TerminateProcess(h, 1))
	}
	return cmd
}
