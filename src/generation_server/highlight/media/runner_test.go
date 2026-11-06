package media

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestExecRunnerHelperProcess(t *testing.T) {
	separator := -1
	for index, argument := range os.Args {
		if argument == "--" {
			separator = index
			break
		}
	}
	if separator < 0 || separator+1 >= len(os.Args) {
		return
	}

	arguments := os.Args[separator+1:]
	switch arguments[0] {
	case "echo":
		_, _ = fmt.Fprintf(os.Stdout, "stdout:%s", strings.Join(arguments[1:], "|"))
		_, _ = fmt.Fprint(os.Stderr, "stderr-ok")
	case "large":
		_, _ = fmt.Fprint(os.Stdout, "0123456789abcdef")
		_, _ = fmt.Fprint(os.Stderr, "fedcba0987654321")
	case "exit":
		_, _ = fmt.Fprint(os.Stderr, "helper failure")
		os.Exit(23)
	case "wait":
		time.Sleep(10 * time.Second)
	}
	os.Exit(0)
}

func helperArguments(mode string, extra ...string) []string {
	arguments := []string{os.Args[0], "-test.run=^TestExecRunnerHelperProcess$", "--", mode}
	return append(arguments, extra...)
}

func TestExecRunnerPassesArgumentsWithoutShell(t *testing.T) {
	runner := ExecRunner{}
	stdout, stderr, err := runner.Run(context.Background(), helperArguments("echo",
		"plain", "two words", "; touch should-not-exist", `"quoted"`)...)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	want := `stdout:plain|two words|; touch should-not-exist|"quoted"`
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
	if stderr != "stderr-ok" {
		t.Fatalf("stderr = %q, want stderr-ok", stderr)
	}
}

func TestExecRunnerBoundsCapturedOutput(t *testing.T) {
	runner := ExecRunner{MaxCaptureBytes: 4}
	stdout, stderr, err := runner.Run(context.Background(), helperArguments("large")...)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if stdout != "0123" || stderr != "fedc" {
		t.Fatalf("captured output = (%q, %q), want (0123, fedc)", stdout, stderr)
	}
}

func TestExecRunnerClassifiesNonzeroExit(t *testing.T) {
	runner := ExecRunner{}
	_, stderr, err := runner.Run(context.Background(), helperArguments("exit")...)
	if err == nil {
		t.Fatal("Run() error = nil, want nonzero exit error")
	}
	if stderr != "helper failure" {
		t.Fatalf("stderr = %q, want helper failure", stderr)
	}

	var commandError *CommandError
	if !errors.As(err, &commandError) {
		t.Fatalf("error type = %T, want *CommandError", err)
	}
	if commandError.ExitCode != 23 {
		t.Fatalf("ExitCode = %d, want 23", commandError.ExitCode)
	}
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) {
		t.Fatalf("error does not retain exec.ExitError: %v", err)
	}
}

func TestExecRunnerTimeout(t *testing.T) {
	runner := ExecRunner{Timeout: 30 * time.Millisecond}
	_, _, err := runner.Run(context.Background(), helperArguments("wait")...)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() error = %v, want context.DeadlineExceeded", err)
	}
	var commandError *CommandError
	if !errors.As(err, &commandError) {
		t.Fatalf("error type = %T, want *CommandError", err)
	}
}

func TestExecRunnerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner := ExecRunner{}
	_, _, err := runner.Run(ctx, helperArguments("wait")...)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
}

func TestExecRunnerRequiresExecutable(t *testing.T) {
	runner := ExecRunner{}
	if _, _, err := runner.Run(context.Background()); err == nil {
		t.Fatal("Run() error = nil for empty arguments")
	}
	if _, _, err := runner.Run(context.Background(), " "); err == nil {
		t.Fatal("Run() error = nil for blank executable")
	}
}
