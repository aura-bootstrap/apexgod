package subtitlecue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteSRTAndASSShareFinalCueData(t *testing.T) {
	cues := []Cue{{
		ID: "stable-a", SourceStart: 4, SourceEnd: 5.25, Start: 0, End: 1.25,
		SourceText: "原始文本", FinalText: "最終文本\n第二行", Origin: OriginSidecar,
	}}
	directory := t.TempDir()
	srtPath := filepath.Join(directory, "version.srt")
	assPath := filepath.Join(directory, "version.ass")
	if err := WriteSRT(srtPath, cues); err != nil {
		t.Fatal(err)
	}
	if err := WriteASS(assPath, cues, Style{FontFile: "TestFont", PlayResX: 640, PlayResY: 360, MaxLines: 2, BottomMargin: 48, Outline: 2, Shadow: 1}); err != nil {
		t.Fatal(err)
	}
	srt, err := os.ReadFile(srtPath)
	if err != nil {
		t.Fatal(err)
	}
	ass, err := os.ReadFile(assPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(srt), "00:00:00,000 --> 00:00:01,250\n最終文本\n第二行") {
		t.Fatalf("SRT does not use final cue: %s", srt)
	}
	if !strings.Contains(string(ass), "0:00:00.00,0:00:01.25") || !strings.Contains(string(ass), `最終文本\N第二行`) {
		t.Fatalf("ASS does not use final cue: %s", ass)
	}
	if !strings.Contains(string(ass), "PlayResX: 640\nPlayResY: 360\n") {
		t.Fatalf("ASS 未按视频画布声明像素坐标: %s", ass)
	}
	parsed, err := ParseSRTText(string(srt))
	if err != nil || len(parsed) != 1 || parsed[0].FinalText != cues[0].FinalText || parsed[0].Start != 0 || parsed[0].End != 1.25 {
		t.Fatalf("SRT round trip = %#v, %v", parsed, err)
	}
}

func TestWriteASSAcceptsSingleLineStyle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "single.ass")
	cues := []Cue{{ID: "single", Start: 0, End: 1, FinalText: "单行字幕"}}
	if err := WriteASS(path, cues, Style{FontFile: "TestFont", PlayResX: 640, PlayResY: 360, MaxLines: 1, BottomMargin: 48}); err != nil {
		t.Fatal(err)
	}
}

func TestWriteRejectsEmptyAndInvalidCues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.srt")
	if err := WriteSRT(path, nil); err == nil {
		t.Fatal("empty SRT was published")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("empty subtitle artifact exists, stat error = %v", err)
	}
}

func TestWriteEscapesASSControlsAndOverrideSyntax(t *testing.T) {
	directory := t.TempDir()
	text := `字面 {\c&H0000FF&} 与 \N \h` + "\x00\u0085\r\n第二行\u2028第三行"
	cues := []Cue{{ID: "controls", Start: 0, End: 1, FinalText: text}}
	assPath := filepath.Join(directory, "controls.ass")
	if err := WriteASS(assPath, cues, Style{FontFile: "Bad,Font\r\nInjected: yes\x00", PlayResX: 640, PlayResY: 360, MaxLines: 2}); err != nil {
		t.Fatal(err)
	}
	ass, err := os.ReadFile(assPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(ass)
	for _, expected := range []string{`\{\\c&H0000FF&\}`, `\\N`, `\\h`, `字面`, `\N第二行\N第三行`, "Style: Subtitle,Bad Font Injected: yes "} {
		if !strings.Contains(content, expected) {
			t.Errorf("ASS 缺少安全转义 %q:\n%s", expected, content)
		}
	}
	if strings.ContainsRune(content, '\x00') || strings.ContainsRune(content, '\u0085') || strings.Contains(content, "\r") {
		t.Fatalf("ASS 残留控制字符: %q", content)
	}

	srtPath := filepath.Join(directory, "controls.srt")
	if err := WriteSRT(srtPath, cues); err != nil {
		t.Fatal(err)
	}
	srt, err := os.ReadFile(srtPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(string(srt), '\x00') || strings.ContainsRune(string(srt), '\u0085') ||
		!strings.Contains(string(srt), "第二行\n第三行") {
		t.Fatalf("SRT 控制字符清理错误: %q", srt)
	}
}

func TestWriteAtomicFailurePreservesArtifactsAndRemovesTemp(t *testing.T) {
	directory := t.TempDir()
	existing := filepath.Join(directory, "existing.srt")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteSRT(existing, []Cue{{ID: "invalid", Start: 2, End: 1, FinalText: "bad"}}); err == nil {
		t.Fatal("非法 cue 未失败")
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "original" {
		t.Fatalf("失败覆盖了既有产物: %q %v", data, err)
	}

	blocked := filepath.Join(directory, "blocked.ass")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	cues := []Cue{{ID: "valid", Start: 0, End: 1, FinalText: "有效字幕"}}
	if err := WriteASS(blocked, cues, Style{PlayResX: 640, PlayResY: 360, MaxLines: 2}); err == nil {
		t.Fatal("目标发布失败未返回错误")
	}
	matches, err := filepath.Glob(filepath.Join(directory, ".subtitle-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("原子发布失败残留暂存文件: %v", matches)
	}
	if info, err := os.Stat(blocked); err != nil || !info.IsDir() {
		t.Fatalf("失败破坏了原目标: %v", err)
	}
}
