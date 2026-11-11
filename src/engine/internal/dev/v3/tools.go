package v3

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Toolchain contains only explicitly injected, bundled or PATH-resolved local
// executables. There is intentionally no downloader or installation method.
type Toolchain struct {
	FFmpegPath  string
	FFprobePath string
}

func executableName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func regularExecutable(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty tool path")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("tool is not a regular file: %s", absolute)
	}
	return absolute, nil
}

func findTool(exeDir, injected, name string) (string, error) {
	if injected != "" {
		return regularExecutable(injected)
	}
	bundled := filepath.Join(exeDir, "bin", executableName(name))
	if path, err := regularExecutable(bundled); err == nil {
		return path, nil
	}
	path, err := exec.LookPath(executableName(name))
	if err != nil {
		return "", fmt.Errorf("%s is not available in the controlled bin directory or PATH", name)
	}
	return regularExecutable(path)
}

func ResolveToolchain(exeDir string, injected Toolchain) (Toolchain, error) {
	ffmpeg, err := findTool(exeDir, injected.FFmpegPath, "ffmpeg")
	if err != nil {
		return Toolchain{}, err
	}
	ffprobe, err := findTool(exeDir, injected.FFprobePath, "ffprobe")
	if err != nil {
		return Toolchain{}, err
	}
	return Toolchain{FFmpegPath: ffmpeg, FFprobePath: ffprobe}, nil
}

type ToolStatus struct {
	Ready         bool   `json:"ready"`
	Checking      bool   `json:"checking"`
	OpenCL        bool   `json:"opencl"`
	OpenCLChecked bool   `json:"opencl_checked"`
	FFmpegPath    string `json:"ffmpeg_path,omitempty"`
	FFprobePath   string `json:"ffprobe_path,omitempty"`
	Message       string `json:"message"`
}

func InspectToolchain(exeDir string, injected Toolchain) ToolStatus {
	tools, err := ResolveToolchain(exeDir, injected)
	if err != nil {
		return ToolStatus{Ready: false, Message: err.Error() + "; automatic tool download is unavailable"}
	}
	return ToolStatus{Ready: true, FFmpegPath: tools.FFmpegPath, FFprobePath: tools.FFprobePath, Message: "local ffmpeg/ffprobe available"}
}

// ProbeDuration measures the actual local source duration. Client duration
// hints are never accepted at this trust boundary.
func (t Toolchain) ProbeDuration(ctx context.Context, path string) (int64, error) {
	if t.FFprobePath == "" {
		return 0, errors.New("ffprobe path is not configured")
	}
	if path == "" || path == "-" || strings.ContainsRune(path, '\x00') {
		return 0, errors.New("a local material path is required")
	}
	command := exec.CommandContext(ctx, t.FFprobePath,
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		"-i", path,
	)
	output, err := command.CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("ffprobe failed: %w", err)
	}
	text := strings.TrimSpace(string(output))
	seconds, err := strconv.ParseFloat(text, 64)
	if err != nil || seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds > float64(math.MaxInt64)/1000 {
		return 0, fmt.Errorf("invalid ffprobe duration %q", text)
	}
	return int64(math.Floor(seconds * 1000)), nil
}
