//go:build !windows

package cpucount

import "runtime"

// Physical uses the Go scheduler's CPU count where physical topology is not
// currently queried.
func Physical() int { return runtime.NumCPU() }
