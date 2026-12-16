package runtimeadapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aura-bootstrap/fengshen_model_center/internal/bindings"
	"github.com/aura-bootstrap/fengshen_model_center/internal/components"
	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeassets"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimejobs"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeprocess"
)

// The pinned helper is this Go test executable. It implements only the runner
// protocol fixture; no model weights or media tools are opened by these tests.
func init() {
	if len(os.Args) != 3 || os.Args[1] != "--job" || !strings.HasPrefix(filepath.Base(os.Args[0]), "subtitle-") {
		return
	}
	raw, err := os.ReadFile(os.Args[2])
	if err != nil {
		os.Exit(2)
	}
	var job subtitleRunnerJob
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&job) != nil || dec.Decode(&struct{}{}) != io.EOF {
		os.Exit(3)
	}
	if job.Schema != 1 || !filepath.IsAbs(os.Args[2]) || !filepath.IsAbs(job.Input) || !filepath.IsAbs(job.Output) || job.Device != "cpu" {
		os.Exit(4)
	}
	if filepath.Base(job.Input) != "input.mp4" || filepath.Base(job.Output) != "output.mp4" || filepath.Dir(job.Input) != filepath.Dir(job.Output) || filepath.Dir(job.Input) != filepath.Dir(os.Args[2]) {
		os.Exit(5)
	}
	if filepath.Base(os.Args[2]) != "job.json" || job.BandStart < 0 || job.BandStart >= 1 {
		os.Exit(6)
	}
	var files []ModelFile
	for id, paths := range job.Models {
		for _, path := range paths {
			if !filepath.IsAbs(path) {
				os.Exit(7)
			}
			files = append(files, ModelFile{ModelID: id, Path: path})
		}
	}
	if _, err := subtitleModels(Resolved{Models: files}, &runtimejobs.SubtitleRemoveInput{InpaintMode: job.InpaintMode, OCRModel: job.OCRModel}); err != nil {
		os.Exit(8)
	}
	if input, err := os.ReadFile(job.Input); err != nil || !bytes.Equal(input, subtitleTestMP4(640, 360)) {
		os.Exit(9)
	}
	observed, _ := json.Marshal(job)
	if os.WriteFile(filepath.Join(filepath.Dir(os.Args[0]), "observed.json"), observed, 0600) != nil {
		os.Exit(10)
	}
	name := filepath.Base(os.Args[0])
	switch {
	case strings.HasPrefix(name, "subtitle-fail"):
		if os.WriteFile(filepath.Join(filepath.Dir(job.Output), "output.runner.log"), []byte("local runner diagnostic"), 0600) != nil {
			os.Exit(15)
		}
		_, _ = os.Stdout.WriteString("runner secret stdout\n")
		_, _ = os.Stderr.WriteString("runner secret stderr\n")
		os.Exit(23)
	case strings.HasPrefix(name, "subtitle-missing"):
		os.Exit(0)
	case strings.HasPrefix(name, "subtitle-fake"):
		if os.WriteFile(job.Output, []byte("not an MP4"), 0600) != nil {
			os.Exit(11)
		}
		os.Exit(0)
	case strings.HasPrefix(name, "subtitle-regress"):
		_, _ = os.Stdout.WriteString("{\"completed\":2,\"total\":4}\n{\"completed\":1,\"total\":4}\n")
		if os.WriteFile(job.Output, subtitleTestMP4(1280, 720), 0600) != nil {
			os.Exit(11)
		}
		os.Exit(0)
	case strings.HasPrefix(name, "subtitle-wait"):
		_, _ = os.Stdout.WriteString("{\"completed\":1,\"total\":2}\n")
		if os.WriteFile(filepath.Join(filepath.Dir(os.Args[0]), "wait.started"), []byte("started"), 0600) != nil {
			os.Exit(12)
		}
		for {
			time.Sleep(time.Hour)
		}
	case strings.HasPrefix(name, "subtitle-ok"):
		_, _ = os.Stdout.WriteString("ordinary runner log\n")
		_, _ = os.Stdout.WriteString("{\"completed\":2,\"total\":4}\n")
		_, _ = os.Stderr.WriteString("ordinary diagnostic\n")
		_, _ = os.Stdout.WriteString("{\"completed\":4,\"total\":4}\n")
		if os.WriteFile(job.Output, subtitleTestMP4(1280, 720), 0600) != nil {
			os.Exit(13)
		}
		os.Exit(0)
	default:
		os.Exit(14)
	}
}

func TestSubtitleModelsModeAndOCRComposition(t *testing.T) {
	root := t.TempDir()
	all := []ModelFile{
		{ModelID: "vsr-sttn-auto", Path: filepath.Join(root, "auto", "sttn-auto.ts")},
		{ModelID: "vsr-sttn-det", Path: filepath.Join(root, "det", "sttn-det.ts")},
		{ModelID: "vsr-lama", Path: filepath.Join(root, "lama", "big-lama.pt")},
		{ModelID: "vsr-propainter", Path: filepath.Join(root, "propainter", "ProPainter.ts")},
		{ModelID: "vsr-propainter", Path: filepath.Join(root, "propainter", "raft-things.ts")},
		{ModelID: "vsr-propainter", Path: filepath.Join(root, "propainter", "recurrent_flow_completion.ts")},
	}
	for _, ocr := range []string{"pp-ocrv5-mobile", "pp-ocrv5-server"} {
		all = append(all, ModelFile{ModelID: ocr, Path: filepath.Join(root, ocr, "inference.onnx")})
	}
	for _, mode := range []string{"sttn-auto", "sttn-det", "lama", "propainter", "opencv"} {
		for _, ocr := range []string{"PP_OCRv5_MOBILE", "PP_OCRv5_SERVER"} {
			t.Run(mode+"/"+ocr, func(t *testing.T) {
				got, err := subtitleModels(Resolved{Models: all}, &runtimejobs.SubtitleRemoveInput{InpaintMode: mode, OCRModel: ocr})
				if err != nil {
					t.Fatal(err)
				}
				required := subtitleRequiredModels(&runtimejobs.SubtitleRemoveInput{InpaintMode: mode, OCRModel: ocr})
				for _, id := range required {
					if len(got[id]) == 0 {
						t.Fatalf("required model %s omitted: %#v", id, got)
					}
					if !sort.StringsAreSorted(got[id]) {
						t.Fatalf("paths not sorted for %s", id)
					}
				}
				if len(got) != len(required) {
					t.Fatalf("models = %#v, want exactly %#v", got, required)
				}
				for id := range got {
					found := false
					for _, wanted := range required {
						found = found || id == wanted
					}
					if !found {
						t.Fatalf("unrequired model %s in %#v", id, got)
					}
				}
			})
		}
	}
	for _, tc := range []struct{ mode, ocr, missing string }{
		{"sttn-auto", "PP_OCRv5_MOBILE", "vsr-sttn-auto"},
		{"sttn-det", "PP_OCRv5_SERVER", "vsr-sttn-det"},
		{"sttn-det", "PP_OCRv5_SERVER", "pp-ocrv5-server"},
		{"lama", "PP_OCRv5_MOBILE", "vsr-lama"},
		{"lama", "PP_OCRv5_MOBILE", "pp-ocrv5-mobile"},
		{"propainter", "PP_OCRv5_SERVER", "vsr-propainter"},
		{"propainter", "PP_OCRv5_SERVER", "vsr-lama"},
		{"opencv", "PP_OCRv5_MOBILE", "pp-ocrv5-mobile"},
	} {
		var incomplete []ModelFile
		for _, file := range all {
			if file.ModelID != tc.missing {
				incomplete = append(incomplete, file)
			}
		}
		if _, err := subtitleModels(Resolved{Models: incomplete}, &runtimejobs.SubtitleRemoveInput{InpaintMode: tc.mode, OCRModel: tc.ocr}); err == nil || err.Error() != "center_model_incompatible" {
			t.Errorf("%s missing %s: %v", tc.mode, tc.missing, err)
		}
	}
	// A partial optional suite is never silently treated as bound.
	partial := append([]ModelFile(nil), all...)
	partial = partial[:len(partial)-1]
	if _, err := subtitleModels(Resolved{Models: partial}, &runtimejobs.SubtitleRemoveInput{InpaintMode: "opencv", OCRModel: "PP_OCRv5_SERVER"}); err == nil || err.Error() != "center_model_incompatible" {
		t.Fatalf("partial OCR accepted: %v", err)
	}
	if _, err := subtitleModels(Resolved{Models: append(all, ModelFile{ModelID: "unexpected", Path: filepath.Join(root, "x")})}, &runtimejobs.SubtitleRemoveInput{InpaintMode: "opencv", OCRModel: "PP_OCRv5_MOBILE"}); err == nil || err.Error() != "center_model_incompatible" {
		t.Fatalf("unexpected model accepted: %v", err)
	}
}

func TestSubtitleRunnerSuccessJobAndProgress(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows owned process contract")
	}
	e, store, req, resolved := subtitleTestExecution(t, "ok")
	defer store.Close()
	var release int
	resolved.Release = func() { release++ }
	e.resolve = func(context.Context, integration.ExecutionBindingRef, integration.ExecutionComponentRef) (Resolved, error) {
		return resolved, nil
	}
	var mu sync.Mutex
	var progress []runtimejobs.Progress
	result, err := e.Execute(context.Background(), req, func(p runtimejobs.Progress) error {
		mu.Lock()
		progress = append(progress, p)
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if release != 1 {
		t.Fatalf("release count = %d", release)
	}
	if result.Video == nil || result.Video.ID == "" || result.Video.Bytes == "" || len(result.Video.SHA256) != 64 || result.Items != nil || result.Media != nil || result.Rewrite != nil || result.Face != "" || result.Events != nil || result.Stream != nil {
		t.Fatalf("unexpected result: %#v", result)
	}
	file, meta, err := store.Download(context.Background(), req.TaskID, result.Video.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if meta.Kind != runtimeassets.Video || meta.Width != 1280 || meta.Height != 720 || !bytes.Equal(data, subtitleTestMP4(1280, 720)) {
		t.Fatalf("unexpected published video: kind=%s %dx%d", meta.Kind, meta.Width, meta.Height)
	}
	mu.Lock()
	gotProgress := append([]runtimejobs.Progress(nil), progress...)
	mu.Unlock()
	if len(gotProgress) != 3 || gotProgress[0].Stage != runtimejobs.StageRunning || gotProgress[0].Total != 0 || gotProgress[1].Completed != 2 || gotProgress[1].Total != 4 || gotProgress[2].Completed != 4 || gotProgress[2].Total != 4 {
		t.Fatalf("progress = %#v", gotProgress)
	}
	observed, err := os.ReadFile(filepath.Join(resolved.ComponentRoot, "observed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var job subtitleRunnerJob
	if json.Unmarshal(observed, &job) != nil {
		t.Fatal("invalid observed job")
	}
	if job.Schema != 1 || job.InpaintMode != "lama" || job.OCRModel != "PP_OCRv5_SERVER" || job.BandStart != .58 || job.Device != "cpu" {
		t.Fatalf("job = %#v", job)
	}
	if len(job.Models["vsr-lama"]) != 1 || len(job.Models["pp-ocrv5-server"]) != 1 || len(job.Models["vsr-sttn-auto"]) != 0 {
		t.Fatalf("models = %#v", job.Models)
	}
}

func TestSubtitleRunnerRequiresNativePackaging(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows owned process contract")
	}
	e, store, req, resolved := subtitleTestExecution(t, "ok")
	defer store.Close()
	resolved.Manifest.Packaging = "pyinstaller-onedir"
	if _, err := e.subtitleRemove(context.Background(), req, resolved, nil); err == nil || err.Error() != "center_component_missing" {
		t.Fatalf("Python packaging accepted: %v", err)
	}
}

func TestSubtitleRunnerFailuresAreOpaque(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows owned process contract")
	}
	for _, mode := range []string{"fail", "missing", "fake", "regress"} {
		t.Run(mode, func(t *testing.T) {
			e, store, req, resolved := subtitleTestExecution(t, mode)
			defer store.Close()
			_, err := e.subtitleRemove(context.Background(), req, resolved, nil)
			if err == nil || err.Error() != "subtitle_remove_failed" {
				t.Fatalf("error = %v", err)
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "runner") {
				t.Fatalf("runner detail leaked: %v", err)
			}
			entries, readErr := os.ReadDir(e.scratch)
			if readErr != nil {
				t.Fatal(readErr)
			}
			diagnostics := map[string]string{}
			for _, entry := range entries {
				data, err := os.ReadFile(filepath.Join(e.scratch, entry.Name()))
				if err != nil || !strings.HasSuffix(entry.Name(), ".job.json") && !strings.HasSuffix(entry.Name(), ".runner.log") {
					t.Fatalf("unexpected scratch entry %v: %v", entry, err)
				}
				diagnostics[entry.Name()] = string(data)
			}
			if len(diagnostics) != 1 && mode != "fail" || len(diagnostics) != 2 && mode == "fail" {
				t.Fatalf("diagnostics=%v", diagnostics)
			}
			if mode == "fail" {
				found := false
				for name, data := range diagnostics {
					if strings.HasSuffix(name, ".runner.log") {
						found = data == "local runner diagnostic"
					}
				}
				if !found {
					t.Fatalf("runner diagnostic not retained: %v", diagnostics)
				}
			}
		})
	}
}

func TestSubtitleRunnerCancellationAndExecutorClose(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows owned process contract")
	}
	for _, closeCenter := range []bool{false, true} {
		name := "cancel"
		if closeCenter {
			name = "close"
		}
		t.Run(name, func(t *testing.T) {
			e, store, req, resolved := subtitleTestExecution(t, "wait")
			defer store.Close()
			e.resolve = func(context.Context, integration.ExecutionBindingRef, integration.ExecutionComponentRef) (Resolved, error) {
				return resolved, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				_, err := e.Execute(ctx, req, nil)
				done <- err
			}()
			waitForSubtitleFile(t, filepath.Join(resolved.ComponentRoot, "wait.started"))
			start := time.Now()
			if closeCenter {
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error = %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("runner did not terminate")
			}
			if time.Since(start) > 10*time.Second {
				t.Fatal("termination did not wait promptly for the process")
			}
			cancel()
		})
	}
}

func subtitleTestExecution(t *testing.T, mode string) (*Executor, *runtimeassets.Store, runtimejobs.Request, Resolved) {
	t.Helper()
	store, err := runtimeassets.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := newShimTestExecutor(t, store)
	componentRoot := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	entryPath := filepath.Join(componentRoot, "subtitle-"+mode+".exe")
	if os.WriteFile(entryPath, data, 0700) != nil {
		t.Fatal("copy helper failed")
	}
	hash := sha256.Sum256(data)
	component := integration.ExecutionComponentRef{ID: "vsr-runner", Version: "contract-v1", Protocol: integration.SubtitleRemoveProtocol}
	bindingRef := integration.ExecutionBindingRef{Scene: "subtitle.remove", Revision: 1, SHA256: strings.Repeat("b", 64)}
	manifest := components.Manifest{
		Schema: 1, ComponentID: component.ID, Version: component.Version,
		OS: "windows", Arch: "amd64", EntryType: "executable", Entry: filepath.Base(entryPath),
		Packaging: "native", Protocols: []string{component.Protocol},
		Files: []components.File{{Path: filepath.Base(entryPath), Bytes: strconv.Itoa(len(data)), SHA256: hex.EncodeToString(hash[:])}},
	}
	entry, err := runtimeprocess.VerifyBinary(entryPath, hex.EncodeToString(hash[:]), component.ID+"/"+component.Version, bindingRef.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	modelRoot := t.TempDir()
	models := []ModelFile{
		{ModelID: "vsr-lama", Path: filepath.Join(modelRoot, "lama", "big-lama.pt")},
		{ModelID: "vsr-sttn-auto", Path: filepath.Join(modelRoot, "auto", "sttn-auto.ts")},
		{ModelID: "pp-ocrv5-server", Path: filepath.Join(modelRoot, "ocr", "inference.onnx")},
	}
	resolved := Resolved{
		Binding:  bindings.Binding{Ref: bindingRef, Component: component, Device: "cpu"},
		Manifest: manifest, ComponentRoot: componentRoot, Entry: entry, Models: models,
	}
	req := runtimejobs.Request{
		JobID: "job", TaskID: "task", SessionID: "session", Binding: bindingRef,
		Body: runtimejobs.Body{Component: component, Remove: &runtimejobs.SubtitleRemoveInput{InpaintMode: "lama", OCRModel: "PP_OCRv5_SERVER", BandStart: .58}},
	}
	video := subtitleTestMP4(640, 360)
	asset, err := store.Upload(context.Background(), req.TaskID, req.SessionID, runtimeassets.Video, int64(len(video)), bytes.NewReader(video))
	if err != nil {
		t.Fatal(err)
	}
	req.Body.Remove.AssetID = asset.ID()
	return e, store, req, resolved
}

func waitForSubtitleFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func subtitleTestMP4(width, height int) []byte {
	box := func(kind string, payload []byte) []byte {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out, uint32(len(out)))
		copy(out[4:8], kind)
		copy(out[8:], payload)
		return out
	}
	tkhd := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhd[76:80], uint32(width)<<16)
	binary.BigEndian.PutUint32(tkhd[80:84], uint32(height)<<16)
	moov := box("moov", box("trak", box("tkhd", tkhd)))
	ftyp := box("ftyp", []byte("isom\x00\x00\x00\x00isom"))
	mdat := box("mdat", []byte("controlled fake video payload"))
	out := append(ftyp, moov...)
	out = append(out, mdat...)
	return out
}

func TestSubtitleDeviceValidation(t *testing.T) {
	for _, device := range []string{"cpu", "auto", "cuda", "cuda:0", "cuda:255"} {
		if !subtitleDeviceValid(device) {
			t.Errorf("valid device rejected: %s", device)
		}
	}
	for _, device := range []string{"", "gpu", "cuda:", "cuda:-1", "cuda:256", "cuda:01", "cpu;rm"} {
		if subtitleDeviceValid(device) {
			t.Errorf("invalid device accepted: %s", device)
		}
	}
}
