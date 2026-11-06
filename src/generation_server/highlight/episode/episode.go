package episode

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"fengshen-slicer/generation_server/highlight/domain"
)

var (
	chineseNumberPattern = regexp.MustCompile(`第[ \t]*([0-9]{1,4})[ \t]*集`)
	taggedNumberPattern  = regexp.MustCompile(`(?i)(?:ep|e|part)[ \t._-]*([0-9]{1,4})(?:[^0-9]|$)`)
	plainNumberPattern   = regexp.MustCompile(`^[0-9]{1,4}$`)
)

var supportedVideoExtensions = map[string]struct{}{
	".mp4": {},
	".mov": {},
	".mkv": {},
	".avi": {},
	".m4v": {},
}

// ExtractNumber extracts a positive, one-to-four-digit episode number from a
// supported file name pattern. The extension, when present, is ignored.
func ExtractNumber(fileName string) (int, bool) {
	base := filepath.Base(fileName)
	stem := strings.TrimSuffix(base, filepath.Ext(base))

	for _, pattern := range []*regexp.Regexp{chineseNumberPattern, taggedNumberPattern} {
		for _, match := range pattern.FindAllStringSubmatch(stem, -1) {
			if number, ok := positiveNumber(match[1]); ok {
				return number, true
			}
		}
	}
	if plainNumberPattern.MatchString(stem) {
		return positiveNumber(stem)
	}
	return 0, false
}

func positiveNumber(value string) (int, bool) {
	number, err := strconv.Atoi(value)
	if err != nil || number <= 0 {
		return 0, false
	}
	return number, true
}

// Scan scans only folder's current level. Unrecognized supported videos are
// returned as warning paths; unsupported files and directories are ignored.
func Scan(folder string) ([]domain.Episode, []string, error) {
	return scan(folder, nil)
}

// ScanMatching restricts Scan to supported video file names matched by the
// caller's episode regex. The regex uses the same base-name matching and capture
// group requirement as task creation's smart scan. Episode numbering, warnings,
// duplicate diagnostics and numeric ordering remain identical to Scan.
func ScanMatching(folder, episodeRegex string) ([]domain.Episode, []string, error) {
	pattern, err := regexp.Compile(episodeRegex)
	if err != nil {
		return nil, nil, fmt.Errorf("剧集正则不可编译: %w", err)
	}
	if pattern.NumSubexp() < 1 {
		return nil, nil, fmt.Errorf("剧集正则必须包含至少一个捕获组")
	}
	return scan(folder, pattern)
}

func scan(folder string, pattern *regexp.Regexp) ([]domain.Episode, []string, error) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, nil, fmt.Errorf("读取剧集目录 %q: %w", folder, err)
	}

	sort.SliceStable(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})

	episodes := make([]domain.Episode, 0, len(entries))
	warnings := make([]string, 0)
	seen := make(map[int]string)
	matched := false
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, nil, fmt.Errorf("读取剧集文件信息 %q: %w", filepath.Join(folder, entry.Name()), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if _, ok := supportedVideoExtensions[strings.ToLower(filepath.Ext(entry.Name()))]; !ok {
			continue
		}
		if pattern != nil && pattern.FindStringSubmatch(entry.Name()) == nil {
			continue
		}
		matched = true

		path := filepath.Join(folder, entry.Name())
		number, ok := ExtractNumber(entry.Name())
		if !ok {
			warnings = append(warnings, path)
			continue
		}
		if previous, exists := seen[number]; exists {
			return nil, nil, fmt.Errorf("集数 %d 重复: %q 与 %q", number, previous, path)
		}
		seen[number] = path
		episodes = append(episodes, domain.Episode{EpisodeNumber: number, VideoPath: path})
	}
	if pattern != nil && !matched {
		return nil, nil, fmt.Errorf("剧集正则在目录 %q 中无匹配: %q", folder, pattern.String())
	}

	sort.SliceStable(episodes, func(i, j int) bool {
		return episodes[i].EpisodeNumber < episodes[j].EpisodeNumber
	})
	return episodes, warnings, nil
}
