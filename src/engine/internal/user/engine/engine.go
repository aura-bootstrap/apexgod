package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/engine/internal/shared/build"
	"fengshen-slicer/engine/internal/shared/sysinfo"
	"fengshen-slicer/engine/internal/user/compose"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/fingerprint"
	"fengshen-slicer/engine/internal/user/master"
	"fengshen-slicer/engine/internal/user/scan"
	"fengshen-slicer/engine/internal/user/timbre"
)

// EventType 事件类型。
type EventType int

const (
	EvLog           EventType = iota
	EvStage                   // 阶段变化（扫描/检测/母带/出片）
	EvTaskStart               // 某版本开始
	EvTaskProgress            // 某版本进度 0~1
	EvTaskDone                // 某版本完成（成功/失败见 Msg）
	EvAllDone                 // 全部完成
	EvPartialDone             // 部分完成（有可用成片，但未达到目标数量）
	EvError                   // 致命错误
	EvStageProgress           // 阶段内进度 0~1（探测/重叠/母带/下载）
	EvQueue                   // 任务队列变化（入队/出队/调度），客户端应刷新任务列表
	EvFfmpeg                  // ffmpeg 就绪状态机变化（检查/安装/就绪/失败），客户端应刷新 /api/ffmpeg/status
)

// 日志级别(Event.Level 的取值;非日志事件恒为空串)。
const (
	LevelDebug = "debug" // 内部诊断;user flavor 在 emit 源头丢弃
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

// versionStartStagger 版本 worker 启动错峰间隔。消费卡 NVENC 并发会话有硬上限,
// 12 路同毫秒建会话实测会撞配额(incompatible client key);错开后逐个建立。
const versionStartStagger = 700 * time.Millisecond

type Event struct {
	Type         EventType
	Level        string // 仅 EvLog/EvError 有意义(EvError 恒 error)
	TaskID       int
	Pct          float64
	Msg          string
	Ts           time.Time
	StageID      string
	OverallPct   *float64
	StagePct     float64
	FramesDone   int
	FramesTotal  int
	EventsDone   int
	EventsTotal  int
	CuesDone     int
	CuesTotal    int
	SegmentIndex int
	SegmentCount int
	CacheHit     bool
	// Workers 实际生效的版本 worker 数,仅出片阶段的 EvStage 携带(0=未携带);
	// 可能小于配置版本并发:续跑剩余版本更少时按剩余数收缩。
	Workers int
	// Stat 版本级出片耗时与当时的并发/编码形态,仅 EvTaskDone 携带(可能为 nil)。
	// 订阅方负责落库(engine 不依赖 store,避免反向依赖)。
	Stat *VersionStat
}

// VersionStat 一个版本的出片耗时与当时的运行形态,供并发策略按实测吞吐调参。
// 与 store.VersionStat 对应,由订阅方转换落库。
var errNoSuccessfulVersion = errors.New("no successful version")

func ordinaryCompletion(ctxErr error, succeeded, failed, total int) (Event, error) {
	message := fmt.Sprintf("成功 %d/%d，失败 %d", succeeded, total, failed)
	if ctxErr != nil {
		return Event{Type: EvError, Msg: "已暂停(断点保留,可随时续跑)"}, ctxErr
	}
	if succeeded == total && failed == 0 && total > 0 {
		return Event{Type: EvAllDone, Msg: message}, nil
	}
	if succeeded > 0 {
		return Event{Type: EvPartialDone, Level: LevelWarn, Msg: message}, nil
	}
	if failed > 0 {
		err := fmt.Errorf("%w: %s", errNoSuccessfulVersion, message)
		return Event{Type: EvError, Msg: err.Error()}, err
	}
	err := fmt.Errorf("%w: 没有版本产出", errNoSuccessfulVersion)
	return Event{Type: EvError, Msg: err.Error()}, err
}

type VersionStat struct {
	Seq                  int
	Codec                string
	VersionWorkers       int
	DecoderThreads       int
	FilterThreads        int
	FilterComplexThreads int
	EncoderThreads       int
	TargetSec            int
	ElapsedMS            int64
	OK                   bool
}

func emit(events chan<- Event, ev Event) {
	// user flavor 在源头丢弃 debug 事件(编译期变体,无运行时开关)
	if ev.Level == LevelDebug && !build.IsInternal() {
		return
	}
	// EvError 恒为 error 级;其余非日志事件 Level 留空
	if ev.Type == EvError && ev.Level == "" {
		ev.Level = LevelError
	}
	ev.Ts = time.Now()
	if events != nil {
		select {
		case events <- ev:
		default: // 通道满则丢弃，不阻塞引擎
		}
	}
}

func logEv(events chan<- Event, format string, args ...any) {
	emit(events, Event{Type: EvLog, Level: LevelInfo, Msg: fmt.Sprintf(format, args...)})
}

// logDbg 诊断级日志(仅 internal flavor 可见)。
func logDbg(events chan<- Event, format string, args ...any) {
	emit(events, Event{Type: EvLog, Level: LevelDebug, Msg: fmt.Sprintf(format, args...)})
}

// logWarn 警告级日志(不影响流程但值得留意:重试、截断、降级等)。
func logWarn(events chan<- Event, format string, args ...any) {
	emit(events, Event{Type: EvLog, Level: LevelWarn, Msg: fmt.Sprintf(format, args...)})
}

func logConcurrency(events chan<- Event, automatic bool, c config.ConcurrencyCfg) {
	mode := "固定"
	if automatic {
		mode = "自动"
	}
	logEv(events, "启动并发参数[%s]: 任务并发=%d 版本并发=%d 解码线程=%d 普通滤镜线程=%d 复杂滤镜线程=%d 编码线程=%d",
		mode, c.TaskScheduling.WorkerCount, c.TaskScheduling.VersionsPerTask, c.FFmpegThreads.DecoderThreads,
		c.FFmpegThreads.FilterThreads, c.FFmpegThreads.ComplexFilterThreads, c.FFmpegThreads.EncoderThreads)
}

// stageProgress 上报阶段内进度（0~1;-1=无度量相位伪进度约定,原样透传,前端总进度条转滚动）。
func stageProgress(events chan<- Event, pct float64) {
	if pct < 0 && pct != -1 {
		pct = 0
	}
	if pct > 1 {
		pct = 1
	}
	emit(events, Event{Type: EvStageProgress, Pct: pct})
}

// Verifier 授权校验接口(engine 不依赖 cardkey 包,由调用方注入实现)。
// Fetch=verify-task(取核心参数组);Check=verify(轻量校验,关键节点调用)。
type Verifier interface {
	Fetch(ctx context.Context, taskInfo json.RawMessage) (*config.CoreProfile, int64, error)
	Check(ctx context.Context) error
}

// RunOptions 普通出片的中心模型绑定与完成前持久化屏障。
type RunOptions struct {
	RequireCenterModels bool
	TimbreModels        timbre.Models
	BeforeCleanup       func() error
	Subtitles           SubtitleOptions
}

// requirePersistedCenterDone checks Done, not Pending: skipped versions are not successes.
func requirePersistedCenterDone(workDir string, count int) error {
	st, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		return fmt.Errorf("center completion checkpoint: %w", err)
	}
	var missing []int
	for v := 1; v <= count; v++ {
		if !st.IsDone(v) {
			missing = append(missing, v)
		}
	}
	if len(missing) != 0 {
		return fmt.Errorf("center versions incomplete: missing persisted Done for %v", missing)
	}
	return nil
}

// Run 全流程编排：扫描→时长→计划→重叠→母带→逐版本串行出片。
// ctx 取消时停止下一版本并终止当前 ffmpeg。
// batch=批次号(任务 ID),注入输出命名模板 {task} 占位;headless 传 "0"。
// vf 非 nil 时启用授权闸门:开头 Fetch 拿三组秘方 MergeCore 进 cfg(内存态,不落盘),
// 母带完成后与每个版本出片前各 Check 一次;任一点失败即 EvError 中止,结束时清零秘方。
func Run(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, taskInfo json.RawMessage, events chan<- Event) error {
	return RunWithOptions(ctx, cfg, r, workDir, batch, vf, taskInfo, events, RunOptions{})
}

// runMasterWithEpisodeSkip 在重叠检测和母带分段任一单集失败后，剔除该集并重算计划。
// 成功分段与重叠结果继续复用；非单集错误、取消及全部剧集失败仍中止任务。
func runMasterWithEpisodeSkip(
	ctx context.Context,
	eps []scan.Episode,
	durs map[int]float64,
	target float64,
	events chan<- Event,
	detect func([]scan.Episode) (map[string]float64, error),
	buildMaster func([]scan.Episode, map[string]float64) (string, error),
) (string, error) {
	skipped := make(map[int]bool)
	var lastEpisodeErr error
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidates := make([]scan.Episode, 0, len(eps))
		for _, ep := range eps {
			if !skipped[ep.Num] {
				candidates = append(candidates, ep)
			}
		}
		plan := scan.Plan(candidates, durs, target)
		if len(plan) == 0 {
			if lastEpisodeErr != nil {
				return "", fmt.Errorf("所有剧集均处理失败，无法构建母带: %w", lastEpisodeErr)
			}
			return "", fmt.Errorf("拼接计划为空")
		}
		total := 0.0
		for _, ep := range plan {
			total += ep.Dur
		}
		logEv(events, "拼接计划: %d 集（第%d集~第%d集），累计 %.0fs", len(plan), plan[0].Num, plan[len(plan)-1].Num, total)

		overlaps, err := detect(plan)
		masterPath := ""
		if err == nil {
			masterPath, err = buildMaster(plan, overlaps)
		}
		if err == nil {
			return masterPath, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var failure *scan.EpisodeFailure
		if !errors.As(err, &failure) {
			return "", err
		}
		inPlan := false
		for _, ep := range plan {
			if ep.Num == failure.Num {
				inPlan = true
				break
			}
		}
		if !inPlan || skipped[failure.Num] {
			return "", err
		}
		skipped[failure.Num] = true
		lastEpisodeErr = err
		logWarn(events, "%v；已跳过该集，继续后续剧集", err)
	}
}

// RunWithOptions 保留 Run 的授权、断点和取消语义，仅显式绑定时禁止音色降级。
func RunWithOptions(ctx context.Context, cfg *config.Config, r *ffmpeg.Runner, workDir, batch string, vf Verifier, taskInfo json.RawMessage, events chan<- Event, opts RunOptions) error {
	if vf != nil {
		core, ver, err := vf.Fetch(ctx, taskInfo)
		if err != nil {
			emit(events, Event{Type: EvError, Msg: "授权校验失败(参数下发): " + err.Error()})
			return err
		}
		logDbg(events, "参数包已下发(param_version=%d)", ver)
		cfg = config.MergeCore(cfg, core)
		*core = config.CoreProfile{}
		defer cfg.ZeroizeCore()
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		msg := "运行配置校验失败: " + errs[0].Field + " " + errs[0].Msg
		err := fmt.Errorf("%s", msg)
		emit(events, Event{Type: EvError, Msg: msg})
		return err
	}
	subtitleProcessor, err := opts.Subtitles.resolve(cfg, r, workDir)
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "字幕处理初始化失败: " + err.Error()})
		return err
	}
	logConcurrency(events, cfg.Concurrency.AutomaticConcurrency.Enabled, cfg.Concurrency)
	ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{
		Decoder:       cfg.Concurrency.FFmpegThreads.DecoderThreads,
		Filter:        cfg.Concurrency.FFmpegThreads.FilterThreads,
		FilterComplex: cfg.Concurrency.FFmpegThreads.ComplexFilterThreads,
		Encoder:       cfg.Concurrency.FFmpegThreads.EncoderThreads,
	})
	if err := compose.ValidateBookendMedia(ctx, r, cfg); err != nil {
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return err
	}
	var finishingErr error
	ctx, finishingErr = compose.PrepareFinishing(ctx, cfg)
	if finishingErr != nil {
		emit(events, Event{Type: EvError, Msg: finishingErr.Error()})
		return finishingErr
	}
	// 授权或确定性素材错误中止整轮，保留所有在制版本的断点供修复后续跑。
	ctx, abortCancel := context.WithCancel(ctx)
	defer abortCancel()
	var abortMu sync.Mutex
	var abortErr error
	setAbortErr := func(err error) bool {
		abortMu.Lock()
		first := abortErr == nil
		if first {
			abortErr = err
		}
		abortMu.Unlock()
		if first {
			abortCancel()
		}
		return first
	}

	logEv(events, "项目=%s 任务并发=%d 版本并发=%d 目标=%d", cfg.Project,
		cfg.Concurrency.TaskScheduling.WorkerCount, cfg.Concurrency.TaskScheduling.VersionsPerTask, cfg.VersionsPerProcess)
	logEv(events, "输出目录: %s (相对路径按素材目录为根)", cfg.OutDir)
	var masterPath string
	if cfg.MasterFile != "" {
		// 自定义母版:用户自备母带文件,跳过扫描/拼接/重叠整段
		emit(events, Event{Type: EvStage, Msg: "自定义母版"})
		if _, err := os.Stat(cfg.MasterFile); err != nil {
			emit(events, Event{Type: EvError, Msg: "自定义母版文件不存在: " + cfg.MasterFile})
			return fmt.Errorf("自定义母版文件不存在: %s", cfg.MasterFile)
		}
		masterPath = cfg.MasterFile
		logEv(events, "使用自定义母版,跳过扫描/拼接/重叠: %s", filepath.Base(masterPath))
	} else {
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
			func(msg string) { logWarn(events, "%s", msg) },
			func(pct float64) { stageProgress(events, pct) })
		if err != nil {
			emit(events, Event{Type: EvError, Msg: "时长探测失败: " + err.Error()})
			return err
		}

		masterPath, err = runMasterWithEpisodeSkip(ctx, eps, durs, cfg.Master.Assembly.TargetDurationSec, events,
			func(plan []scan.Episode) (map[string]float64, error) {
				emit(events, Event{Type: EvStage, Msg: "重叠检测"})
				overlapOpts := fingerprint.Opts{
					Window: cfg.Master.OverlapDetection.WindowSec, SampleFPS: cfg.Master.OverlapDetection.SampleFPS,
					HashSize: cfg.Master.OverlapDetection.HashSize, HammingMax: cfg.Master.OverlapDetection.MaxHammingDistance,
					MinOverlap: cfg.Master.Assembly.MinimumOverlapSec,
				}
				return fingerprint.DetectOverlaps(ctx, r, plan, overlapOpts,
					filepath.Join(workDir, "overlap_cache.json"),
					func(msg string) { logEv(events, "%s", msg) },
					func(pct float64) { stageProgress(events, pct) })
			},
			func(plan []scan.Episode, overlaps map[string]float64) (string, error) {
				emit(events, Event{Type: EvStage, Msg: "母带构建"})
				return master.Build(ctx, r, plan, overlaps, cfg.Encoding, cfg.Spec, workDir,
					func(msg string) { logEv(events, "%s", msg) },
					func(pct float64) { stageProgress(events, pct) })
			})
		if err != nil {
			emit(events, Event{Type: EvError, Msg: err.Error()})
			return err
		}
	}
	// 音色处理:母带构建之后、校验之前插入;模型一律经客户端模型中心,失败即中止出片。
	if cfg.Dedup.AudioTimbre.Enabled {
		emit(events, Event{Type: EvStage, Msg: "音色处理"})
		stageProgress(events, -1)
		logf := func(msg string, args ...any) { logEv(events, msg, args...) }
		var err error
		masterPath, _, err = timbre.ProcessWithModels(ctx, r, cfg.Dedup, masterPath, workDir,
			cfg.Spec.OutputSpec.AudioBitrate, logf, opts.TimbreModels)
		if err != nil {
			emit(events, Event{Type: EvError, Msg: err.Error()})
			return err
		}
	}
	// 母带校验/扫描无度量:stageProgress(-1)=伪进度约定(与版本卡 Pct=-1 同型),
	// 前端总进度条转滚动效果,直到下个阶段事件重置;此前条停在拼接 100% 处像卡死
	emit(events, Event{Type: EvStage, Msg: "母带校验"})
	stageProgress(events, -1)
	minDur := cfg.Master.Cropping.MaxHeadTrimSec + 1
	if cfg.Master.Cropping.Mode == "window" {
		// window 校验下限取窗口下限:母带不超窗口上限时 dedup 回退片头微裁(等同 full)。
		minDur = float64(cfg.Master.Cropping.WindowDurationSec.Min)
	}
	if cfg.MasterFile != "" {
		// 用户原文件:校验不合格只报错,绝不删除
		if err := master.ValidateExternal(ctx, r, masterPath, minDur); err != nil {
			emit(events, Event{Type: EvError, Msg: err.Error()})
			return err
		}
	} else if err := master.ValidateMaster(ctx, r, masterPath, minDur); err != nil {
		emit(events, Event{Type: EvError, Msg: err.Error()})
		return err
	}
	masterDur, err := r.ProbeDuration(ctx, masterPath)
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "母带时长读取失败"})
		return err
	}
	logEv(events, "母带就绪: %.0fs", masterDur)

	// R9/R2.B 合并扫描(12.3/13.2 单轮解码):shuffle 模式下镜头吸附或帧缺陷避开任一开启即跑,耗时上报。
	// 扫描失败降级为不吸附/不避开继续出片(不阻断生产),界面日志可见。
	var shots []dedup.ShotBoundary
	var bads []dedup.BadInterval
	if cfg.Master.Cropping.Mode == "shuffle" && (cfg.Master.ShotAlignment.ShuffleAlignShot || cfg.Master.BadFrameAvoidance.AvoidBadFrames) {
		emit(events, Event{Type: EvStage, Msg: "母带扫描"})
		stageProgress(events, -1)
		t0 := time.Now()
		bd := master.BadDetect{
			Enable:       cfg.Master.BadFrameAvoidance.AvoidBadFrames,
			BlackMinDur:  cfg.Master.BadFrameAvoidance.BlackMinDur,
			BlackPixTh:   cfg.Master.BadFrameAvoidance.BlackPixTh,
			FreezeMinDur: cfg.Master.BadFrameAvoidance.FreezeMinDur,
		}
		if an, err := master.Analyze(ctx, r, masterPath, cfg.Master.ShotAlignment.SceneThreshold, bd); err != nil {
			logEv(events, "母带扫描失败,回退段级乱序: %v", err)
		} else {
			shots = an.Shots
			bads = an.Bads
			nBlack, nFreeze := 0, 0
			for _, b := range bads {
				if b.Kind == "black" {
					nBlack++
				} else {
					nFreeze++
				}
			}
			logEv(events, "母带扫描: %d 个镜头边界,黑帧区间 %d 处,静帧区间 %d 处,耗时 %.1fs",
				len(shots), nBlack, nFreeze, time.Since(t0).Seconds())
			// R2.B 三级降级梯子(13.5,design §9.3):静态可行性不足逐级放宽,每级记日志,不得静默。
			if cfg.Master.BadFrameAvoidance.AvoidBadFrames && len(dedup.BlackIntervals(bads)) > 0 {
				need := cfg.Master.Cropping.WindowDurationSec.Min
				if !dedup.AvoidFeasible(masterDur, bads, need) {
					logEv(events, "帧缺陷避开降级 L1: 扣黑帧后剩余区间不足 %.0fs,放宽 black_pix_th %.2f→0.06 重扫", need, cfg.Master.BadFrameAvoidance.BlackPixTh)
					bd.BlackPixTh = 0.06
					if an2, err2 := master.Analyze(ctx, r, masterPath, cfg.Master.ShotAlignment.SceneThreshold, bd); err2 != nil {
						logEv(events, "L1 重扫失败,沿用原缺陷清单: %v", err2)
					} else {
						bads = an2.Bads
					}
				}
				if !dedup.AvoidFeasible(masterDur, bads, need) {
					var dropped int
					bads, dropped = dedup.DropShortBlack(bads, cfg.Master.BadFrameAvoidance.BlackMinDur)
					logEv(events, "帧缺陷避开降级 L2: 允许短黑帧区间入段(剔除 %d 处 Dur<%.1fs)", dropped, cfg.Master.BadFrameAvoidance.BlackMinDur)
				}
				if !dedup.AvoidFeasible(masterDur, bads, need) {
					logEv(events, "帧缺陷避开降级 L3: 仍凑不出目标时长,已放弃避开")
					bads = nil
				}
			}
		}
	}

	// 授权挂钩点①:母带构建完成后 Check(封禁/到期即时生效)
	if vf != nil {
		if err := vf.Check(ctx); err != nil {
			emit(events, Event{Type: EvError, Msg: "授权校验失败: " + err.Error()})
			return err
		}
	}

	emit(events, Event{Type: EvStage, Msg: "出片准备"})
	st, err := dedup.OpenStore(filepath.Join(workDir, "store"))
	if err != nil {
		emit(events, Event{Type: EvError, Msg: "去重库打开失败: " + err.Error()})
		return err
	}
	st.SetScan(shots, bads, func(format string, args ...any) { logEv(events, format, args...) })
	pending := st.Pending(cfg.VersionsPerProcess)
	logEv(events, "待处理: %d 个版本（目标 %d）", len(pending), cfg.VersionsPerProcess)
	if len(pending) == 0 {
		if opts.RequireCenterModels {
			if err := requirePersistedCenterDone(workDir, cfg.VersionsPerProcess); err != nil {
				emit(events, Event{Type: EvError, Msg: err.Error()})
				return err
			}
		}
		if opts.BeforeCleanup != nil {
			if err := opts.BeforeCleanup(); err != nil {
				emit(events, Event{Type: EvError, Msg: err.Error()})
				return err
			}
		}
		if !opts.RequireCenterModels {
			emit(events, Event{Type: EvAllDone, Msg: "无待处理版本"})
			return nil
		}
		succeeded := 0
		for version := 1; version <= cfg.VersionsPerProcess; version++ {
			if st.IsDone(version) {
				succeeded++
			}
		}
		completion, completionErr := ordinaryCompletion(ctx.Err(), succeeded, cfg.VersionsPerProcess-succeeded, cfg.VersionsPerProcess)
		emit(events, completion)
		return completionErr
	}

	workerCount := cfg.Concurrency.TaskScheduling.VersionsPerTask
	if workerCount > len(pending) {
		workerCount = len(pending)
	}
	// NVENC 会话槽位定容:此刻母带刚完成、编码空闲,实测余量最准。
	// 余量小于版本并发时超出版本在 RunEncode 入口排队等槽,不再同毫秒抢会话
	// 撞 incompatible client key 降级软编(软编一版十几分钟,拖垮整轮吞吐)。
	// 探测本身秒级静默,接进「出片准备」阶段进度条,不再表现为出片开头卡 0%。
	if strings.HasSuffix(cfg.Encoding.Encoder.Codec, "_nvenc") && workerCount > 0 {
		if slots := r.ProbeEncodeSessions(ctx, cfg.Encoding.Encoder.Codec, workerCount,
			func(done, total int) { stageProgress(events, float64(done)/float64(total)) }); slots > 0 {
			if slots < workerCount {
				logEv(events, "NVENC 会话余量 %d 路 < 版本并发 %d:超出版本排队等 GPU 槽位,不降级软编", slots, workerCount)
			}
			r.SetHardwareEncodeSlots(slots)
		}
		// CPU 辅助(2026-09-10 拍板②):GPU 槽位占满且机器 CPU 闲置(<80%)时,
		// 等槽版本直接改 CPU 软编帮忙出片,不空等。
		r.SetCPUIdleProbe(func() bool { return sysinfo.CPUUsageOnce() < 80 })
	}
	// 实际生效并发上报:运行页「并发数」徽章按此显示而非配置值
	// (续跑剩余版本 < 配置并发时会收缩;自动并发指派值也经此到达界面)。
	emit(events, Event{Type: EvStage, Msg: "出片", Workers: workerCount})
	var nextMu sync.Mutex
	next := 0
	nextVersion := func() (int, bool) {
		nextMu.Lock()
		defer nextMu.Unlock()
		if ctx.Err() != nil || next >= len(pending) {
			return 0, false
		}
		v := pending[next]
		next++
		return v, true
	}
	var doneMu sync.Mutex
	successCnt, failureCnt := 0, 0
	recordOutcome := func(success bool) {
		doneMu.Lock()
		if success {
			successCnt++
		} else {
			failureCnt++
		}
		doneMu.Unlock()
	}
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go func(idx int) {
			defer workers.Done()
			// 错峰启动:全部 worker 同毫秒建 NVENC 会话会撞消费卡并发配额上限
			// (OpenEncodeSessionEx: incompatible client key),逐个错开让会话有序建立。
			// 每路仅延迟一次、亚秒级,相对每版分钟级的出片耗时可忽略。
			if idx > 0 {
				select {
				case <-time.After(time.Duration(idx) * versionStartStagger):
				case <-ctx.Done():
					return
				}
			}
			for {
				v, ok := nextVersion()
				if !ok {
					return
				}
				// 授权挂钩点②:每个版本出片前 Check;失败即中止整轮(断点保留可续跑)
				if vf != nil {
					if err := vf.Check(ctx); err != nil {
						if ctx.Err() != nil {
							return
						}
						logEv(events, "版本 %d 授权校验失败: %v", v, err)
						if setAbortErr(err) {
							emit(events, Event{Type: EvError, Msg: "授权校验失败,任务中止: " + err.Error()})
						}
						return
					}
				}
				if ctx.Err() != nil {
					return
				}
				emit(events, Event{Type: EvTaskStart, TaskID: v, Msg: fmt.Sprintf("版本 %d 开始", v)})
				p, err := st.Reserve(v, masterDur, cfg)
				if err != nil {
					logEv(events, "版本 %d 预约失败: %v", v, err)
					if markErr := st.MarkSkipped(v); markErr != nil && opts.RequireCenterModels {
						err := fmt.Errorf("center version %d MarkSkipped: %w", v, markErr)
						if setAbortErr(err) {
							emit(events, Event{Type: EvError, TaskID: v, Msg: err.Error()})
						}
						return
					}
					emit(events, Event{Type: EvTaskDone, TaskID: v, Msg: "预约冲突"})
					recordOutcome(false)
					continue
				}
				started := time.Now()
				err = ffmpeg.RunWithMinRetry(ctx, func(actx context.Context) error {
					actx = compose.WithStageDebug(actx, func(msg string) {
						logDbg(events, "[%d] %s", v, msg)
					})
					composeVersion := compose.Version
					if subtitleProcessor != nil {
						actx = subtitleProgressContext(actx, events, v)
						composeVersion = func(ctx context.Context, r *ffmpeg.Runner, p *dedup.Params, seq int, prefix, batch string, cfg *config.Config, masterPath, workDir string, onLog func(string), onPhase func(string), onProgress func(float64)) (string, error) {
							return compose.VersionWithSubtitles(ctx, r, p, seq, prefix, batch, cfg, masterPath, workDir, onLog, onPhase, onProgress, subtitleProcessor, nil)
						}
					}
					_, attemptErr := composeVersion(actx, r, p, v, "xx", batch, cfg, masterPath, workDir,
						func(msg string) {
							logEv(events, "[%d] %s", v, msg)
							// 相位消息:Pct=-1 约定为只更新版本卡状态文本(等 GPU 槽/
							// CPU 辅助/会话重试等静默段),不动进度条;
							// 下一个正常进度事件(Pct>=0)由前端顺带清除。
							emit(events, Event{Type: EvTaskProgress, TaskID: v, Pct: -1, Msg: msg})
						},
						func(msg string) {
							// 无进度相位(预处理中/后处理中):只上版本卡,不进运行日志
							emit(events, Event{Type: EvTaskProgress, TaskID: v, Pct: -1, Msg: msg})
						},
						func(pct float64) {
							emitTraditionalComposeProgress(events, v, pct, subtitleProcessor != nil)
						})
					if compose.IsFinishingError(attemptErr) && ctx.Err() == nil {
						if setAbortErr(attemptErr) {
							emit(events, Event{Type: EvError, Msg: "素材处理失败，修复后可续跑: " + attemptErr.Error()})
						}
					}
					return attemptErr
				}, func(n int, firstErr error) {
					logWarn(events, "版本 %d 第 %d 次生成失败,以最低并发重试: %v", v, n, firstErr)
				})
				// 出片形态快照:供策略按实测吞吐选并发(中断不记,墙钟不代表真实耗时)
				stat := func(ok bool) *VersionStat {
					return &VersionStat{
						Seq: v, Codec: r.ActualCodec(cfg.Encoding.Encoder.Codec),
						VersionWorkers:       cfg.Concurrency.TaskScheduling.VersionsPerTask,
						DecoderThreads:       cfg.Concurrency.FFmpegThreads.DecoderThreads,
						FilterThreads:        cfg.Concurrency.FFmpegThreads.FilterThreads,
						FilterComplexThreads: cfg.Concurrency.FFmpegThreads.ComplexFilterThreads,
						EncoderThreads:       cfg.Concurrency.FFmpegThreads.EncoderThreads,
						TargetSec:            int(p.TargetDuration),
						ElapsedMS:            time.Since(started).Milliseconds(),
						OK:                   ok,
					}
				}
				if err != nil {
					if ctx.Err() != nil {
						logEv(events, "版本 %d 中断:暂停,断点保留可续跑", v)
						emit(events, Event{Type: EvTaskDone, TaskID: v, Msg: "中断"})
					} else {
						logWarn(events, "版本 %d 三次尝试后仍失败: %v", v, err)
						if markErr := st.MarkSkipped(v); markErr != nil && opts.RequireCenterModels {
							err := fmt.Errorf("center version %d MarkSkipped: %w", v, markErr)
							if setAbortErr(err) {
								emit(events, Event{Type: EvError, TaskID: v, Msg: err.Error()})
							}
							return
						}
						emit(events, Event{Type: EvTaskDone, TaskID: v,
							Msg: "失败: " + err.Error(), Stat: stat(false)})
						recordOutcome(false)
					}
				} else {
					if markErr := st.MarkDone(v); markErr != nil && opts.RequireCenterModels {
						err := fmt.Errorf("center version %d MarkDone: %w", v, markErr)
						if setAbortErr(err) {
							emit(events, Event{Type: EvError, TaskID: v, Msg: err.Error()})
						}
						return
					}
					emit(events, Event{Type: EvTaskDone, TaskID: v, Pct: 1,
						Msg: "成功", Stat: stat(true)})
					recordOutcome(true)
				}
			}
		}(i)
	}
	workers.Wait()
	abortMu.Lock()
	aErr := abortErr
	abortMu.Unlock()
	if aErr != nil {
		return aErr
	}
	if opts.RequireCenterModels {
		if err := requirePersistedCenterDone(workDir, cfg.VersionsPerProcess); err != nil {
			emit(events, Event{Type: EvError, Msg: err.Error()})
			return err
		}
	}
	// 普通 Run 无整轮素材清理；所有 worker 退出且断点落盘后，先持久化中心 journal 再发布完成。
	if opts.BeforeCleanup != nil {
		if err := opts.BeforeCleanup(); err != nil {
			emit(events, Event{Type: EvError, Msg: err.Error()})
			return err
		}
	}
	doneMu.Lock()
	succeeded, failed := successCnt, failureCnt
	doneMu.Unlock()
	if !opts.RequireCenterModels {
		emit(events, Event{Type: EvAllDone, Msg: fmt.Sprintf("完成 %d/%d", succeeded+failed, len(pending))})
		return nil
	}
	completion, completionErr := ordinaryCompletion(ctx.Err(), succeeded, failed, len(pending))
	emit(events, completion)
	return completionErr
}
