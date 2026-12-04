package subtitlerender

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fengshen-slicer/engine/internal/shared/subtitlefont"
)

// ErrDependencyMissing is the stable machine-readable libass/FFmpeg failure.
var ErrDependencyMissing = errors.New("subtitle_dependency_missing")

type FFmpegRunner interface {
	Run(ctx context.Context, args []string, stderrFile string) error
	Output(ctx context.Context, args []string) ([]byte, error)
	ProbeDuration(ctx context.Context, file string) (float64, error)
}

func EnsureLibASS(ctx context.Context, runner FFmpegRunner, workDir string) error {
	if runner == nil {
		return fmt.Errorf("%w: FFmpeg 执行器为空", ErrDependencyMissing)
	}
	data, err := runner.Output(ctx, []string{"-hide_banner", "-filters"})
	if err != nil {
		return fmt.Errorf("%w: 读取 FFmpeg 滤镜能力失败: %v", ErrDependencyMissing, err)
	}
	logPath := filepath.Join(workDir, "ffmpeg-filters.log")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(logPath, data, 0o600); err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		for i, field := range fields {
			if field == "ass" && i+1 < len(fields) && strings.Contains(fields[i+1], "V") {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: 当前 FFmpeg 未启用 libass，无法烧录字幕", ErrDependencyMissing)
}

func Burn(ctx context.Context, runner FFmpegRunner, input, assPath, output, fontsDir string, crf int, expectedDuration float64, workDir string) error {
	return burn(ctx, runner, input, assPath, output, fontsDir, "", crf, expectedDuration, workDir)
}

func BurnSelected(ctx context.Context, runner FFmpegRunner, input, assPath, output, selectedFont string, crf int, expectedDuration float64, workDir string) error {
	return burn(ctx, runner, input, assPath, output, "", selectedFont, crf, expectedDuration, workDir)
}

func burn(ctx context.Context, runner FFmpegRunner, input, assPath, output, fontsDir, selectedFont string, crf int, expectedDuration float64, workDir string) error {
	if runner == nil {
		return fmt.Errorf("%w: FFmpeg 执行器为空", ErrDependencyMissing)
	}
	if crf < 0 || crf > 51 {
		return fmt.Errorf("字幕烧录 CRF %d 越界", crf)
	}
	input, err := filepath.Abs(input)
	if err != nil {
		return err
	}
	assPath, err = filepath.Abs(assPath)
	if err != nil {
		return err
	}
	output, err = filepath.Abs(output)
	if err != nil {
		return err
	}
	if input == output || assPath == output {
		return fmt.Errorf("字幕烧录输出不能覆盖输入")
	}
	for _, path := range []string{input, assPath} {
		if info, statErr := os.Stat(path); statErr != nil || info.IsDir() {
			return fmt.Errorf("字幕烧录输入不可用: %s", path)
		}
	}
	if err := EnsureLibASS(ctx, runner, workDir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return err
	}
	// Windows filter escaping is not reliable for arbitrary ASS paths. Burn
	// accepts the original special-character path, but libass consumes only this
	// private fixed-ASCII-name copy. The absolute path also avoids runner-CWD
	// dependence; no claim is made that libass opened the original path.
	privateDir, err := os.MkdirTemp(workDir, ".subtitle-burn-")
	if err != nil {
		return fmt.Errorf("创建字幕烧录私有目录: %w", err)
	}
	defer os.RemoveAll(privateDir)
	stagedASS := filepath.Join(privateDir, ".subtitle-input.ass")
	assData, err := os.ReadFile(assPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(stagedASS, assData, 0o600); err != nil {
		return err
	}
	var isolatedFonts string
	if selectedFont != "" {
		isolatedFonts, err = isolateFontFile(privateDir, selectedFont)
	} else {
		isolatedFonts, err = isolateSelectedFont(privateDir, assData, fontsDir)
	}
	if err != nil {
		return err
	}
	tmp := output + ".subtitle-tmp.mp4"
	_ = os.Remove(tmp)
	args := []string{
		"-hide_banner", "-y", "-i", input,
		"-map", "0:v:0", "-map", "0:a?",
		"-vf", ASSFilter(stagedASS, isolatedFonts),
		"-c:v", "libx264", "-preset", "medium", "-crf", strconv.Itoa(crf),
		"-pix_fmt", "yuv420p", "-c:a", "copy", "-movflags", "+faststart",
		tmp,
	}
	if err := runner.Run(ctx, args, filepath.Join(workDir, "subtitle-burn.log")); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("字幕烧录失败: %w", err)
	}
	if expectedDuration > 0 {
		duration, probeErr := runner.ProbeDuration(ctx, tmp)
		if probeErr != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("字幕烧录产物探测失败: %w", probeErr)
		}
		if difference := duration - expectedDuration; difference > 0.25 || difference < -0.25 {
			_ = os.Remove(tmp)
			return fmt.Errorf("字幕烧录前后时长不一致: %.3f -> %.3f", expectedDuration, duration)
		}
	}
	if _, err := os.Stat(output); err == nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("字幕烧录输出已存在: %s", output)
	}
	if err := os.Rename(tmp, output); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func isolateSelectedFont(privateDir string, assData []byte, fontsDir string) (string, error) {
	family, bold, err := assStyleFont(assData)
	if err != nil {
		return "", err
	}
	selected, err := subtitlefont.ResolveFaceFile(fontsDir, family, bold)
	if err != nil {
		return "", fmt.Errorf("隔离所选字幕字体: %w", err)
	}
	return isolateFontFile(privateDir, selected)
}

func isolateFontFile(privateDir, selected string) (string, error) {
	isolated, err := os.MkdirTemp(privateDir, "fonts-")
	if err != nil {
		return "", err
	}
	destination := filepath.Join(isolated, "font"+strings.ToLower(filepath.Ext(selected)))
	if err := copyFontFile(selected, destination); err != nil {
		return "", fmt.Errorf("隔离所选字幕字体 %q: %w", selected, err)
	}
	return isolated, nil
}

func assStyleFont(data []byte) (string, bool, error) {
	inStyles := false
	bold := false
	families := make(map[string]struct{})
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inStyles = strings.EqualFold(line, "[V4+ Styles]")
			continue
		}
		if !inStyles || len(line) < 6 || !strings.EqualFold(line[:6], "Style:") {
			continue
		}
		fields := strings.Split(strings.TrimSpace(line[6:]), ",")
		if len(fields) < 8 || strings.TrimSpace(fields[1]) == "" {
			return "", false, fmt.Errorf("ASS 样式缺少字体族或字重")
		}
		families[strings.TrimSpace(fields[1])] = struct{}{}
		bold = strings.TrimSpace(fields[7]) == "1"
	}
	if len(families) != 1 {
		return "", false, fmt.Errorf("ASS 烧录要求且仅要求一个所选字体族，实际 %d 个", len(families))
	}
	for family := range families {
		return family, bold, nil
	}
	panic("unreachable")
}

func copyFontFile(source, destination string) (returnErr error) {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		_ = output.Close()
		if returnErr != nil {
			_ = os.Remove(destination)
		}
	}()
	if _, err := io.Copy(output, input); err != nil {
		return err
	}
	if err := output.Sync(); err != nil {
		return err
	}
	return output.Close()
}

func ASSFilter(assPath, fontsDir string) string {
	filter := "ass=filename='" + escapeFilterPath(assPath) + "'"
	if strings.TrimSpace(fontsDir) != "" {
		filter += ":fontsdir='" + escapeFilterPath(fontsDir) + "'"
	}
	return filter
}

func escapeFilterPath(path string) string {
	path = filepath.Clean(path)
	path = strings.ReplaceAll(path, `\`, "/")
	path = strings.ReplaceAll(path, ":", `\:`)
	path = strings.ReplaceAll(path, "'", `\\'`)
	replacer := strings.NewReplacer("[", `\[`, "]", `\]`, ",", `\,`, ";", `\;`)
	return replacer.Replace(path)
}
