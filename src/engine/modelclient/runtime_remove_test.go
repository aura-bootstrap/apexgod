package modelclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func removeRuntimeComponent() ExecutionComponentRef {
	return ExecutionComponentRef{ID: "vsr-runner", Version: "v1", ManifestSHA256: strings.Repeat("b", 64), Protocol: SubtitleRemoveProtocol}
}

func removeRuntimeBinding() ExecutionBindingRef {
	return ExecutionBindingRef{Scene: SceneSubtitleRemove, Revision: 1, SHA256: strings.Repeat("a", 64)}
}

func TestRuntimeRemoveBodyMatrixAndResult(t *testing.T) {
	component := removeRuntimeComponent()
	binding := removeRuntimeBinding()
	for _, mode := range []string{"sttn-auto", "sttn-det", "lama", "propainter", "opencv"} {
		for _, ocr := range []string{"PP_OCRv5_MOBILE", "PP_OCRv5_SERVER"} {
			t.Run(mode+"/"+ocr, func(t *testing.T) {
				body := RuntimeBody{Component: component, Remove: &RuntimeRemoveInput{AssetID: "asset", InpaintMode: mode, OCRModel: ocr, BandStart: .75}}
				if !body.validate(SceneSubtitleRemove) {
					t.Fatal("valid remove body rejected")
				}
				result := RuntimeResult{Component: component, Video: &RuntimeVideoResult{ID: "video", Bytes: "44", SHA256: strings.Repeat("c", 64)}}
				if !result.validate(runtimeValidationRequest{Binding: binding, Body: body}) {
					t.Fatal("valid video result rejected")
				}
				frozen, _ := json.Marshal(struct {
					Binding ExecutionBindingRef
					Body    RuntimeBody
				}{binding, body})
				digest := sha256.Sum256(frozen)
				now := time.Now().UTC()
				completion := RuntimeCompletion{
					Snapshot: RuntimeSnapshot{ID: "job", SessionID: "session", TaskID: "task", RequestID: "request", Binding: binding, BodySHA256: hex.EncodeToString(digest[:]), State: "succeeded", CreatedAt: now, FinishedAt: now.Add(time.Second), Cursor: 1},
					Body:     body, Result: result,
				}
				if err := completion.Validate(); err != nil {
					t.Fatalf("completion rejected: %v", err)
				}
			})
		}
	}
	body := RuntimeBody{Component: component, Remove: &RuntimeRemoveInput{AssetID: "asset", InpaintMode: "unknown", OCRModel: "PP_OCRv5_SERVER", BandStart: .75}}
	if body.validate(SceneSubtitleRemove) {
		t.Fatal("unknown inpaint mode accepted")
	}
	body.Remove.InpaintMode = "lama"
	body.Remove.OCRModel = "other"
	if body.validate(SceneSubtitleRemove) {
		t.Fatal("unknown OCR model accepted")
	}
}

func runtimeRemoveMP4() []byte {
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

func TestRuntimeVideoUploadMetadata(t *testing.T) {
	raw := runtimeRemoveMP4()
	for _, test := range []struct {
		name    string
		kind    string
		wantErr bool
	}{{"video", "video", false}, {"wrong_kind", "wav", true}} {
		t.Run(test.name, func(t *testing.T) {
			var contentType string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				contentType = r.Header.Get("Content-Type")
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, raw) {
					t.Error("upload bytes changed")
				}
				digest := sha256.Sum256(body)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(RuntimeAsset{ID: "asset", Metadata: RuntimeAssetMetadata{Kind: test.kind, Bytes: strconv.Itoa(len(body)), SHA256: hex.EncodeToString(digest[:])}})
			}))
			defer server.Close()
			shared, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			runtime := NewRuntimeClient(shared)
			defer runtime.CloseIdleConnections()
			session := &RuntimeSessionHandle{grant: SessionScope{SessionID: "session", TaskID: "task", Bindings: []ExecutionBindingRef{removeRuntimeBinding()}}}
			asset, err := runtime.Upload(context.Background(), session, "video/mp4", int64(len(raw)), bytes.NewReader(raw))
			if (err != nil) != test.wantErr {
				t.Fatalf("upload asset=%+v err=%v", asset, err)
			}
			if contentType != "video/mp4" {
				t.Fatalf("Content-Type = %q", contentType)
			}
		})
	}
}

func TestRuntimeDownloadMP4ValidatesAndAtomicallyPublishes(t *testing.T) {
	for _, test := range []struct {
		name        string
		resultID    string
		contentType string
		corruptBody bool
		shortBody   bool
		wantErr     bool
	}{
		{name: "success", resultID: "video", contentType: "video/mp4"},
		{name: "result_identity", resultID: "other", contentType: "video/mp4", wantErr: true},
		{name: "content_type", resultID: "video", contentType: "audio/wav", wantErr: true},
		{name: "body_hash", resultID: "video", contentType: "video/mp4", corruptBody: true, wantErr: true},
		{name: "short_body", resultID: "video", contentType: "video/mp4", shortBody: true, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := runtimeRemoveMP4()
			digest := sha256.Sum256(raw)
			binding := removeRuntimeBinding()
			component := removeRuntimeComponent()
			body := RuntimeBody{Component: component, Remove: &RuntimeRemoveInput{AssetID: "asset", InpaintMode: "sttn-auto", OCRModel: "PP_OCRv5_SERVER", BandStart: .75}}
			frozen, _ := json.Marshal(struct {
				Binding ExecutionBindingRef
				Body    RuntimeBody
			}{binding, body})
			bodyDigest := sha256.Sum256(frozen)
			now := time.Now().UTC()
			snapshot := RuntimeSnapshot{ID: "job", SessionID: "session", TaskID: "task", RequestID: "request", Binding: binding, BodySHA256: hex.EncodeToString(bodyDigest[:]), State: "succeeded", CreatedAt: now, FinishedAt: now.Add(time.Second), Cursor: 1}
			result := RuntimeResult{Component: component, Video: &RuntimeVideoResult{ID: test.resultID, Bytes: strconv.Itoa(len(raw)), SHA256: hex.EncodeToString(digest[:])}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/runtime/jobs/job":
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(snapshot)
				case "/api/runtime/jobs/job/results/job":
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(result)
				case "/api/runtime/jobs/job/results/video":
					w.Header().Set("Content-Type", test.contentType)
					w.Header().Set("X-Content-SHA256", hex.EncodeToString(digest[:]))
					w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
					served := raw
					if test.corruptBody {
						served = append([]byte(nil), raw...)
						served[len(served)-1]++
					}
					if test.shortBody {
						served = served[:len(served)-1]
					}
					_, _ = w.Write(served)
				default:
					http.Error(w, fmt.Sprintf("unexpected %s", r.URL.Path), http.StatusNotFound)
				}
			}))
			defer server.Close()
			shared, err := New(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			runtime := NewRuntimeClient(shared)
			defer runtime.CloseIdleConnections()
			session := &RuntimeSessionHandle{grant: SessionScope{SessionID: "session", TaskID: "task", Bindings: []ExecutionBindingRef{binding}}}
			job := &RuntimeJob{snapshot: snapshot, body: body}
			target := filepath.Join(t.TempDir(), "result.mp4")
			if err = os.WriteFile(target, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			err = runtime.DownloadMP4(context.Background(), session, job, "video", target)
			if (err != nil) != test.wantErr {
				t.Fatalf("download err=%v", err)
			}
			got, readErr := os.ReadFile(target)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if test.wantErr && string(got) != "old" {
				t.Fatal("invalid download replaced destination")
			}
			if !test.wantErr && !bytes.Equal(got, raw) {
				t.Fatal("valid download did not publish result")
			}
		})
	}
}
