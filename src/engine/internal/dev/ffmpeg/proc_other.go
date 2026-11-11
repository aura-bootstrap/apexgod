//go:build !windows

package ffmpeg

import (
	"context"
	"os/exec"
)

// HiddenCommand 非 Windows 平台无需隐藏窗口，直接透传。
func HiddenCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}
