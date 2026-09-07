//go:build !windows

package ffmpeg

import "os/exec"

func startCPULimitedCommand(cmd *exec.Cmd) error {
	return cmd.Start()
}
