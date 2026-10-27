// Package renderer validates and renders SlicePlans with an argument-array
// ffmpeg boundary. No plan field is ever evaluated by a shell.
package renderer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/generation_server/sliceplan"
)

type Renderer struct {
	FFmpegPath  string
	FFprobePath string
}

func milliseconds(value int64) string {
	return fmt.Sprintf("%d.%03d", value/1000, value%1000)
}

func samePath(left, right string) bool {
	leftAbs, leftErr := filepath.Abs(left)
	rightAbs, rightErr := filepath.Abs(right)
	return leftErr == nil && rightErr == nil && leftAbs == rightAbs
}

// BuildArgs performs all plan/time/material/resource validation before returning
// an argv. inputs and output are caller-owned local paths, not SlicePlan fields.
func BuildArgs(plan *sliceplan.Plan, inputs map[string]string, output string, actual map[string]int64, limits sliceplan.Limits) ([]string, error) {
	if err := plan.Validate(actual, limits); err != nil {
		return nil, err
	}
	if output == "" || output == "-" || strings.ContainsRune(output, '\x00') {
		return nil, errors.New("a local output file is required")
	}
	args := []string{"-y"}
	inputIndexes := make(map[string]int, len(plan.Materials))
	for index, material := range plan.Materials {
		path := inputs[material.ID]
		if path == "" || path == "-" || strings.ContainsRune(path, '\x00') {
			return nil, fmt.Errorf("local input for material %q is required", material.ID)
		}
		if samePath(path, output) {
			return nil, errors.New("output must not overwrite an input")
		}
		inputIndexes[material.ID] = index
		args = append(args, "-i", path)
	}
	for id := range inputs {
		if _, declared := inputIndexes[id]; !declared {
			return nil, fmt.Errorf("local input %q is not declared by the plan", id)
		}
	}
	filters := make([]string, 0, len(plan.Operations)+1)
	labels := make([]string, 0, len(plan.Operations))
	for index, operation := range plan.Operations {
		label := fmt.Sprintf("v%d", index)
		inputIndex := inputIndexes[operation.MaterialID]
		// Every value in this fixed filter template is a validated integer.
		filters = append(filters, fmt.Sprintf(
			"[%d:v]trim=start=%s:end=%s,setpts=PTS-STARTPTS,scale=%d:%d:flags=lanczos,fps=%d,setsar=1[%s]",
			inputIndex, milliseconds(operation.StartMS), milliseconds(operation.EndMS),
			plan.Output.Width, plan.Output.Height, plan.Output.FPS, label,
		))
		labels = append(labels, "["+label+"]")
	}
	outputLabel := labels[0]
	if len(labels) > 1 {
		filters = append(filters, fmt.Sprintf("%sconcat=n=%d:v=1:a=0[vout]", strings.Join(labels, ""), len(labels)))
		outputLabel = "[vout]"
	}
	args = append(args,
		"-filter_complex", strings.Join(filters, ";"),
		"-map", outputLabel,
		"-an",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-crf", "23",
		"-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		"-f", "mp4",
		output,
	)
	return args, nil
}

func (r Renderer) probe(ctx context.Context, path string) (int64, error) {
	if r.FFprobePath == "" {
		return 0, errors.New("ffprobe path is not configured")
	}
	command := exec.CommandContext(ctx, r.FFprobePath,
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

func (r Renderer) Render(ctx context.Context, plan *sliceplan.Plan, inputs map[string]string, output string, limits sliceplan.Limits) error {
	if plan == nil {
		return errors.New("slice plan is nil")
	}
	if r.FFmpegPath == "" {
		return errors.New("ffmpeg path is not configured")
	}
	// Reject operations, declarations and resource abuse before even ffprobe is
	// executed. Copy operations use their declared full duration provisionally;
	// BuildArgs below repeats every check against the measured durations.
	provisional := make(map[string]int64, len(plan.Materials))
	for _, material := range plan.Materials {
		provisional[material.ID] = limits.MaxSourceDurationMS
	}
	for _, operation := range plan.Operations {
		if operation.Type == sliceplan.OperationCopy {
			provisional[operation.MaterialID] = operation.EndMS
		}
	}
	if err := plan.Validate(provisional, limits); err != nil {
		return err
	}
	actual := make(map[string]int64, len(plan.Materials))
	for _, material := range plan.Materials {
		path := inputs[material.ID]
		if path == "" {
			return fmt.Errorf("local input for material %q is required", material.ID)
		}
		duration, err := r.probe(ctx, path)
		if err != nil {
			return fmt.Errorf("probe material %q: %w", material.ID, err)
		}
		actual[material.ID] = duration
	}
	args, err := BuildArgs(plan, inputs, output, actual, limits)
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, r.FFmpegPath, args...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		message := stderr.String()
		if len(message) > 4096 {
			message = message[len(message)-4096:]
		}
		return fmt.Errorf("ffmpeg failed: %w: %s", err, message)
	}
	return nil
}
