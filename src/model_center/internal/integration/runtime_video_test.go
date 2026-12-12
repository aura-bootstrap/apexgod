package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func clientVideoBox(typ string, payload ...[]byte) []byte {
	n := 8
	for _, p := range payload {
		n += len(p)
	}
	b := make([]byte, n)
	binary.BigEndian.PutUint32(b, uint32(n))
	copy(b[4:8], typ)
	pos := 8
	for _, p := range payload {
		copy(b[pos:], p)
		pos += len(p)
	}
	return b
}

func clientMP4() []byte {
	track := make([]byte, 84)
	binary.BigEndian.PutUint32(track[76:80], 1920<<16)
	binary.BigEndian.PutUint32(track[80:84], 1080<<16)
	return bytes.Join([][]byte{
		clientVideoBox("ftyp", []byte("isom"), make([]byte, 4), []byte("isom"), []byte("mp42")),
		clientVideoBox("moov", clientVideoBox("trak", clientVideoBox("tkhd", track))),
		clientVideoBox("mdat", []byte{1, 2, 3}),
	}, nil)
}

func TestRuntimeClientVideoUploadAndDownload(t *testing.T) {
	binding := ExecutionBindingRef{Scene: "subtitle.remove", Revision: 1, SHA256: string(bytes.Repeat([]byte{'a'}, 64))}
	component := ExecutionComponentRef{ID: "vsr-runner", Version: "v1", ManifestSHA256: string(bytes.Repeat([]byte{'b'}, 64)), Protocol: SubtitleRemoveProtocol}
	body := RuntimeBody{Component: component, Remove: &RuntimeSubtitleRemoveInput{AssetID: "input", InpaintMode: "opencv", OCRModel: "PP_OCRv5_SERVER", BandStart: .58}}
	data := clientMP4()
	sum := sha256.Sum256(data)
	result := RuntimeResult{Component: component, Video: &RuntimeVideoResult{ID: "video-1", Bytes: strconv.Itoa(len(data)), SHA256: hex.EncodeToString(sum[:])}}
	var snapshot RuntimeSnapshot
	client, _ := fakeCenter(t, func(mux *http.ServeMux) {
		mux.HandleFunc(RuntimeAssetsPath, func(w http.ResponseWriter, r *http.Request) {
			defer r.Body.Close()
			raw, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(raw, data) || r.Header.Get("Content-Type") != "video/mp4" {
				t.Error("bad upload request")
			}
			digest := sha256.Sum256(raw)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(RuntimeAsset{ID: "input", Metadata: RuntimeAssetMetadata{Kind: "video", Bytes: strconv.Itoa(len(raw)), SHA256: hex.EncodeToString(digest[:]), Width: 1920, Height: 1080}})
		})
		mux.HandleFunc(RuntimeJobsPath, func(w http.ResponseWriter, r *http.Request) {
			var envelope struct {
				RequestID string              `json:"request_id"`
				Binding   ExecutionBindingRef `json:"binding"`
				Body      RuntimeBody         `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&envelope)
			frozen, _ := json.Marshal(struct {
				Binding ExecutionBindingRef
				Body    RuntimeBody
			}{envelope.Binding, envelope.Body})
			digest := sha256.Sum256(frozen)
			now := time.Now().UTC()
			snapshot = RuntimeSnapshot{ID: "job-1", SessionID: r.Header.Get(RuntimeSessionHeader), TaskID: r.Header.Get(RuntimeTaskHeader), RequestID: envelope.RequestID, Binding: binding, BodySHA256: hex.EncodeToString(digest[:]), State: "queued", CreatedAt: now, Cursor: 1}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(snapshot)
		})
		mux.HandleFunc(RuntimeJobsPath+"/job-1", func(w http.ResponseWriter, r *http.Request) {
			terminal := snapshot
			terminal.State = "succeeded"
			terminal.FinishedAt = terminal.CreatedAt.Add(time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(terminal)
		})
		mux.HandleFunc(RuntimeJobsPath+"/job-1/results/job-1", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(result)
		})
		mux.HandleFunc(RuntimeJobsPath+"/job-1/results/video-1", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("X-Content-SHA256", result.Video.SHA256)
			_, _ = w.Write(data)
		})
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := client.OpenRuntimeSession(ctx, "task", []string{binding.Scene}, []ExecutionBindingRef{binding})
	if err != nil {
		t.Fatal(err)
	}
	runtime := NewRuntimeClient(client)
	asset, err := runtime.Upload(ctx, session, "video/mp4", int64(len(data)), bytes.NewReader(data))
	if err != nil || asset.Metadata.Kind != "video" {
		t.Fatalf("upload: %+v %v", asset, err)
	}
	job, err := runtime.Submit(ctx, session, "request-1", binding, body)
	if err != nil {
		t.Fatal(err)
	}
	var downloaded bytes.Buffer
	if err = runtime.DownloadVideo(ctx, session, job, "video-1", &downloaded); err != nil || !bytes.Equal(downloaded.Bytes(), data) {
		t.Fatalf("download: %v", err)
	}
	data = append(append([]byte{}, data...), 0)
	sum = sha256.Sum256(data)
	result.Video.Bytes = strconv.Itoa(len(data))
	result.Video.SHA256 = hex.EncodeToString(sum[:])
	downloaded.Reset()
	if err = runtime.DownloadVideo(ctx, session, job, "video-1", &downloaded); err == nil || downloaded.Len() != 0 {
		t.Fatal("client accepted malformed MP4")
	}
}
