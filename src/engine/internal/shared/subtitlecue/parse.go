package subtitlecue

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	timingLinePattern = regexp.MustCompile(`^(\S+)\s*-->\s*(\S+)(?:\s+.*)?$`)
	timestampPattern  = regexp.MustCompile(`^(?:([0-9]{2,}):)?([0-9]{2}):([0-9]{2})[.,]([0-9]{3})$`)
	srtIndexPattern   = regexp.MustCompile(`^[0-9]+$`)
)

// Parse reads an SRT or WebVTT sidecar. The format is detected from the
// WEBVTT header rather than from a possibly misleading filename extension.
func Parse(path string) ([]Cue, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取字幕 %q: %w", path, err)
	}
	cues, err := ParseText(string(data))
	if err != nil {
		return nil, fmt.Errorf("解析字幕 %q: %w", path, err)
	}
	return cues, nil
}

func ParseSRT(path string) ([]Cue, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 SRT %q: %w", path, err)
	}
	cues, err := ParseSRTText(string(data))
	if err != nil {
		return nil, fmt.Errorf("解析 SRT %q: %w", path, err)
	}
	return cues, nil
}

func ParseVTT(path string) ([]Cue, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 WebVTT %q: %w", path, err)
	}
	cues, err := ParseVTTText(string(data))
	if err != nil {
		return nil, fmt.Errorf("解析 WebVTT %q: %w", path, err)
	}
	return cues, nil
}

// ParseText parses either supported sidecar format and returns no partial cues
// when any block is malformed.
func ParseText(text string) ([]Cue, error) {
	normalized, lines, index, err := prepareSubtitleText(text)
	if err != nil {
		return nil, err
	}
	_ = normalized
	if index < len(lines) && isVTTHeader(lines[index]) {
		return parseVTTLines(lines, index)
	}
	return parseSRTLines(lines, index)
}

func ParseSRTText(text string) ([]Cue, error) {
	_, lines, index, err := prepareSubtitleText(text)
	if err != nil {
		return nil, err
	}
	if index < len(lines) && isVTTHeader(lines[index]) {
		return nil, fmt.Errorf("%w: 第 %d 行出现 WebVTT 头，不是 SRT", ErrInvalid, index+1)
	}
	return parseSRTLines(lines, index)
}

func ParseVTTText(text string) ([]Cue, error) {
	_, lines, index, err := prepareSubtitleText(text)
	if err != nil {
		return nil, err
	}
	if index >= len(lines) || !isVTTHeader(lines[index]) {
		return nil, fmt.Errorf("%w: 第 1 行缺少 WEBVTT 头", ErrInvalid)
	}
	return parseVTTLines(lines, index)
}

func prepareSubtitleText(text string) (string, []string, int, error) {
	if !utf8.ValidString(text) {
		return "", nil, 0, fmt.Errorf("%w: 不是有效 UTF-8", ErrInvalid)
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	if strings.TrimSpace(text) == "" {
		return "", nil, 0, ErrEmpty
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	index := 0
	skipBlankLines(lines, &index)
	return text, lines, index, nil
}

func parseSRTLines(lines []string, index int) ([]Cue, error) {
	cues := make([]Cue, 0)
	for index < len(lines) {
		skipBlankLines(lines, &index)
		if index >= len(lines) {
			break
		}

		identifier := ""
		timingIndex := index
		if !strings.Contains(lines[index], "-->") {
			line := strings.TrimSpace(lines[index])
			if !validSRTIndex(line) {
				return nil, fmt.Errorf("%w: 第 %d 行不是有效 SRT 序号", ErrInvalid, index+1)
			}
			identifier = line
			timingIndex++
			if timingIndex >= len(lines) || strings.TrimSpace(lines[timingIndex]) == "" {
				return nil, fmt.Errorf("%w: 第 %d 行后缺少时间轴", ErrInvalid, index+1)
			}
		}
		if identifier == "" {
			identifier = strconv.Itoa(len(cues) + 1)
		}

		cue, next, err := parseCueBlock(lines, timingIndex, identifier, OriginSidecar)
		if err != nil {
			return nil, err
		}
		cues = append(cues, cue)
		index = next
	}
	return finishParsedCues(cues)
}

func parseVTTLines(lines []string, index int) ([]Cue, error) {
	// Consume WEBVTT and optional header metadata. A cue immediately after the
	// header is also accepted for compatibility with existing sidecars.
	index++
	for index < len(lines) && strings.TrimSpace(lines[index]) != "" && !strings.Contains(lines[index], "-->") {
		index++
	}

	cues := make([]Cue, 0)
	for index < len(lines) {
		skipBlankLines(lines, &index)
		if index >= len(lines) {
			break
		}
		line := strings.TrimSpace(lines[index])
		if isSkippedVTTBlock(line) {
			skipVTTBlock(lines, &index)
			continue
		}

		identifier := ""
		timingIndex := index
		if !strings.Contains(line, "-->") {
			identifier = line
			timingIndex++
			if timingIndex >= len(lines) || strings.TrimSpace(lines[timingIndex]) == "" {
				return nil, fmt.Errorf("%w: 第 %d 行 cue 标识后缺少时间轴", ErrInvalid, index+1)
			}
		}
		if identifier == "" {
			identifier = strconv.Itoa(len(cues) + 1)
		}

		cue, next, err := parseCueBlock(lines, timingIndex, identifier, OriginSidecar)
		if err != nil {
			return nil, err
		}
		cues = append(cues, cue)
		index = next
	}
	return finishParsedCues(cues)
}

func parseCueBlock(lines []string, timingIndex int, identifier string, origin Origin) (Cue, int, error) {
	start, end, err := parseTimingLine(lines[timingIndex])
	if err != nil {
		return Cue{}, 0, fmt.Errorf("%w: 第 %d 行: %v", ErrInvalid, timingIndex+1, err)
	}
	index := timingIndex + 1
	textLines := make([]string, 0)
	for index < len(lines) && strings.TrimSpace(lines[index]) != "" {
		textLines = append(textLines, strings.TrimSpace(lines[index]))
		index++
	}
	text := strings.TrimSpace(strings.Join(textLines, "\n"))
	if text == "" {
		return Cue{}, 0, fmt.Errorf("%w: 第 %d 行时间轴缺少文本", ErrInvalid, timingIndex+1)
	}
	return Cue{
		ID:          identifier,
		SourceStart: start,
		SourceEnd:   end,
		Start:       start,
		End:         end,
		SourceText:  text,
		FinalText:   text,
		Origin:      origin,
	}, index, nil
}

func finishParsedCues(cues []Cue) ([]Cue, error) {
	if len(cues) == 0 {
		return nil, ErrEmpty
	}
	if err := validateInputCues(cues); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return cues, nil
}

func skipBlankLines(lines []string, index *int) {
	for *index < len(lines) && strings.TrimSpace(lines[*index]) == "" {
		*index++
	}
}

func isVTTHeader(line string) bool {
	line = strings.TrimSpace(line)
	return line == "WEBVTT" || strings.HasPrefix(line, "WEBVTT ") || strings.HasPrefix(line, "WEBVTT\t")
}

func isSkippedVTTBlock(line string) bool {
	return line == "NOTE" || strings.HasPrefix(line, "NOTE ") || strings.HasPrefix(line, "NOTE\t") ||
		line == "STYLE" || strings.HasPrefix(line, "STYLE ") || strings.HasPrefix(line, "STYLE\t") ||
		line == "REGION" || strings.HasPrefix(line, "REGION ") || strings.HasPrefix(line, "REGION\t")
}

func skipVTTBlock(lines []string, index *int) {
	for *index < len(lines) && strings.TrimSpace(lines[*index]) != "" {
		*index++
	}
}

func validSRTIndex(line string) bool {
	if !srtIndexPattern.MatchString(line) {
		return false
	}
	index, err := strconv.Atoi(line)
	return err == nil && index > 0
}

func parseTimingLine(line string) (float64, float64, error) {
	match := timingLinePattern.FindStringSubmatch(strings.TrimSpace(line))
	if match == nil {
		return 0, 0, fmt.Errorf("时间轴格式错误")
	}
	start, err := parseTimestamp(match[1])
	if err != nil {
		return 0, 0, fmt.Errorf("开始时间: %w", err)
	}
	end, err := parseTimestamp(match[2])
	if err != nil {
		return 0, 0, fmt.Errorf("结束时间: %w", err)
	}
	if start >= end {
		return 0, 0, fmt.Errorf("开始时间必须早于结束时间")
	}
	return start, end, nil
}

func parseTimestamp(value string) (float64, error) {
	match := timestampPattern.FindStringSubmatch(value)
	if match == nil {
		return 0, fmt.Errorf("时间戳 %q 格式错误", value)
	}
	hours := 0
	var err error
	if match[1] != "" {
		hours, err = strconv.Atoi(match[1])
		if err != nil {
			return 0, fmt.Errorf("小时无效")
		}
	}
	minutes, err := strconv.Atoi(match[2])
	if err != nil || minutes >= 60 {
		return 0, fmt.Errorf("分钟无效")
	}
	seconds, err := strconv.Atoi(match[3])
	if err != nil || seconds >= 60 {
		return 0, fmt.Errorf("秒无效")
	}
	milliseconds, err := strconv.Atoi(match[4])
	if err != nil {
		return 0, fmt.Errorf("毫秒无效")
	}
	secondsTotal := float64(hours)*3600 + float64(minutes*60+seconds) + float64(milliseconds)/1000
	if !finite(secondsTotal) {
		return 0, fmt.Errorf("时间戳超出范围")
	}
	return secondsTotal, nil
}
