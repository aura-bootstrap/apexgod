package runtimehttp

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimejobs"
)

func videoTestBox(typ string, payload ...[]byte) []byte {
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

func mp4() []byte {
	track := make([]byte, 84)
	binary.BigEndian.PutUint32(track[76:80], 640<<16)
	binary.BigEndian.PutUint32(track[80:84], 360<<16)
	return bytes.Join([][]byte{
		videoTestBox("ftyp", []byte("isom"), make([]byte, 4), []byte("isom"), []byte("mp42")),
		videoTestBox("moov", videoTestBox("trak", videoTestBox("tkhd", track))),
		videoTestBox("mdat", []byte{1, 2, 3}),
	}, nil)
}

func TestVideoUploadSubmitAndDownload(t *testing.T) {
	h, auth, executor, _ := setup(t)
	executor.video = true
	data := mp4()
	uploaded := request(h, "POST", integration.RuntimeAssetsPath, "video/mp4", data)
	if uploaded.Code != 201 {
		t.Fatalf("video upload %d %s", uploaded.Code, uploaded.Body)
	}
	var asset struct {
		ID       string `json:"asset_id"`
		Metadata struct {
			Kind   string `json:"kind"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(uploaded.Body.Bytes(), &asset); err != nil || asset.Metadata.Kind != "video" || asset.Metadata.Width != 640 || asset.Metadata.Height != 360 {
		t.Fatalf("bad upload response %+v %v", asset, err)
	}
	bad := request(h, "POST", integration.RuntimeAssetsPath, "video/mp4", append(append([]byte{}, data...), 0))
	if bad.Code != 422 {
		t.Fatalf("malformed video accepted: %d %s", bad.Code, bad.Body)
	}
	auth.mu.Lock()
	auth.grant.Bindings[0].Scene = "subtitle.remove"
	auth.mu.Unlock()
	snapshot := submit(t, h, payload(auth, asset.ID))
	<-executor.start
	executor.release <- struct{}{}
	terminal := waitTerminal(t, h, snapshot)
	if terminal.State != runtimejobs.Succeeded {
		t.Fatalf("video job failed: %+v", terminal)
	}
	resultResponse := request(h, "GET", integration.RuntimeJobsPath+"/"+snapshot.ID+"/results/"+snapshot.ID, "", nil)
	if resultResponse.Code != 200 {
		t.Fatalf("result %d %s", resultResponse.Code, resultResponse.Body)
	}
	var result runtimejobs.Result
	if err := json.Unmarshal(resultResponse.Body.Bytes(), &result); err != nil || result.Video == nil {
		t.Fatalf("missing video result: %+v %v", result, err)
	}
	download := request(h, "GET", integration.RuntimeJobsPath+"/"+snapshot.ID+"/results/"+result.Video.ID, "", nil)
	if download.Code != 200 || download.Header().Get("Content-Type") != "video/mp4" || download.Header().Get("X-Content-SHA256") != result.Video.SHA256 || !bytes.Equal(download.Body.Bytes(), data) {
		t.Fatalf("bad video download: %d %s", download.Code, download.Header())
	}
}
