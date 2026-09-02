package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"fengshen-slicer/internal/compose"
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/fingerprint"
	"fengshen-slicer/internal/master"
	"fengshen-slicer/internal/scan"
)

// EventType 事件类型。
type EventType int

const (
	EvLog          EventType = iota
	EvStage                  // 阶段变化（扫描/检测/母带/出片）
	EvTaskStart              // 某版本开始
	EvTaskProgress           // 某版本进度 0~1
	EvTaskDone               // 某版本完成（成功/失败见 Msg）
	EvAllDone                // 全部完成
	EvError                  // 致命错误
	EvStageProgress          // 阶段内进度 0~1（探测/重叠/母带/下载）
	EvQueue                  // 任务队列变化（入队/出队/调度），客户端应刷新任务列表
	EvFfmpeg                 // ffmpeg 就绪状态机变化（检查/安装/就绪/失败），客户端应刷新 /api/ffmpeg/status
)

type Event struct {
	Type   EventType
	TaskID int
	Pct    float64
	Msg    string
	Ts     time.Time
}

func emit(events chan<- Event, ev Event) {
	ev.Ts = time.Now()
	if events != nil {
		select {
		case events <- ev:
		default: // 通道满则丢弃，不阻塞引擎
		}
	}
}

func logEv(events chan<- Event, format string, args ...any) {
	emit(events, Event{Type: EvLog, Msg: fmt.Sprintf(format, args...)})
}

// stageProgress 上报阶段内进度（0~1）。
func stageProgress(events chan<- Event, pct float64) {
	if pct < 0 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	emit(events, Event{Type: EvStageProgress, Pct: pct})
}

// Run 全流程编排：扫描→时长→计划→重叠→母带→协程池出片。
// ctx 取消时停止领新任务并终止进行中的 ffmpeg。
// batch=批次号(任务 ID),注入输出命名模板 {task} 占位;headless 传 "0"。
func Run(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, events chan<- Event) error {
	logEv(events, "项目=%s 并行=%d 目标=%d", cfg.Project, cfg.Workers, cfg.VersionsPerProcess)
	logEv(events, "输出目录: %s (相对路径按素材目录为根)", cfg.OutDir)
	emit(events, Event{Type: EvStage, Msg: "扫描剧集"})
	// 手动指定模式:显式剧集文件列表优先;空则走正则识别
	var eps []scan.Episode
	if len(cfg.EpisodeFiles) > 0 {
		var skipped []string
		eps, skipped = scan.EpisodesFromFiles(cfg.EpisodeFiles)
		for _, s := range skipped {
			logEv(events, "跳过: %s", s)
		}
		logEv(events, "手动指定 %d 集", len(eps))
	} else {
		var err error
		eps, err = scan.Episodes(cfg.SrcDir, cfg.EpisodeRegex)
		if err != nil {
			emit(events, Event{Type: EvError, Msg: "扫描失败: " + err.Error()})
			return err
		}
		logEv(events, "正则识别 %d 集", len(eps))
	}
	if len(eps) == 0 {
		err := fmt.Errorf("在 %s 里没找到匹配 %q 的剧集文件", cfg.SrcDir, cfg.EpisodeRegex)
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return err
	}
	logEv(events, "发现 %d 集: 第%d集 ~ 第%d集", len(eps), eps[0].Num, eps[len(eps)-1].Num)

	emit(events, Event{Type: EvStage, Msg: "探测时长"})
	durs, err := scan.Durations(ctx, r, eps, filepath.Join(workDir, "durations.json"),
		func(msg string) { logEv(events, "%s", msg) },
		func(pct float64) { stageProgress(events, pct) })
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "时长探测失败: " + err.Error()})
		return err
	}

	plan := scan.Plan(eps, durs, cfg.Concat.TargetLength)
	if len(plan) == 0 {
		err := fmt.Errorf("拼接计划为空")
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return err
	}
	total := 0.0
	for _, ep := range plan {
		total += ep.Dur
	}
	logEv(events, "拼接计划: %d 集（第%d集~第%d集），累计 %.0fs", len(plan), plan[0].Num, plan[len(plan)-1].Num, total)

	emit(events, Event{Type: EvStage, Msg: "重叠检测"})
	opts := fingerprint.Opts{
		Window: cfg.Concat.DetectWindow, SampleFPS: cfg.Concat.SampleFPS,
		HashSize: cfg.Concat.HashSize, HammingMax: cfg.Concat.HammingMax,
		MinOverlap: cfg.Concat.MinOverlap,
	}
	overlaps, err := fingerprint.DetectOverlaps(ctx, r, plan, opts,
		filepath.Join(workDir, "overlap_cache.json"),
		func(msg string) { logEv(events, "%s", msg) },
		func(pct float64) { stageProgress(events, pct) })
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "重叠检测失败: " + err.Error()})
		return err
	}

	emit(events, Event{Type: EvStage, Msg: "母带构建"})
	masterPath, err := master.Build(ctx, r, plan, overlaps, cfg.Encode, workDir,
		func(msg string) { logEv(events, "%s", msg) },
		func(pct float64) { stageProgress(events, pct) })
	if err != nil {
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return err
	}
	minDur := cfg.Clip.HeadTrimMax + 1
	if cfg.Clip.Mode == "window" {
		minDur = float64(cfg.Clip.TargetMax)
	}
	if err := master.ValidateMaster(ctx, r, masterPath, minDur); err != nil {
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return err
	}
	masterDur, err := r.ProbeDuration(ctx, masterPath)
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "母带时长读取失败"})
		return err
	}
	logEv(events, "母带就绪: %.0fs", masterDur)

	emit(events, Event{Type: EvStage, Msg: "出片"})
	st, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "去重库打开失败: " + err.Error()})
		return err
	}
	pending := st.Pending(cfg.VersionsPerProcess)
	logEv(events, "待处理: %d 个版本（目标 %d）", len(pending), cfg.VersionsPerProcess)
	if len(pending) == 0 {
		emit(events, Event{Type: EvAllDone, Msg: "无待处理版本"})
		return nil
	}

	workers := cfg.Workers
	if workers < 1 {
		workers = 1
	}
	jobs := make(chan int, len(pending))
	for _, v := range pending {
		jobs <- v
	}
	close(jobs)
	var wg sync.WaitGroup
	var doneCnt int64
	var cntMu sync.Mutex
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerIdx int) {
			defer wg.Done()
			prefixes := []string{"xx", "yy", "zz"}
			prefix := fmt.Sprintf("w%d", workerIdx+1)
			if workerIdx < len(prefixes) {
				prefix = prefixes[workerIdx]
			}
			for v := range jobs {
				if ctx.Err() != nil {
					return
				}
				emit(events, Event{Type: EvTaskStart, TaskID: v, Msg: fmt.Sprintf("版本 %d 开始", v)})
				p, err := st.Reserve(v, masterDur, cfg)
				if err != nil {
					logEv(events, "版本 %d 预约失败: %v", v, err)
					st.MarkSkipped(v)
					emit(events, Event{Type: EvTaskDone, TaskID: v, Msg: "预约冲突"})
					continue
				}
				_, err = compose.Version(ctx, r, p, v, prefix, batch, cfg, masterPath, workDir,
					func(msg string) { logEv(events, "[%d] %s", v, msg) },
					func(pct float64) {
						emit(events, Event{Type: EvTaskProgress, TaskID: v, Pct: pct})
					})
				if err != nil {
					if ctx.Err() != nil {
						// 手动暂停掐断的在制版本不是失败也不跳过:
						// 不 MarkSkipped(否则 Pending 永久跳过它,续跑永远拿不到),
						// 不计失败数,版本留在待跑集合,续跑时从头重跑
						logEv(events, "版本 %d 中断:暂停,断点保留可续跑", v)
						emit(events, Event{Type: EvTaskDone, TaskID: v, Msg: "中断"})
					} else {
						logEv(events, "版本 %d 失败: %v", v, err)
						st.MarkSkipped(v)
						emit(events, Event{Type: EvTaskDone, TaskID: v, Msg: "失败: " + err.Error()})
					}
				} else {
					st.MarkDone(v)
					emit(events, Event{Type: EvTaskDone, TaskID: v, Pct: 1, Msg: "成功"})
				}
				cntMu.Lock()
				doneCnt++
				cntMu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	cntMu.Lock()
	final := doneCnt
	cntMu.Unlock()
	emit(events, Event{Type: EvAllDone, Msg: fmt.Sprintf("完成 %d/%d", final, len(pending))})
	return nil
}
