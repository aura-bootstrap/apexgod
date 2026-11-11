//go:build windows

package ffmpeg

import (
	"context"
	"os/exec"
	"syscall"
)

// HiddenCommand 创建不弹控制台窗口的子进程（CREATE_NO_WINDOW + HideWindow）。
// 商用桌面软件要求：ffmpeg/ffprobe 一切输出经管道回界面，不得闪现黑窗。
func HiddenCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
	return cmd
}
