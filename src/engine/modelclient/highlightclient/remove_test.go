package highlightclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	integration "fengshen-slicer/engine/modelclient"
)

func testMP4() []byte {
	box := func(kind string, payload []byte) []byte {
		out := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(out, uint32(len(out)))
		copy(out[4:8], kind)
		copy(out[8:], payload)
		return out
	}
	var out []byte
	out = append(out, box("ftyp", []byte("isom\x00\x00\x00\x00isom"))...)
	out = append(out, box("moov", []byte{0, 0, 0, 0})...)
	out = append(out, box("mdat", []byte{1, 2, 3, 4})...)
	return out
}

func setupRemove(t *testing.T) (*Client, *fakeRuntime, string, string) {
	t.Helper()
	client, runtime, _ := setup(t, integration.SceneSubtitleRemove, "vsr-runner")
	binding := client.bindings[bindingKey(integration.SceneSubtitleRemove, "vsr-runner")]
	binding.Component.Protocol = integration.SubtitleRemoveProtocol
	client.bindings[bindingKey(integration.SceneSubtitleRemove, "vsr-runner")] = binding
	raw := testMP4()
	digest := sha256.Sum256(raw)
	runtime.result = integration.RuntimeResult{Component: binding.Component, Video: &integration.RuntimeVideoResult{ID: "video", Bytes: strconv.Itoa(len(raw)), SHA256: hex.EncodeToString(digest[:])}}
	runtime.downloadResult = raw
	dir := t.TempDir()
	input := filepath.Join(dir, "input.mp4")
	if err := os.WriteFile(input, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return client, runtime, input, filepath.Join(dir, "output.mp4")
}

func TestRemoveVideoUsesDurableRuntimeLifecycle(t *testing.T) {
	client, runtime, input, output := setupRemove(t)
	runtime.events = []integration.RuntimeEvent{{Progress: &integration.RuntimeProgress{Stage: "loading", Completed: 1, Total: 2}}, {Progress: &integration.RuntimeProgress{Stage: "running", Completed: 2, Total: 2}}}
	var progress []float64
	if err := validateMP4File(input, int64(len(testMP4())), ""); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if err := client.RemoveVideo(context.Background(), input, output, "sttn-auto", "PP_OCRv5_SERVER", .75, func(value float64) error {
		progress = append(progress, value)
		return nil
	}); err != nil {
		t.Fatalf("%v calls=%v body=%+v result=%+v", err, runtime.calls, runtime.body, runtime.result)
	}
	if !reflect.DeepEqual(progress, []float64{.5, 1}) {
		t.Fatalf("progress = %v", progress)
	}
	if runtime.mime != "video/mp4" || !bytes.Equal(runtime.uploaded, testMP4()) {
		t.Fatal("unexpected video upload")
	}
	if runtime.body.Remove == nil || runtime.body.Remove.InpaintMode != "sttn-auto" || runtime.body.Remove.OCRModel != "PP_OCRv5_SERVER" || runtime.body.Remove.BandStart != .75 {
		t.Fatalf("body = %+v", runtime.body)
	}
	wantCalls := []string{"upload", "submit", "events", "query", "result", "download", "ack"}
	if !reflect.DeepEqual(runtime.calls, wantCalls) {
		t.Fatalf("calls = %v", runtime.calls)
	}
	got, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(got, testMP4()) {
		t.Fatalf("output invalid: %v", err)
	}
	identity := client.SubtitleRemoveIdentity()
	if identity == "" {
		t.Fatal("missing remove identity")
	}
	binding := client.bindings[bindingKey(integration.SceneSubtitleRemove, "vsr-runner")]
	binding.Component.ManifestSHA256 = strings.Repeat("c", 64)
	client.bindings[bindingKey(integration.SceneSubtitleRemove, "vsr-runner")] = binding
	if client.SubtitleRemoveIdentity() == identity {
		t.Fatal("component manifest not included in identity")
	}
}

func TestRemoveVideoRejectsBadDownloadBeforeAck(t *testing.T) {
	client, runtime, input, output := setupRemove(t)
	runtime.downloadResult = append([]byte(nil), testMP4()...)
	runtime.downloadResult[len(runtime.downloadResult)-1]++
	err := client.RemoveVideo(context.Background(), input, output, "lama", "PP_OCRv5_MOBILE", .5, nil)
	if err == nil {
		t.Fatal("expected bad download rejection")
	}
	for _, call := range runtime.calls {
		if call == "ack" {
			t.Fatal("acknowledged rejected output")
		}
	}
	if _, statErr := os.Stat(output); !os.IsNotExist(statErr) {
		t.Fatal("bad output was retained")
	}
}

func TestRemoveVideoFailureCodeAndInvalidOptions(t *testing.T) {
	client, _, input, output := setupRemove(t)
	if err := client.RemoveVideo(context.Background(), input, output, "unknown", "PP_OCRv5_SERVER", .5, nil); err == nil {
		t.Fatal("expected invalid mode")
	}
	failure := newJobFailure("failed", "subtitle_remove_failed")
	var coded interface{ FailureCode() string }
	if !errors.As(failure, &coded) || coded.FailureCode() != "subtitle_remove_failed" {
		t.Fatal("remove failure code was not preserved")
	}
}
