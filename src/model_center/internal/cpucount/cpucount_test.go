package cpucount

import (
	"runtime"
	"testing"
)

func TestPhysical(t *testing.T) {
	n := Physical()
	if n < 1 || n > runtime.NumCPU() {
		t.Fatalf("physical cores=%d, logical CPUs=%d", n, runtime.NumCPU())
	}
}
