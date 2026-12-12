package runtimeassets

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func wav() []byte {
	b := make([]byte, 48)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], 40)
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 16000)
	binary.LittleEndian.PutUint32(b[28:], 32000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], 4)
	return b
}
func TestRoundTrip(t *testing.T) {
	s, e := New(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	b := wav()
	a, e := s.Upload(ctx, "task", "session", WAV, int64(len(b)), bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	f, m, e := s.Open(ctx, "task", a.ID())
	if e != nil {
		t.Fatal(e)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(got, b) || m.Bytes != "48" || m.SampleRate != 16000 || m.Channels != 1 || len(m.SHA256) != 64 {
		t.Fatalf("bad metadata: %+v", m)
	}
	if _, _, e = s.Open(ctx, "other", a.ID()); e == nil {
		t.Fatal("cross task")
	}
	r, e := s.CreateResult(ctx, "task", "session", WAV, 48)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Write(b); e != nil {
		t.Fatal(e)
	}
	out, e := s.PublishResult(ctx, "task", r)
	if e != nil {
		t.Fatal(e)
	}
	d, _, e := s.Download(ctx, "task", out.ID())
	if e != nil {
		t.Fatal(e)
	}
	d.Close()
	if _, _, e = s.Download(ctx, "other", out.ID()); e == nil {
		t.Fatal("cross result")
	}
	if _, _, e = s.Download(ctx, "task", a.ID()); e == nil {
		t.Fatal("input download")
	}
	if e = s.ReleaseSession("session"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.Open(ctx, "task", a.ID()); e == nil {
		t.Fatal("released")
	}
}
func TestRejectAndRollback(t *testing.T) {
	s, e := newWithLimits(t.TempDir(), limits{wav: 64, image: 64, json: 64, video: 64, total: 64, items: 1})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	b := wav()
	ctx := context.Background()
	for _, bad := range [][]byte{[]byte("RIFFfake"), b[:47], append(append([]byte{}, b...), 0)} {
		if _, e = s.Upload(ctx, "t", "s", WAV, 48, bytes.NewReader(bad)); e == nil {
			t.Fatal("accepted corrupt")
		}
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = s.Upload(c, "t", "s", WAV, 48, bytes.NewReader(b)); e == nil {
		t.Fatal("cancelled")
	}
	if _, e = s.Upload(ctx, "t", "s", WAV, 48, bytes.NewReader(b)); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Upload(ctx, "t", "s", WAV, 48, bytes.NewReader(b)); e == nil {
		t.Fatal("quota")
	}
	if _, e = s.PublishResult(ctx, "t", &ResultFile{}); e == nil {
		t.Fatal("unowned result")
	}
	if _, _, e = s.Download(ctx, "t", "../../go.mod"); e == nil {
		t.Fatal("path injection")
	}
}
func mp4TestBox(typ string, payload ...[]byte) []byte {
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
	binary.BigEndian.PutUint32(track[76:80], 1280<<16)
	binary.BigEndian.PutUint32(track[80:84], 720<<16)
	return bytes.Join([][]byte{
		mp4TestBox("ftyp", []byte("isom"), make([]byte, 4), []byte("isom"), []byte("mp42")),
		mp4TestBox("moov", mp4TestBox("trak", mp4TestBox("tkhd", track))),
		mp4TestBox("mdat", []byte{1, 2, 3}),
	}, nil)
}

func TestVideoRoundTripAndValidation(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	data := mp4()
	asset, err := s.Upload(ctx, "task", "session", Video, int64(len(data)), bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	meta := asset.Metadata()
	if meta.Kind != Video || meta.Width != 1280 || meta.Height != 720 || meta.SampleRate != 0 || len(meta.SHA256) != 64 {
		t.Fatalf("bad video metadata: %+v", meta)
	}
	for name, bad := range map[string][]byte{
		"suffix":     []byte("not an MP4"),
		"truncated":  data[:len(data)-1],
		"trailing":   append(append([]byte{}, data...), 0),
		"empty mdat": bytes.Join([][]byte{data[:len(data)-11], mp4TestBox("mdat")}, nil),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.Upload(ctx, "other", "other-session", Video, int64(len(bad)), bytes.NewReader(bad)); err == nil {
				t.Fatal("invalid MP4 accepted")
			}
		})
	}
	out, err := s.CreateResult(ctx, "task", "session", Video, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = out.Write(data); err != nil {
		t.Fatal(err)
	}
	published, err := s.PublishResult(ctx, "task", out)
	if err != nil {
		t.Fatal(err)
	}
	reader, downloaded, err := s.Download(ctx, "task", published.ID())
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || !bytes.Equal(got, data) || downloaded.SHA256 != meta.SHA256 {
		t.Fatal("video download changed bytes", err)
	}
}

func TestOwnDirectoryOnly(t *testing.T) {
	root := t.TempDir()
	sentinel := filepath.Join(root, "keep")
	if e := os.WriteFile(sentinel, []byte("safe"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := New(root)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(sentinel); e != nil {
		t.Fatal(e)
	}
}
