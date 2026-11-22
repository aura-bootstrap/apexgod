package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"

	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/store"
)

// Episode 一集素材。
type Episode struct {
	Num  int
	Path string
	Dur  float64
}

// EpisodeFailure 把可隔离的处理错误归属到具体剧集，供上层跳过该集并重新规划。
// 配置、授权、取消及持久化等任务级错误不得包装成此类型。
type EpisodeFailure struct {
	Num   int
	Stage string
	Err   error
}

func (e *EpisodeFailure) Error() string {
	if e.Stage == "" {
		return fmt.Sprintf("第%d集处理失败: %v", e.Num, e.Err)
	}
	return fmt.Sprintf("第%d集%s失败: %v", e.Num, e.Stage, e.Err)
}

func (e *EpisodeFailure) Unwrap() error { return e.Err }

// Episodes 按正则扫描目录，提取集数并按数字升序。
func Episodes(srcDir, pattern string) ([]Episode, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("正则不可编译: %v", err)
	}
	if re.NumSubexp() < 1 {
		return nil, fmt.Errorf("正则必须包含至少一个捕获组")
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return nil, err
	}
	var eps []Episode
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := re.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		eps = append(eps, Episode{Num: n, Path: filepath.Join(srcDir, e.Name())})
	}
	sort.Slice(eps, func(i, j int) bool { return eps[i].Num < eps[j].Num })
	return eps, nil
}

// probeWithRetry 单集时长探测:三次尝试,第 2/3 次最低并发;仍失败返回最后错误。
func probeWithRetry(ctx context.Context, r *ffmpeg.Runner, path string, num int, onWarn func(msg string)) (float64, error) {
	var d float64
	err := ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
		v, perr := r.ProbeDuration(actx, path)
		if perr == nil && v <= 0 {
			perr = fmt.Errorf("时长为空")
		}
		d = v
		return perr
	}, func(n int, e error) {
		if onWarn != nil {
			onWarn(fmt.Sprintf("第%d集时长探测第 %d 次失败,以最低并发重试: %v", num, n, e))
		}
	})
	return d, err
}

// Durations 探测每集时长（缓存命中跳过；失败跳过并由 onWarn 记录）。
// onPct 逐集上报进度 0~1（含缓存命中），可为 nil。
func Durations(ctx context.Context, r *ffmpeg.Runner, eps []Episode, cachePath string, onWarn func(msg string), onPct func(pct float64)) (map[int]float64, error) {
	cache, err := store.LoadJSON(cachePath, map[string]float64{})
	if err != nil {
		cache = map[string]float64{}
	}
	durs := map[int]float64{}
	changed := false
	for i, ep := range eps {
		key := strconv.Itoa(ep.Num)
		if v, ok := cache[key]; ok && v > 0 {
			durs[ep.Num] = v
			if onPct != nil {
				onPct(float64(i+1) / float64(len(eps)))
			}
			continue
		}
		d, err := probeWithRetry(ctx, r, ep.Path, ep.Num, onWarn)
		if err != nil || d <= 0 {
			if onWarn != nil {
				onWarn(fmt.Sprintf("第%d集时长探测三次尝试后仍失败，已跳过", ep.Num))
			}
			if onPct != nil {
				onPct(float64(i+1) / float64(len(eps)))
			}
			continue
		}
		durs[ep.Num] = d
		cache[key] = d
		changed = true
		if onPct != nil {
			onPct(float64(i+1) / float64(len(eps)))
		}
	}
	if changed {
		if err := store.SaveJSON(cachePath, cache); err != nil {
			return durs, err
		}
	}
	return durs, nil
}

// Plan 拼接计划：从首集起按时长累加，达到 target 即停；target<=0 拼全部。
// 集号允许不连续，按排序后顺序处理。
func Plan(eps []Episode, durs map[int]float64, target float64) []Episode {
	var plan []Episode
	acc := 0.0
	for _, ep := range eps {
		d, ok := durs[ep.Num]
		if !ok || d <= 0 {
			continue
		}
		ep.Dur = d
		plan = append(plan, ep)
		acc += d
		if target > 0 && acc >= target {
			break
		}
	}
	return plan
}
