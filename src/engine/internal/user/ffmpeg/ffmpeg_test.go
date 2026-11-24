package ffmpeg

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewRunnerEmptyManifestDirDoesNotUseRelativePaths(t *testing.T) {
	r := NewRunner("")
	if r.FFmpeg != "" || r.FFprobe != "" || r.binDir != "" {
		t.Fatalf("empty manifest directory produced direct tool paths: %+v", r)
	}
}

func TestExistMissing(t *testing.T) {
	// 内置目录不存在 + PATH 清空:两头都不可用,错误须同时说明两侧
	t.Setenv("PATH", "")
	r := NewRunner(filepath.Join(t.TempDir(), "bin"))
	err := r.Exist()
	if err == nil {
		t.Fatal("empty bin and PATH should fail")
	}
	if !strings.Contains(err.Error(), "内置") || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("error should cover both sides: %v", err)
	}
	if r.Source != "" {
		t.Fatalf("Source should be empty on failure, got %q", r.Source)
	}
}

func TestExistBuiltinBroken(t *testing.T) {
	// 内置对是坏文件(不可执行的文本)→ 内置检查失败;PATH 清空 → 整体失败
	t.Setenv("PATH", "")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ffmpeg.exe"), []byte("not an exe"), 0o644)
	os.WriteFile(filepath.Join(dir, "ffprobe.exe"), []byte("not an exe"), 0o644)
	r := NewRunner(dir)
	if err := r.Exist(); err == nil {
		t.Fatal("broken builtin pair should fail")
	}
}

func TestExistGarbageExitCode(t *testing.T) {
	// 回归:现钉 n8.0 快照构建(gcc15.2/pthreads)的 --version 退出码是垃圾值
	// (实测 8 / 0xabafb008 随 spawn 上下文漂移),但横幅正常、转码退出码正常。
	// 自检判定以版本横幅为准,这类构建必须判可用。
	if runtime.GOOS == "windows" {
		t.Skip("shell 假二进制仅类 Unix 可执行;Windows 主机跳过(真机在发布验收覆盖)")
	}
	dir := t.TempDir()
	for _, n := range []string{"ffmpeg", "ffprobe"} {
		fake := "#!/bin/sh\necho \"" + n + " version n8.0-test\"\nexit 9\n"
		p := filepath.Join(dir, n+".exe")
		if err := os.WriteFile(p, []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRunner(dir)
	if err := r.Exist(); err != nil {
		t.Fatalf("garbage exit code with valid banner should pass: %v", err)
	}
	if r.Source != "内置" {
		t.Fatalf("Source=%q want 内置", r.Source)
	}
}

func TestBuiltinVersionMatchesRequiredMajor(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("真内置 exe 仅在 Windows 发布环境验收")
	}
	bin := filepath.Join("..", "..", "bin")
	ff := filepath.Join(bin, "ffmpeg.exe")
	fp := filepath.Join(bin, "ffprobe.exe")
	if _, err := os.Stat(ff); err != nil {
		t.Skipf("当前模块无内置 ffmpeg: %v", err)
	}
	version, err := checkPair(ff, fp, requiredMajorVersion)
	if err != nil {
		t.Fatalf("内置 ffmpeg/ffprobe 应通过数字大版本 %s 自检: %v", requiredMajorVersion, err)
	}
	if got := majorVersion(version); got != requiredMajorVersion {
		t.Fatalf("内置版本=%s, 大版本=%s, want %s", version, got, requiredMajorVersion)
	}
}

func TestMajorVersion(t *testing.T) {
	cases := map[string]string{
		"n8.0-16-gd8605a6b55-20250930": "8",
		"n8.0-99-gabcdef":              "8",
		"8.0.3":                        "8",
		"8.1":                          "8",
		"9":                            "9",
		"N-12345-gabcdef":              "",
		"":                             "",
	}
	for in, want := range cases {
		if got := majorVersion(in); got != want {
			t.Errorf("majorVersion(%q)=%q, want %q", in, got, want)
		}
	}
	for _, same := range []string{"8.0.99", "8.1", "n8.9-snapshot"} {
		if !sameMajorVersion("n8.0-16-gd8605a6b55", same) {
			t.Fatalf("8.0 与 %s 应视为同数字大版本", same)
		}
	}
	for _, other := range []string{"9.0", "7.1", "N-123"} {
		if sameMajorVersion("n8.0-16-gd8605a6b55", other) {
			t.Fatalf("8 与 %s 不应视为同数字大版本", other)
		}
	}
}

func TestParseVersion(t *testing.T) {
	if got := parseVersion("ffmpeg version n8.0-16-gd8605a6b55 Copyright", "ffmpeg"); got != "n8.0-16-gd8605a6b55" {
		t.Fatalf("parseVersion=%q", got)
	}
	for _, out := range []string{"ffmpeg version ", "garbage", "ffprobe version 8.0"} {
		if got := parseVersion(out, "ffmpeg"); got != "" {
			t.Fatalf("parseVersion(%q)=%q, want empty", out, got)
		}
	}
}

func TestSerialArgs(t *testing.T) {
	original := []string{"-y", "-i", "video.mp4", "-i", "overlay.png", "-c:v", "h264_nvenc", "out.mp4"}
	got := strings.Join(SerialArgs(original), " ")
	want := "-filter_threads 1 -filter_complex_threads 1 -y -threads 1 -i video.mp4 -threads 1 -i overlay.png -c:v h264_nvenc -threads 1 out.mp4"
	if got != want {
		t.Fatalf("SerialArgs() = %q, want %q", got, want)
	}
	if strings.Join(original, " ") != "-y -i video.mp4 -i overlay.png -c:v h264_nvenc out.mp4" {
		t.Fatal("SerialArgs should not mutate caller arguments")
	}
}

func TestParseProgressLine(t *testing.T) {
	if s, ok := ParseProgressLine("out_time_us=1500000"); !ok || s != 1.5 {
		t.Fatalf("got %v %v", s, ok)
	}
	for _, line := range []string{
		"frame= 123",
		"out_time_us=N/A",
		"out_time_us=-40000",
		"out_time_us=9223372036854735808",
	} {
		if _, ok := ParseProgressLine(line); ok {
			t.Fatalf("invalid progress line should not parse: %s", line)
		}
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
