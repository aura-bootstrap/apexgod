package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
)

func TestRunPreservesConcurrency(t *testing.T) {
	dir := t.TempDir()
	cfg := configfixture.FullConfig()
	cfg.Concurrency.AutomaticConcurrency.Enabled = false // 默认档为自动并发,本用例专门锁定固定档路径
	cfg.Concurrency.TaskScheduling.WorkerCount = 7
	cfg.Concurrency.TaskScheduling.VersionsPerTask = 3
	cfg.Concurrency.FFmpegThreads.DecoderThreads = 4
	cfg.Concurrency.FFmpegThreads.FilterThreads = 5
	cfg.Concurrency.FFmpegThreads.ComplexFilterThreads = 6
	cfg.Concurrency.FFmpegThreads.EncoderThreads = 2
	before := cfg.Concurrency
	cfg.MasterFile = filepath.Join(dir, "不存在.mp4")
	events := make(chan Event, 64)
	_ = Run(context.Background(), cfg, ffmpeg.NewRunner(filepath.Join(dir, "bin")), filepath.Join(dir, "work"), "1", nil, nil, events)
	if cfg.Concurrency != before {
		t.Fatalf("concurrency 被改写: got=%+v want=%+v", cfg.Concurrency, before)
	}
	want := "启动并发参数[固定]: 任务并发=7 版本并发=3 解码线程=4 普通滤镜线程=5 复杂滤镜线程=6 编码线程=2"
	for _, ev := range drain(events) {
		if ev.Msg == want {
			if ev.Type != EvLog || ev.Level != LevelInfo {
				t.Fatalf("并发日志事件类型/级别错误: %+v", ev)
			}
			return
		}
	}
	t.Fatalf("运行日志缺少完整并发参数: %s", want)
}

func TestRunLogsAutomaticConcurrency(t *testing.T) {
	dir := t.TempDir()
	cfg := configfixture.FullConfig()
	cfg.Concurrency.AutomaticConcurrency.Enabled = true
	cfg.Concurrency.TaskScheduling.WorkerCount = 9 // 应被自动指派覆盖为 1
	cfg.MasterFile = filepath.Join(dir, "不存在.mp4")
	events := make(chan Event, 64)
	_ = Run(context.Background(), cfg, ffmpeg.NewRunner(filepath.Join(dir, "bin")), filepath.Join(dir, "work"), "1", nil, nil, events)

	for _, ev := range drain(events) {
		if !strings.HasPrefix(ev.Msg, "启动并发参数[自动]:") {
			continue
		}
		var task, version, decoder, filter, complex, encoder int
		n, err := fmt.Sscanf(ev.Msg,
			"启动并发参数[自动]: 任务并发=%d 版本并发=%d 解码线程=%d 普通滤镜线程=%d 复杂滤镜线程=%d 编码线程=%d",
			&task, &version, &decoder, &filter, &complex, &encoder)
		if err != nil || n != 6 {
			t.Fatalf("自动并发日志无法解析: %q err=%v n=%d", ev.Msg, err, n)
		}
		if task != 1 || version < 1 || decoder < 1 || filter < 1 || complex < 1 || encoder < 1 {
			t.Fatalf("自动并发日志不是最终有效值: %q", ev.Msg)
		}
		return
	}
	t.Fatal("运行日志缺少自动并发最终参数")
}

// ---- 事件与 ring buffer ----

type ring struct {
	buf  []Event
	head int
	n    int
}

func newRing(cap int) *ring { return &ring{buf: make([]Event, cap)} }

func (r *ring) add(e Event) {
	r.buf[r.head%len(r.buf)] = e
	r.head++
	if r.n < len(r.buf) {
		r.n++
	}
}

func (r *ring) all() []Event {
	out := make([]Event, 0, r.n)
	start := r.head - r.n
	for i := start; i < r.head; i++ {
		out = append(out, r.buf[i%len(r.buf)])
	}
	return out
}

func TestRingBuffer(t *testing.T) {
	r := newRing(3)
	for i := 1; i <= 5; i++ {
		r.add(Event{Type: EvLog, Msg: fmt.Sprintf("m%d", i)})
	}
	all := r.all()
	if len(all) != 3 || all[0].Msg != "m3" || all[2].Msg != "m5" {
		t.Fatalf("ring content = %+v", all)
	}
}

func TestEmitNonBlocking(t *testing.T) {
	ch := make(chan Event, 2)
	for i := 0; i < 10; i++ {
		emit(ch, Event{Type: EvLog, Msg: "x"})
	}
	if len(ch) != 2 {
		t.Fatalf("channel should hold 2, got %d", len(ch))
	}
	// 时间戳已填
	if ch != nil {
		e := <-ch
		if e.Ts.IsZero() || time.Since(e.Ts) > time.Minute {
			t.Fatal("timestamp not set")
		}
	}
}

// ---- 任务 9.6:假 Verifier 三态驱动 Run(挂钩调用次数/失败中止/Zeroize)----

type fakeVerifier struct {
	core         *config.CoreProfile
	fetchErr     error
	checkErr     error
	fetchCalls   int
	checkCalls   int
	lastTaskInfo json.RawMessage
}

func (f *fakeVerifier) Fetch(_ context.Context, ti json.RawMessage) (*config.CoreProfile, int64, error) {
	f.fetchCalls++
	f.lastTaskInfo = ti
	if f.fetchErr != nil {
		return nil, 0, f.fetchErr
	}
	return f.core, 7, nil
}

func (f *fakeVerifier) Check(_ context.Context) error {
	f.checkCalls++
	return f.checkErr
}

// 三态:Fetch 失败 → 开头即中止(EvError,无产出,Check 0 次);
// Fetch 成功 → MergeCore 生效(扫描用 core 的 TargetLength),Run 返回后秘方被清零
func TestRunVerifierGate(t *testing.T) {
	dir := t.TempDir()
	r := ffmpeg.NewRunner(filepath.Join(dir, "bin"))

	// 态① Fetch 失败
	fv := &fakeVerifier{fetchErr: errors.New("CARD_BANNED")}
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.SrcDir = filepath.Join(dir, "无素材")
	events := make(chan Event, 64)
	err := Run(context.Background(), cfg, r, filepath.Join(dir, "w1"), "9", fv, nil, events)
	if err == nil || fv.fetchCalls != 1 || fv.checkCalls != 0 {
		t.Fatalf("Fetch 失败态: err=%v fetch=%d check=%d", err, fv.fetchCalls, fv.checkCalls)
	}
	var sawErr bool
	for _, ev := range drain(events) {
		if ev.Type == EvError {
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("Fetch 失败应发 EvError")
	}
	if _, serr := os.Stat(filepath.Join(dir, "w1", "durations.json")); !os.IsNotExist(serr) {
		t.Fatal("Fetch 失败不应有任何产出")
	}

	// 态② Fetch 成功(扫描阶段因无素材失败,但 MergeCore+Zeroize 可断言)
	core := configfixture.FullCoreProfile()
	core.Dedup.TemporalProcessing.FrameRateCandidatesFPS = []string{"a", "b", "c"}
	fv2 := &fakeVerifier{core: core}
	cfg2 := configfixture.FullConfig() // 空核
	cfg2.SrcDir = filepath.Join(dir, "无素材")
	cfg2.EpisodeRegex = `^x(\d+)\.mp4$`
	events2 := make(chan Event, 64)
	ti := json.RawMessage(`{"band":true,"target":30}`)
	Run(context.Background(), cfg2, r, filepath.Join(dir, "w2"), "9", fv2, ti, events2)
	if fv2.fetchCalls != 1 {
		t.Fatalf("Fetch 应被调 1 次: %d", fv2.fetchCalls)
	}
	if string(fv2.lastTaskInfo) != string(ti) {
		t.Fatalf("taskInfo 应透传: %s", fv2.lastTaskInfo)
	}
	// 调用方 cfg2 应保持原值(MergeCore 产新对象,不污染入参)
	if cfg2.Dedup.TemporalProcessing.FrameRateCandidatesFPS[0] == "a" {
		t.Fatal("MergeCore 不应改动调用方 cfg")
	}
	// Run 返回后秘方清零(切片共享底层数组,元素被置零)
	for _, s := range core.Dedup.TemporalProcessing.FrameRateCandidatesFPS {
		if s != "" {
			t.Fatalf("Zeroize 后 FPSChoices 应清零: %v", core.Dedup.TemporalProcessing.FrameRateCandidatesFPS)
		}
	}
}

// 自定义母版:MasterFile 非空即跳过扫描/时长/计划/重叠/母带构建整段。
// 文件缺失 → 立即失败(阶段=自定义母版,无扫描剧集,无探测产出);
// 文件存在但校验不过(无 ffprobe)→ 失败且用户原文件必须还在。
func TestRunCustomMasterSkipsPipeline(t *testing.T) {
	dir := t.TempDir()
	r := ffmpeg.NewRunner(filepath.Join(dir, "bin"))
	src := filepath.Join(dir, "素材")
	os.MkdirAll(src, 0o755)

	cfg := configfixture.FullConfig()
	cfg.Overlay.TemplateFusion.Enabled = false
	cfg.SrcDir = src
	cfg.EpisodeRegex = `^第(\d+)集\.mp4$`
	cfg.MasterFile = filepath.Join(src, "不存在的母版.mp4")
	events := make(chan Event, 64)
	err := Run(context.Background(), cfg, r, filepath.Join(dir, "w1"), "9", nil, nil, events)
	if err == nil {
		t.Fatal("母版缺失应报错")
	}
	var sawMaster, sawScan bool
	for _, ev := range drain(events) {
		if ev.Type != EvStage {
			continue
		}
		switch ev.Msg {
		case "自定义母版":
			sawMaster = true
		case "扫描剧集":
			sawScan = true
		}
	}
	if !sawMaster || sawScan {
		t.Fatalf("阶段应为自定义母版且不进扫描: master=%v scan=%v", sawMaster, sawScan)
	}
	if _, serr := os.Stat(filepath.Join(dir, "w1", "durations.json")); !os.IsNotExist(serr) {
		t.Fatal("自定义母版不应有时长探测产出")
	}

	// 母版存在但坏文件:校验不过 → 报错,原文件仍在(引擎不得删用户文件)
	mf := filepath.Join(src, "母版.mp4")
	if err := os.WriteFile(mf, []byte("不是视频"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg2 := configfixture.FullConfig()
	cfg2.Overlay.TemplateFusion.Enabled = false
	cfg2.SrcDir = src
	cfg2.MasterFile = mf
	// 开发版默认开音色,而中心模型未绑定时严格失败会先于母带校验中止;
	// 本例只验母带校验的阶段与伪进度,故关掉音色隔离被测面。
	cfg2.Dedup.AudioTimbre.Enabled = false
	events2 := make(chan Event, 64)
	if err := Run(context.Background(), cfg2, r, filepath.Join(dir, "w2"), "9", nil, nil, events2); err == nil {
		t.Fatal("坏母版应校验失败")
	}
	if _, serr := os.Stat(mf); serr != nil {
		t.Fatalf("自定义母版原文件必须保留: %v", serr)
	}
	// 校验阶段必须先挂"母带校验"徽章 + stageProgress(-1) 伪进度,否则前端总进度条冻结像卡死
	var sawValidate, sawPseudo bool
	for _, ev := range drain(events2) {
		switch ev.Type {
		case EvStage:
			if ev.Msg == "母带校验" {
				sawValidate = true
			}
		case EvStageProgress:
			if ev.Pct == -1 {
				sawPseudo = true
			}
		}
	}
	if !sawValidate || !sawPseudo {
		t.Fatalf("坏母版校验前应发 母带校验 阶段与 Pct=-1 伪进度: stage=%v pseudo=%v", sawValidate, sawPseudo)
	}
}

func drain(ch chan Event) []Event {
	close(ch)
	var out []Event
	for ev := range ch {
		out = append(out, ev)
	}
	return out
}
