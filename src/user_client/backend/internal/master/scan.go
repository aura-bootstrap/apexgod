package master

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/ffmpeg"
)

// Analysis 母带一次性扫描产物(R9/R2.B 合并扫描,design §6.3):
// 一轮解码同时产出镜头边界清单与(阶段 9.5)缺陷区间清单两份结果。
type Analysis struct {
	Shots []dedup.ShotBoundary // 镜头切换点(scene_score>阈值,按时间升序)
	// 阶段 9.5 扩展: BadIntervals []dedup.BadInterval
}

// Analyze 单轮解码扫描母带:select='gt(scene,T)' 过滤切换帧,
// metadata=mode=print 把 pts_time/scene_score 打到 stderr,解析成 ShotBoundary 清单。
// 阶段 9.5 的黑帧/静帧检测须并入同一轮解码(往同一 -vf 链追加),不得另起扫描(R9.3/R2.B.17)。
// 源片无镜头切换时 Shots 为空,不报错(消费方逐段回退,R9.4)。
func Analyze(ctx context.Context, r *ffmpeg.Runner, masterPath string, sceneTh float64) (*Analysis, error) {
	th := strconv.FormatFloat(sceneTh, 'f', -1, 64)
	args := []string{"-hide_banner", "-i", ffpath(masterPath),
		"-vf", "select='gt(scene," + th + ")',metadata=mode=print",
		"-an", "-f", "null", "-"}
	cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stdout = nil
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		tail := stderr.String()
		if len(tail) > 3000 {
			tail = tail[len(tail)-3000:]
		}
		return nil, fmt.Errorf("镜头扫描失败: %v\n%s", err, tail)
	}
	a := &Analysis{}
	pendingT, pendingOK := 0.0, false
	for _, line := range strings.Split(stderr.String(), "\n") {
		if strings.Contains(line, "frame:") {
			if i := strings.Index(line, "pts_time:"); i >= 0 {
				rest := line[i+len("pts_time:"):]
				if j := strings.IndexAny(rest, " \t\r"); j >= 0 {
					rest = rest[:j]
				}
				if t, err := strconv.ParseFloat(rest, 64); err == nil {
					pendingT, pendingOK = t, true
				}
			}
			continue
		}
		if i := strings.Index(line, "lavfi.scene_score="); i >= 0 && pendingOK {
			rest := strings.TrimSpace(line[i+len("lavfi.scene_score="):])
			if score, err := strconv.ParseFloat(rest, 64); err == nil {
				a.Shots = append(a.Shots, dedup.ShotBoundary{T: pendingT, Score: score})
			}
			pendingOK = false
		}
	}
	return a, nil
}
