package runtimeadapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/aura-bootstrap/fengshen_model_center/internal/components"
	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeassets"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimejobs"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeprocess"
	"github.com/aura-bootstrap/fengshen_model_center/internal/safefs"
)

var errSubtitleRemoveFailed = errors.New("subtitle_remove_failed")
var errSubtitleRemoveBinding = errors.New("center_model_incompatible")

type subtitleRunnerJob struct {
	Schema      int                 `json:"schema"`
	Input       string              `json:"input"`
	Output      string              `json:"output"`
	InpaintMode string              `json:"inpaint_mode"`
	OCRModel    string              `json:"ocr_model"`
	Device      string              `json:"device"`
	BandStart   float64             `json:"band_start"`
	Models      map[string][]string `json:"models"`
}

var subtitleModelCounts = map[string]int{
	"vsr-sttn-auto":   1,
	"vsr-sttn-det":    1,
	"vsr-lama":        1,
	"vsr-propainter":  3,
	"pp-ocrv5-mobile": 1,
	"pp-ocrv5-server": 1,
}

func subtitleRequiredModels(input *runtimejobs.SubtitleRemoveInput) []string {
	if input == nil {
		return nil
	}
	ocr := "pp-ocrv5-mobile"
	if input.OCRModel == "PP_OCRv5_SERVER" {
		ocr = "pp-ocrv5-server"
	}
	switch input.InpaintMode {
	case "sttn-auto":
		return []string{"vsr-sttn-auto"}
	case "sttn-det":
		return []string{"vsr-sttn-det", ocr}
	case "lama":
		return []string{"vsr-lama", ocr}
	case "propainter":
		return []string{"vsr-propainter", "vsr-lama", ocr}
	case "opencv":
		return []string{ocr}
	default:
		return nil
	}
}

func subtitleDeviceValid(device string) bool {
	if device == "cpu" || device == "auto" || device == "cuda" {
		return true
	}
	if !strings.HasPrefix(device, "cuda:") {
		return false
	}
	n := strings.TrimPrefix(device, "cuda:")
	value, err := strconv.ParseUint(n, 10, 8)
	return err == nil && strconv.FormatUint(value, 10) == n
}

func subtitleModels(r Resolved, input *runtimejobs.SubtitleRemoveInput) (map[string][]string, error) {
	required := subtitleRequiredModels(input)
	if len(required) == 0 {
		return nil, errSubtitleRemoveBinding
	}
	groups := map[string][]string{}
	seen := map[string]bool{}
	for _, model := range r.Models {
		_, allowed := subtitleModelCounts[model.ModelID]
		if !allowed || !filepath.IsAbs(model.Path) {
			return nil, errSubtitleRemoveBinding
		}
		key := strings.ToLower(filepath.Clean(model.Path))
		if seen[key] {
			return nil, errSubtitleRemoveBinding
		}
		seen[key] = true
		groups[model.ModelID] = append(groups[model.ModelID], model.Path)
	}
	for id, paths := range groups {
		if len(paths) != subtitleModelCounts[id] {
			return nil, errSubtitleRemoveBinding
		}
		sort.Strings(paths)
		groups[id] = paths
	}
	selected := make(map[string][]string, len(required))
	for _, id := range required {
		if len(groups[id]) != subtitleModelCounts[id] {
			return nil, errSubtitleRemoveBinding
		}
		selected[id] = groups[id]
	}
	return selected, nil
}

func (e *Executor) subtitleInput(ctx context.Context, req runtimejobs.Request, dir string) (string, error) {
	src, meta, err := e.assets.Open(ctx, req.TaskID, req.Body.Remove.AssetID)
	if err != nil {
		return "", err
	}
	defer src.Close()
	if meta.Kind != runtimeassets.Video || meta.Width <= 0 || meta.Height <= 0 {
		return "", runtimeassets.ErrInvalid
	}
	n, err := strconv.ParseInt(meta.Bytes, 10, 64)
	if err != nil || n <= 0 || n > 1<<30 {
		return "", runtimeassets.ErrInvalid
	}
	path := filepath.Join(dir, "input.mp4")
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	copied, copyErr := io.Copy(dst, io.LimitReader(timbreContextReader{ctx, src}, n+1))
	err = errors.Join(copyErr, dst.Close())
	if err != nil {
		return "", err
	}
	if copied != n {
		return "", runtimeassets.ErrInvalid
	}
	return path, ctx.Err()
}

func (e *Executor) subtitleOutput(ctx context.Context, req runtimejobs.Request, path string) (runtimejobs.Result, error) {
	empty := runtimejobs.Result{}
	scope, err := safefs.Open(filepath.Dir(path))
	if err != nil {
		return empty, err
	}
	defer scope.Close()
	src, entry, err := scope.OpenFile(filepath.Base(path))
	if err != nil || entry.LinkKind != "none" || entry.Size <= 0 || entry.Size > 1<<30 {
		if src != nil {
			src.Close()
		}
		return empty, runtimeassets.ErrInvalid
	}
	defer src.Close()
	dst, err := e.assets.CreateResult(ctx, req.TaskID, req.SessionID, runtimeassets.Video, entry.Size)
	if err != nil {
		return empty, err
	}
	defer dst.Close()
	copied, err := io.Copy(dst, io.LimitReader(timbreContextReader{ctx, src}, entry.Size+1))
	if err != nil {
		return empty, err
	}
	if copied != entry.Size {
		return empty, runtimeassets.ErrInvalid
	}
	asset, err := e.assets.PublishResult(ctx, req.TaskID, dst)
	if err != nil {
		return empty, err
	}
	meta := asset.Metadata()
	return runtimejobs.Result{Component: req.Body.Component, Video: &runtimejobs.VideoResult{ID: asset.ID(), Bytes: meta.Bytes, SHA256: meta.SHA256}}, nil
}

type subtitleRunnerProgress struct {
	Completed *int `json:"completed"`
	Total     *int `json:"total"`
}

func subtitleProgress(ctx context.Context, proc *runtimeprocess.Process, emit runtimejobs.Emit) error {
	scanner := bufio.NewScanner(proc.Stdout())
	scanner.Buffer(make([]byte, 4096), 64<<10)
	lastCompleted, lastTotal := 0, 0
	seen := false
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var line subtitleRunnerProgress
		if components.StrictJSON(scanner.Bytes(), &line) != nil || line.Completed == nil || line.Total == nil {
			continue // Ordinary stdout logs are not part of the protocol.
		}
		completed, total := *line.Completed, *line.Total
		if completed < 0 || total <= 0 || completed > total || seen && (completed < lastCompleted || total != lastTotal) {
			return errSubtitleRemoveFailed
		}
		if emit != nil {
			if err := emit(runtimejobs.Progress{Stage: runtimejobs.StageRunning, Completed: completed, Total: total}); err != nil {
				return err
			}
		}
		lastCompleted, lastTotal, seen = completed, total, true
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return ctx.Err()
}

func preserveSubtitleDiagnostics(scratch, dir string) {
	for _, item := range []struct{ path, suffix string }{
		{filepath.Join(dir, "job.json"), ".job.json"},
		{filepath.Join(dir, "output.runner.log"), ".runner.log"},
	} {
		source, err := os.Open(item.path)
		if err != nil {
			continue
		}
		target, createErr := os.OpenFile(filepath.Join(scratch, filepath.Base(dir)+item.suffix), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if createErr == nil {
			_, _ = io.Copy(target, io.LimitReader(source, 1<<20))
			_ = target.Close()
		}
		_ = source.Close()
	}
}

func (e *Executor) subtitleRemove(ctx context.Context, req runtimejobs.Request, r Resolved, emit runtimejobs.Emit) (runtimejobs.Result, error) {
	empty := runtimejobs.Result{}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	input := req.Body.Remove
	if req.Binding.Scene != "subtitle.remove" || input == nil {
		return empty, errors.New("center_request_invalid")
	}
	if r.Manifest.ComponentID != "vsr-runner" || r.Manifest.Packaging != "native" || r.Manifest.EntryType != "executable" || components.Validate(r.Manifest) != nil || req.Body.Component.ID != "vsr-runner" || r.Manifest.Version != req.Body.Component.Version {
		return empty, errors.New("center_component_missing")
	}
	supported := false
	for _, protocol := range r.Manifest.Protocols {
		supported = supported || protocol == integration.SubtitleRemoveProtocol
	}
	if !supported || req.Body.Component.Protocol != integration.SubtitleRemoveProtocol || r.Binding.Component != req.Body.Component {
		return empty, errors.New("center_protocol_unsupported")
	}
	if !subtitleDeviceValid(r.Binding.Device) {
		return empty, errSubtitleRemoveBinding
	}
	models, err := subtitleModels(r, input)
	if err != nil {
		return empty, err
	}
	target, err := componentEntryPath(r)
	if err != nil || target != r.Entry.Path() {
		return empty, errors.New("center_component_missing")
	}
	dir, err := os.MkdirTemp(e.scratch, "subtitle-remove-")
	if err != nil {
		return empty, errSubtitleRemoveFailed
	}
	succeeded := false
	defer func() {
		if !succeeded {
			preserveSubtitleDiagnostics(e.scratch, dir)
		}
		_ = os.RemoveAll(dir)
	}()
	inputPath, err := e.subtitleInput(ctx, req, dir)
	if err != nil {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, errSubtitleRemoveFailed
	}
	job := subtitleRunnerJob{Schema: 1, Input: inputPath, Output: filepath.Join(dir, "output.mp4"), InpaintMode: input.InpaintMode, OCRModel: input.OCRModel, Device: r.Binding.Device, BandStart: input.BandStart, Models: models}
	raw, err := json.Marshal(job)
	if err != nil {
		return empty, errSubtitleRemoveFailed
	}
	jobPath := filepath.Join(dir, "job.json")
	if err = os.WriteFile(jobPath, raw, 0600); err != nil {
		return empty, errSubtitleRemoveFailed
	}
	stderrLog, err := os.Create(filepath.Join(dir, "output.runner.log"))
	if err != nil {
		return empty, errSubtitleRemoveFailed
	}
	proc, err := e.supervisor.Start(ctx, r.Entry, runtimeprocess.Options{Args: []string{"--job", jobPath}, MaxStdinBytes: 1, MaxStdoutBytes: 1 << 20, MaxStderrBytes: 1 << 20, BufferBytes: 64 << 10})
	if err != nil {
		_ = stderrLog.Close()
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, errSubtitleRemoveFailed
	}
	defer proc.Close()
	_ = proc.Stdin().Close()
	stderrDone := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(stderrLog, proc.Stderr())
		stderrDone <- errors.Join(copyErr, stderrLog.Close())
	}()
	if emit != nil {
		if err = emit(runtimejobs.Progress{Stage: runtimejobs.StageRunning}); err != nil {
			_ = proc.Close()
			<-stderrDone
			if ctx.Err() != nil {
				return empty, ctx.Err()
			}
			return empty, errSubtitleRemoveFailed
		}
	}
	progressErr := subtitleProgress(ctx, proc, emit)
	if progressErr != nil {
		_ = proc.Close()
	}
	waitErr := proc.Wait()
	stderrErr := <-stderrDone
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if progressErr != nil || waitErr != nil || stderrErr != nil {
		return empty, errSubtitleRemoveFailed
	}
	result, err := e.subtitleOutput(ctx, req, job.Output)
	if err != nil {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, errSubtitleRemoveFailed
	}
	succeeded = true
	return result, nil
}
