package shim

import (
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/cpucount"
)

func TestLlamaThreadsSelectsActiveBackendBudget(t *testing.T) {
	if got, want := llamaThreads(true), 4; got != want {
		t.Fatalf("GPU llama threads=%d, want=%d", got, want)
	}
	if got, want := llamaThreads(false), cpucount.Physical(); got != want {
		t.Fatalf("CPU llama threads=%d, physical cores=%d", got, want)
	}
}
