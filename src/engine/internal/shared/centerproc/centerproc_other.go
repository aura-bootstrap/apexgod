//go:build !windows

package centerproc

import "os/exec"

type jobHandle struct{}

func adoptJob(*exec.Cmd) (jobHandle, error) { return jobHandle{}, nil }

func (jobHandle) close() {}