package scan

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// VideoFile 目录里的一个视频文件(手动指定模式文件选择器用)。
type VideoFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// ListVideoFiles 列出目录下全部视频文件(按文件名排序)。
func ListVideoFiles(dir string) ([]VideoFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []VideoFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !videoExts[strings.ToLower(filepath.Ext(e.Name()))] {
			continue
		}
		st, _ := e.Info()
		var size int64
		if st != nil {
			size = st.Size()
		}
		out = append(out, VideoFile{
			Name: e.Name(),
			Path: filepath.Join(dir, e.Name()),
			Size: size,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ParseEpisodeNum 从文件名解析集号(复用智能扫描的全部规则)。
func ParseEpisodeNum(name string) (int, bool) {
	num, _, _, ok := parseEpisode(name)
	return num, ok
}

// EpisodesFromFiles 把显式文件列表(手动指定模式)转成剧集清单:
// 按集号排序,集号解析失败的文件跳过并记录。重复的集号去重(保留先出现的)。
// 无法解析集号时按文件名排序并自增编号(1..N),保证手动多选任意命名都可用。
func EpisodesFromFiles(paths []string) (eps []Episode, skipped []string) {
	type item struct {
		num  int
		path string
	}
	var parsed []item
	var unparsed []string
	seen := map[int]bool{}
	for _, p := range paths {
		base := filepath.Base(p)
		if _, err := os.Stat(p); err != nil {
			skipped = append(skipped, base+"(不存在)")
			continue
		}
		num, ok := ParseEpisodeNum(base)
		if !ok {
			unparsed = append(unparsed, p)
			continue
		}
		if seen[num] {
			skipped = append(skipped, base+"(集号重复 第"+strconv.Itoa(num)+"集)")
			continue
		}
		seen[num] = true
		parsed = append(parsed, item{num, p})
	}
	sort.Slice(parsed, func(i, j int) bool { return parsed[i].num < parsed[j].num })
	for _, it := range parsed {
		eps = append(eps, Episode{Num: it.num, Path: it.path})
	}
	// 解析不出集号的:排在可解析集号之后,按文件名序,自增编号
	sort.Strings(unparsed)
	maxNum := 0
	if len(parsed) > 0 {
		maxNum = parsed[len(parsed)-1].num
	}
	for i, p := range unparsed {
		eps = append(eps, Episode{Num: maxNum + 1 + i, Path: p})
	}
	return eps, skipped
}
