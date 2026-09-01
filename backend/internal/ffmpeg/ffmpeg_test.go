package ffmpeg

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestParseProgressLine(t *testing.T) {
	if s, ok := ParseProgressLine("out_time_us=1500000"); !ok || s != 1.5 {
		t.Fatalf("got %v %v", s, ok)
	}
	if _, ok := ParseProgressLine("frame= 123"); ok {
		t.Fatal("non-progress line should not parse")
	}
	if _, ok := ParseProgressLine("out_time_us=N/A"); ok {
		t.Fatal("N/A should not parse")
	}
}

func TestExtractFFmpegZipSlip(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "evil.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../ffmpeg.exe")
	w.Write([]byte("MZ"))
	zw.Close()
	os.WriteFile(zipPath, buf.Bytes(), 0o644)
	if err := ExtractFFmpeg(zipPath, filepath.Join(dir, "out")); err == nil {
		t.Fatal("ZipSlip should be rejected")
	}
}

func TestExtractFFmpegOK(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "ok.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range []string{"pkg/bin/ffmpeg.exe", "pkg/bin/ffprobe.exe", "pkg/doc/readme.txt"} {
		w, _ := zw.Create(n)
		w.Write([]byte("x"))
	}
	zw.Close()
	os.WriteFile(zipPath, buf.Bytes(), 0o644)
	out := filepath.Join(dir, "out")
	if err := ExtractFFmpeg(zipPath, out); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"ffmpeg.exe", "ffprobe.exe"} {
		if _, err := os.Stat(filepath.Join(out, n)); err != nil {
			t.Fatalf("%s not extracted", n)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "readme.txt")); !os.IsNotExist(err) {
		t.Fatal("readme.txt should not be extracted")
	}
}

func TestExtractFFmpegMissing(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "no.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("ffmpeg.exe")
	w.Write([]byte("x"))
	zw.Close()
	os.WriteFile(zipPath, buf.Bytes(), 0o644)
	if err := ExtractFFmpeg(zipPath, filepath.Join(dir, "out")); err == nil {
		t.Fatal("missing ffprobe should error")
	}
}
