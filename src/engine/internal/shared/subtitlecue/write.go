package subtitlecue

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Style contains the serializable subtitle style fields needed by ASS output.
// Font resolution and glyph/layout validation belong to subtitlestyle.
type Style struct {
	OverrideFont bool   `json:"override_font"`
	FontFile     string `json:"font_file"`
	Bold         bool   `json:"bold"`
	FontSize     int    `json:"font_size"`
	MaxLines     int    `json:"max_lines"`
	BottomMargin int    `json:"bottom_margin"`
	Outline      int    `json:"outline"`
	Shadow       int    `json:"shadow"`
	PlayResX     int    `json:"-"`
	PlayResY     int    `json:"-"`
}

// WriteSRT atomically writes the same final cue text used by ASS. It never
// creates an empty successful subtitle artifact.
func WriteSRT(path string, cues []Cue) error {
	if err := validateForWrite(cues); err != nil {
		return err
	}
	var output strings.Builder
	for i, cue := range cues {
		output.WriteString(strconv.Itoa(i + 1))
		output.WriteByte('\n')
		output.WriteString(formatSRTTime(cue.Start))
		output.WriteString(" --> ")
		output.WriteString(formatSRTTime(cue.End))
		output.WriteByte('\n')
		output.WriteString(escapeSRTDialogue(finalText(cue)))
		output.WriteString("\n\n")
	}
	return writeAtomic(path, []byte(output.String()))
}

// WriteASS writes a deterministic ASS document from the same cue slice. The
// caller remains responsible for resolving FontFile and validating glyphs.
func WriteASS(path string, cues []Cue, style Style) error {
	if err := validateForWrite(cues); err != nil {
		return err
	}
	if style.MaxLines == 0 {
		style.MaxLines = 2
	}
	if style.MaxLines < 1 || style.MaxLines > 2 {
		return fmt.Errorf("ASS 字幕最大行数须为一行或两行")
	}
	if style.FontSize == 0 {
		style.FontSize = 48
	}
	if style.FontSize < 1 || style.BottomMargin < 0 || style.Outline < 0 || style.Shadow < 0 || style.PlayResX < 1 || style.PlayResY < 1 {
		return fmt.Errorf("ASS 字幕样式参数无效")
	}
	font := strings.TrimSpace(style.FontFile)
	if font == "" {
		font = "Source Han Sans CN"
	}
	bold := 0
	if style.Bold {
		bold = 1
	}

	var output strings.Builder
	output.WriteString("[Script Info]\nScriptType: v4.00+\nWrapStyle: 0\nScaledBorderAndShadow: yes\n")
	fmt.Fprintf(&output, "PlayResX: %d\nPlayResY: %d\n\n", style.PlayResX, style.PlayResY)
	output.WriteString("[V4+ Styles]\n")
	output.WriteString("Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	fmt.Fprintf(&output, "Style: Subtitle,%s,%d,&H00FFFFFF,&H000000FF,&H00000000,&H64000000,%d,0,0,0,100,100,0,0,1,%d,%d,2,48,48,%d,1\n\n",
		escapeASSHeaderValue(font), style.FontSize, bold, style.Outline, style.Shadow, style.BottomMargin)
	output.WriteString("[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	for _, cue := range cues {
		fmt.Fprintf(&output, "Dialogue: 0,%s,%s,Subtitle,,0,0,0,,%s\n",
			formatASSTime(cue.Start), formatASSTime(cue.End), escapeASSDialogue(finalText(cue)))
	}
	return writeAtomic(path, []byte(output.String()))
}

func validateForWrite(cues []Cue) error {
	if len(cues) == 0 {
		return ErrEmpty
	}
	duration := 0.0
	for _, cue := range cues {
		if cue.End > duration {
			duration = cue.End
		}
	}
	return Validate(cues, duration)
}

func formatSRTTime(seconds float64) string {
	milliseconds := int64(math.Round(seconds * 1000))
	hours := milliseconds / 3600000
	milliseconds %= 3600000
	minutes := milliseconds / 60000
	milliseconds %= 60000
	secs := milliseconds / 1000
	milliseconds %= 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", hours, minutes, secs, milliseconds)
}

func formatASSTime(seconds float64) string {
	centiseconds := int64(math.Round(seconds * 100))
	hours := centiseconds / 360000
	centiseconds %= 360000
	minutes := centiseconds / 6000
	centiseconds %= 6000
	secs := centiseconds / 100
	centiseconds %= 100
	return fmt.Sprintf("%d:%02d:%02d.%02d", hours, minutes, secs, centiseconds)
}

func escapeASSHeaderValue(value string) string {
	value = strings.ReplaceAll(normalizeSubtitleControls(value), "\n", " ")
	return strings.ReplaceAll(value, ",", " ")
}

func escapeSRTDialogue(value string) string {
	return normalizeSubtitleControls(value)
}

func escapeASSDialogue(value string) string {
	value = normalizeSubtitleControls(value)
	// ASS gives backslash and braces control meaning. Quote them before
	// converting actual line breaks so user text cannot inject override tags or
	// libass escapes such as \N, \n or \h.
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "{", `\{`)
	value = strings.ReplaceAll(value, "}", `\}`)
	return strings.ReplaceAll(value, "\n", `\N`)
}

func normalizeSubtitleControls(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	value = strings.ReplaceAll(value, "\u2028", "\n")
	value = strings.ReplaceAll(value, "\u2029", "\n")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r >= 0x7f && r <= 0x9f {
			return ' '
		}
		return r
	}, value)
}

func writeAtomic(path string, data []byte) (returnErr error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("创建字幕目录: %w", err)
	}
	temporary, err := os.CreateTemp(directory, ".subtitle-*.tmp")
	if err != nil {
		return fmt.Errorf("创建字幕暂存文件: %w", err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		_ = temporary.Close()
		if returnErr != nil {
			_ = os.Remove(temporaryPath)
		}
	}()

	writer := bufio.NewWriter(temporary)
	if _, err := writer.Write(data); err != nil {
		return fmt.Errorf("写入字幕暂存文件: %w", err)
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("刷新字幕暂存文件: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("同步字幕暂存文件: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("关闭字幕暂存文件: %w", err)
	}
	if err := os.Chmod(temporaryPath, 0o644); err != nil {
		return fmt.Errorf("设置字幕权限: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("发布字幕文件: %w", err)
	}
	return nil
}
