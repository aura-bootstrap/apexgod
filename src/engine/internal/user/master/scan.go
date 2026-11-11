package master

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// Analysis 母带一次性扫描产物(R9/R2.B 合并扫描,design §6.3):
// 一轮解码同时产出镜头边界清单与缺陷区间清单两份结果。
type Analysis struct {
	Shots []dedup.ShotBoundary // 镜头切换点(scene_score>阈值,按时间升序)
	Bads  []dedup.BadInterval  // 黑帧/静帧缺陷区间(按起始时间升序;bd.Enable=false 时为空)
}

// BadDetect 黑帧/静帧检测参数(R2.B);Enable=false 时扫描链不挂检测滤镜,行为与 R9 逐字一致。
type BadDetect struct {
	Enable       bool
	BlackMinDur  float64 // blackdetect d= 最短黑帧时长(秒)
	BlackPixTh   float64 // blackdetect pix_th= 亮度阈值
	FreezeMinDur float64 // freezedetect d= 最短静帧时长(秒);噪声门 n 固定 -60dB
}

// Analyze 单轮解码扫描母带:blackdetect/freezedetect(可选)在前,select='gt(scene,T)' 过滤切换帧,
// metadata=mode=print 把 pts_time/scene_score 打到 stderr;三类输出同链解析(R9.3/R2.B.17 不另起解码)。
// blackdetect/freezedetect 均为透传滤镜,置于 select 之前不影响镜头判定。
// 源片无镜头切换/无缺陷时对应清单为空,不报错(消费方逐段回退,R9.4/§9.3)。
func Analyze(ctx context.Context, r *ffmpeg.Runner, masterPath string, sceneTh float64, bd BadDetect) (*Analysis, error) {
	f64 := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	vf := "select='gt(scene," + f64(sceneTh) + ")',metadata=mode=print"
	if bd.Enable {
		vf = "blackdetect=d=" + f64(bd.BlackMinDur) + ":pix_th=" + f64(bd.BlackPixTh) +
			",freezedetect=n=-60dB:d=" + f64(bd.FreezeMinDur) + "," + vf
	}
	args := []string{"-hide_banner", "-i", ffpath(masterPath), "-vf", vf, "-an", "-f", "null", "-"}
	cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stdout = nil
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		tail := stderr.String()
		if len(tail) > 3000 {
			tail = tail[len(tail)-3000:]
		}
		return nil, fmt.Errorf("母带扫描失败: %v\n%s", err, tail)
	}
	a := &Analysis{}
	pendingT, pendingOK := 0.0, false
	freezeStart, freezeOK := 0.0, false
	for _, line := range strings.Split(stderr.String(), "\n") {
		// blackdetect 汇总行: [blackdetect @ ...] black_start:0 black_end:2 black_duration:2
		if strings.Contains(line, "[blackdetect") {
			if i := strings.Index(line, "black_start:"); i >= 0 {
				var s, e, d float64
				if _, err := fmt.Sscanf(line[i:], "black_start:%f black_end:%f black_duration:%f", &s, &e, &d); err == nil {
					a.Bads = append(a.Bads, dedup.BadInterval{Start: s, End: e, Kind: "black", Dur: d})
				}
			}
			continue
		}
		// freezedetect 日志行(带 [freezedetect 前缀,与 metadata=print 回显的帧元数据行区分):
		// lavfi.freezedetect.freeze_start: 0 / freeze_duration: 2 / freeze_end: 2
		if strings.Contains(line, "[freezedetect") {
			if i := strings.Index(line, "freeze_start:"); i >= 0 {
				if v, err := strconv.ParseFloat(strings.TrimSpace(line[i+len("freeze_start:"):]), 64); err == nil {
					freezeStart, freezeOK = v, true
				}
			} else if i := strings.Index(line, "freeze_end:"); i >= 0 && freezeOK {
				if v, err := strconv.ParseFloat(strings.TrimSpace(line[i+len("freeze_end:"):]), 64); err == nil {
					a.Bads = append(a.Bads, dedup.BadInterval{Start: freezeStart, End: v, Kind: "freeze", Dur: v - freezeStart})
				}
				freezeOK = false
			}
			continue
		}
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
	sort.SliceStable(a.Bads, func(i, j int) bool { return a.Bads[i].Start < a.Bads[j].Start })
	return a, nil
}
