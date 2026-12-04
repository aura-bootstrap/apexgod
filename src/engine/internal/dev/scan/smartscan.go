package scan

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var videoExts = map[string]bool{
	".mp4": true, ".mkv": true, ".mov": true, ".ts": true,
	".flv": true, ".webm": true, ".m4v": true, ".avi": true,
}

// SeriesCandidate 一组被识别为同一部连续剧的视频文件。
type SeriesCandidate struct {
	Name      string   `json:"name"`       // 猜测剧名
	Regex     string   `json:"regex"`      // 可直接写入 episode_regex
	Count     int      `json:"count"`      // 集数
	First     int      `json:"first"`      // 最小集号
	Last      int      `json:"last"`       // 最大集号
	SizeBytes int64    `json:"size_bytes"` // 总大小
	Samples   []string `json:"samples"`    // 样例文件名(最多3个)
}

// 识别规则(按优先级从上到下,命中即止):
//  1. 第N集/话/期/回
//  2. 括号数字 [01] 【12】 (3)
//  3. 分隔符+E/EP 数字(EP01 / e_03 / - E12)
//  4. 尾部数字(name-01 / name_02 / name 03)
//  5. 兜底:文件名中最后一组数字
var smartPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^(.*?第\s*)(0*\d{1,4})(\s*[集话期回].*)$`),
	regexp.MustCompile(`^(.*?[\[【「(])(0*\d{1,4})([\]】」)].*)$`),
	regexp.MustCompile(`^(.*?[ _\-\.][Ee][Pp]?)(0*\d{1,4})([ _\-\.\[].*|)$`),
	regexp.MustCompile(`^(.*?[ _\-\.])(0*\d{1,4})()$`),
	regexp.MustCompile(`^(.*?)(\d{1,4})([^\d]*)$`),
}

// parseEpisode 从文件名提取 (集号, 掩码前缀, 掩码后缀)。
// 后缀含扩展名;前缀/后缀拼接处即集数位置。
func parseEpisode(name string) (num int, prefix, suffix string, ok bool) {
	ext := filepath.Ext(name)
	if !videoExts[strings.ToLower(ext)] {
		return 0, "", "", false
	}
	stem := name[:len(name)-len(ext)]
	for _, re := range smartPatterns {
		m := re.FindStringSubmatch(stem)
		if m == nil {
			continue
		}
		digits := strings.TrimLeft(m[2], "0")
		if digits == "" {
			continue // 0 集不算剧集
		}
		n, err := strconv.Atoi(digits)
		if err != nil {
			continue
		}
		return n, m[1], m[3] + ext, true
	}
	return 0, "", "", false
}

// isOutputWorkDir 识别切片输出/高光工作目录:默认输出目录名「切片」,
// 或目录内存放 analysis_summary.json/highlights.json 工作产物(自定义输出目录名同样覆盖)。
// 历史成片不是素材,递归进输出目录会把旧产出误识别为候选剧(且往往集数最多排第一)。
func isOutputWorkDir(path, name string) bool {
	if name == "切片" {
		return true
	}
	for _, marker := range []string{"analysis_summary.json", "highlights.json"} {
		if _, err := os.Stat(filepath.Join(path, marker)); err == nil {
			return true
		}
	}
	return false
}

// SmartScan 递归扫描目录下所有视频文件,按「掩码=去掉集数后的文件名」分组,
// 每组(≥2 个文件)出一个连续剧候选。按集数从多到少排序。
func SmartScan(dir string) ([]SeriesCandidate, error) {
	type group struct {
		eps    []int
		files  []string
		size   int64
		prefix string
		suffix string
	}
	groups := map[string]*group{}
	var order []string

	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != dir && isOutputWorkDir(path, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		num, prefix, suffix, ok := parseEpisode(d.Name())
		if !ok {
			return nil
		}
		key := filepath.Dir(path) + "|" + prefix + "{}" + suffix
		g, exists := groups[key]
		if !exists {
			g = &group{prefix: prefix, suffix: suffix}
			groups[key] = g
			order = append(order, key)
		}
		st, _ := d.Info()
		g.eps = append(g.eps, num)
		g.files = append(g.files, d.Name())
		if st != nil {
			g.size += st.Size()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var out []SeriesCandidate
	for _, key := range order {
		g := groups[key]
		if len(g.eps) < 2 {
			continue // 单集不成剧
		}
		// 按集号排序(索引序,保持 eps↔files 配对)
		idx := make([]int, len(g.eps))
		for i := range idx {
			idx[i] = i
		}
		sort.Slice(idx, func(a, b int) bool { return g.eps[idx[a]] < g.eps[idx[b]] })
		var samples []string
		for i := 0; i < len(idx) && i < 3; i++ {
			samples = append(samples, g.files[idx[i]])
		}
		// 剧名:掩码前缀猜不出(如纯「第N集」命名)时用所在目录名兜底
		name := guessName(g.prefix)
		if name == "" {
			name = filepath.Base(strings.Split(key, "|")[0])
		}
		out = append(out, SeriesCandidate{
			Name:      name,
			Regex:     "^" + regexp.QuoteMeta(g.prefix) + `(\d+)` + regexp.QuoteMeta(g.suffix) + "$",
			Count:     len(g.eps),
			First:     g.eps[idx[0]],
			Last:      g.eps[idx[len(idx)-1]],
			SizeBytes: g.size,
			Samples:   samples,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// guessName 从掩码前缀猜剧名:去尾部空白/分隔符/括号/「第」。
// 猜不出来(空)时返回空串,由调用方用目录名兜底。
func guessName(prefix string) string {
	name := strings.TrimRight(prefix, " _-·.[]【「(（第话期回")
	return strings.TrimSpace(name)
}
