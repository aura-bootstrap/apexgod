package episode

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"fengshen-slicer/engine/highlight/domain"
)

// FromFiles validates an explicit, non-recursive episode input list and applies
// the same numbering, duplicate detection and stable ordering as Scan.
func FromFiles(paths []string) ([]domain.Episode, error) {
	return fromFiles(paths, false)
}

// FromFilesExisting skips paths deleted since task creation while keeping all
// other input validation identical to FromFiles.
func FromFilesExisting(paths []string) ([]domain.Episode, error) {
	return fromFiles(paths, true)
}

func fromFiles(paths []string, allowMissing bool) ([]domain.Episode, error) {
	episodes := make([]domain.Episode, 0, len(paths))
	seen := make(map[int]string)
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			if allowMissing && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("读取剧集文件 %q: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("剧集输入不是普通文件: %q", path)
		}
		if _, ok := supportedVideoExtensions[strings.ToLower(filepath.Ext(path))]; !ok {
			return nil, fmt.Errorf("不支持的剧集文件类型: %q", path)
		}
		number, ok := ExtractNumber(path)
		if !ok {
			return nil, fmt.Errorf("无法解析集数: %q", path)
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("规范化剧集路径 %q: %w", path, err)
		}
		absolute = filepath.Clean(absolute)
		if previous, exists := seen[number]; exists {
			return nil, fmt.Errorf("集数 %d 重复: %q 与 %q", number, previous, absolute)
		}
		seen[number] = absolute
		episodes = append(episodes, domain.Episode{EpisodeNumber: number, VideoPath: absolute})
	}
	sort.SliceStable(episodes, func(i, j int) bool {
		if episodes[i].EpisodeNumber != episodes[j].EpisodeNumber {
			return episodes[i].EpisodeNumber < episodes[j].EpisodeNumber
		}
		return canonicalPath(episodes[i].VideoPath) < canonicalPath(episodes[j].VideoPath)
	})
	return episodes, nil
}

// Fingerprint binds a catalog to the exact ordered input set and file identity.
func Fingerprint(episodes []domain.Episode) (string, error) {
	ordered := append([]domain.Episode(nil), episodes...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].EpisodeNumber != ordered[j].EpisodeNumber {
			return ordered[i].EpisodeNumber < ordered[j].EpisodeNumber
		}
		return canonicalPath(ordered[i].VideoPath) < canonicalPath(ordered[j].VideoPath)
	})
	hash := sha256.New()
	for _, current := range ordered {
		info, err := os.Stat(current.VideoPath)
		if err != nil {
			return "", fmt.Errorf("读取输入指纹 %q: %w", current.VideoPath, err)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("输入指纹不是普通文件: %q", current.VideoPath)
		}
		absolute, err := filepath.Abs(current.VideoPath)
		if err != nil {
			return "", err
		}
		_, _ = hash.Write([]byte(strconv.Itoa(current.EpisodeNumber)))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write([]byte(canonicalPath(filepath.Clean(absolute))))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write([]byte(strconv.FormatInt(info.Size(), 10)))
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write([]byte(strconv.FormatInt(info.ModTime().UnixNano(), 10)))
		_, _ = hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func canonicalPath(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}
