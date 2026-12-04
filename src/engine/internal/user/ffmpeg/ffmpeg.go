package ffmpeg

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/engine/internal/shared/sysusage"
)

const requiredMajorVersion = "8"

// Runner 封装 ffmpeg/ffprobe 调用。
type Runner struct {
	FFmpeg  string
	FFprobe string
	Source  string // 自检通过的来源:"内置" | "系统 PATH"(未自检为空)
	binDir  string // 清单解析出的 runtime_bins/ffmpeg;重检时始终先查清单资源

	mu            sync.Mutex           // Exist 会改写上三字段,启动自检与 /api/ffmpeg/status 可能并发
	codecCap      map[string]bool      // 硬编码器可用性缓存(探针结果 + 真跑失败置否;键=编码器名)
	codecFailAt   map[string]time.Time // 失败标记写入时刻:超过 failCooldown 过期重探测(配额挤占是暂时现象)
	codecProbe    map[string]*codecProbeCall
	resolvedCodec map[string]string
	failCooldown  time.Duration // NewRunner 给默认值;测试可改小
	usageMu       sync.Mutex
	usage         *sysusage.Sampler
	// gpuSlots NVENC 并发会话槽位(出片前按实测余量定容;nil=不限)。
	// 消费卡会话硬上限会被桌面合成/Overlay 挤占,超出余量的版本在此排队,
	// 而不是同毫秒抢会话撞 incompatible client key 后降级软编拖慢整轮。
	gpuSlots chan struct{}
	// cpuIdleFn 机器 CPU 是否闲置判定(GPU 槽满时据此决定本版改 CPU 软编辅助
	// 还是排队等槽;nil=不辅助,始终等槽)。引擎接线为 sysinfo 单次采样 <80%。
	cpuIdleFn func() bool

	// OnModeChange 实际编码模式变化时回调(可空;引擎接线为广播状态刷新)
	OnModeChange func(codec string)

	// 测试缝:非 nil 时代替真实进程行为(见 fallback_test.go)
	probeFn        func(ctx context.Context, codec string) bool
	runFn          func(ctx context.Context, args []string, totalSec float64, totalFrames int64, cb func(pct float64), stderrFile string, cpuLimited bool) error
	sessionProbeFn func(ctx context.Context, codec string, max int) int
	// 测试缝(分段并行,见 chunked_test.go):合并与合并产物校验
	mergeFn    func(ctx context.Context, args []string, stderrFile string) error
	validateFn func(ctx context.Context, file string, totalSec float64) error
}

// NewRunner 使用 assets_manifest.json 解析出的 runtime_bins/ffmpeg；空目录不推导相对路径。
func NewRunner(binDir string) *Runner {
	r := &Runner{binDir: binDir, failCooldown: defaultFailCooldown}
	if binDir != "" {
		r.FFmpeg = filepath.Join(binDir, "ffmpeg.exe")
		r.FFprobe = filepath.Join(binDir, "ffprobe.exe")
	}
	return r
}

// SetHardwareEncodeSlots 设定 NVENC 并发会话槽位数;<=0 表示不限(未探测/探测失败)。
func (r *Runner) SetHardwareEncodeSlots(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n <= 0 {
		r.gpuSlots = nil
		return
	}
	r.gpuSlots = make(chan struct{}, n)
}

// SetCPUIdleProbe 接线"机器 CPU 是否闲置"判定;nil 表示不启用 CPU 辅助。
func (r *Runner) SetCPUIdleProbe(fn func() bool) {
	r.mu.Lock()
	r.cpuIdleFn = fn
	r.mu.Unlock()
}

// acquireGPUSlot 占一个 NVENC 会话槽位,返回所占通道(供 releaseGPUSlot 按原通道释放:
// 续跑重定容换通道后,旧持槽者不能往新通道里还出幽灵槽位);nil 通道=未限直接放行。
// 已满时:CPU 闲置(2026-09-10 拍板②)则返回 cpuAssist=true 不排队(调用方改 CPU 软编辅助);
// 否则经 onLog 告知排队再阻塞等待;ctx 取消返回 ok=false。
func (r *Runner) acquireGPUSlot(ctx context.Context, onLog func(msg string)) (ch chan struct{}, cpuAssist, ok bool) {
	r.mu.Lock()
	slots := r.gpuSlots
	idleFn := r.cpuIdleFn
	r.mu.Unlock()
	if slots == nil {
		return nil, false, true
	}
	select {
	case slots <- struct{}{}:
		return slots, false, true
	default:
	}
	if idleFn != nil && idleFn() {
		if onLog != nil {
			onLog(fmt.Sprintf("GPU 编码槽位已满且 CPU 闲置,本版改用 %s 软编辅助执行", CPUCodec))
		}
		return nil, true, true
	}
	if onLog != nil {
		onLog("GPU 编码槽位已满(NVENC 会话余量限制),排队等待中")
	}
	select {
	case slots <- struct{}{}:
		return slots, false, true
	case <-ctx.Done():
		return nil, false, false
	}
}

func (r *Runner) releaseGPUSlot(ch chan struct{}) {
	if ch != nil {
		<-ch
	}
}

// Exist 自检:ffmpeg 与 ffprobe 成对执行 --version 检查,且仅接受 requiredMajorVersion 数字大版本。
// 清单资源对失败则整对回退系统 PATH;两类候选都必须满足数字大版本要求,空清单目录不猜相对路径。
// 成功时 Runner 路径固定为通过检查的那一套,Source 记录来源;可重复调用(重检)。
func (r *Runner) Exist() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var err error
	if r.binDir == "" {
		err = fmt.Errorf("资源清单未提供 FFmpeg 目录")
	} else {
		builtinFF := filepath.Join(r.binDir, "ffmpeg.exe")
		builtinFP := filepath.Join(r.binDir, "ffprobe.exe")
		_, err = checkPair(builtinFF, builtinFP, requiredMajorVersion)
		if err == nil {
			r.FFmpeg, r.FFprobe, r.Source = builtinFF, builtinFP, "内置"
			return nil
		}
	}
	// 命令选项跨数字大版本不兼容:内置失败时仅采纳大版本 8 的系统 PATH 候选。
	sysFF, sysFP, sysErr := systemPair(requiredMajorVersion)
	if sysErr == nil {
		r.FFmpeg, r.FFprobe, r.Source = sysFF, sysFP, "系统 PATH"
		return nil
	}
	r.Source = ""
	return fmt.Errorf("ffmpeg/ffprobe 不可用: 内置检查失败(%v); 系统 PATH 未找到或版本不匹配(%v)", err, sysErr)
}

// Snapshot 并发安全地读取当前连接快照(路径对 + 来源;未就绪时 Source 为空)。
func (r *Runner) Snapshot() (ffmpegPath, ffprobePath, source string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.FFmpeg, r.FFprobe, r.Source
}

// checkPair 成对执行 --version 自检(15s 超时),返回 ffmpeg 的完整版本串。
// want 非空时仅要求数字大版本一致;ffprobe 也必须与同目录 ffmpeg 同数字大版本。
func checkPair(ff, fp, want string) (string, error) {
	ffVer, err := checkVersion(ff, "ffmpeg", want)
	if err != nil {
		return "", err
	}
	if _, err := checkVersion(fp, "ffprobe", ffVer); err != nil {
		return ffVer, err
	}
	return ffVer, nil
}

// checkVersion 执行 --version 并返回完整版本串;wantVersion 非空时仅要求大版本一致。
func checkVersion(path, want, wantVersion string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("%s 不存在: %s", want, path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := HiddenCommand(ctx, path, "--version").CombinedOutput()
	// 判定以版本横幅为准,不看退出码:现钉的 n8.0 快照构建(gcc15.2/pthreads)
	// 其 --version 退出码是垃圾值(实测 8 / 0xabafb008 随 spawn 上下文漂移),
	// 但真实转码退出码正常;反之进程起不来/被拦截/闪崩时拿不到横幅,仍判失败。
	version := parseVersion(string(out), want)
	if version == "" {
		if err != nil {
			return "", fmt.Errorf("%s 自检失败: %v", want, err)
		}
		return "", fmt.Errorf("%s 输出异常: %.80s", want, out)
	}
	if wantVersion != "" && !sameMajorVersion(version, wantVersion) {
		return "", fmt.Errorf("%s 大版本不匹配: 需要 %s.x, 实际 %s", want, majorVersion(wantVersion), version)
	}
	return version, nil
}

// parseVersion 从 "<tool> version <ver> Copyright..." 横幅取完整版本串;取不到返回空。
func parseVersion(out, tool string) string {
	marker := tool + " version "
	i := strings.Index(out, marker)
	if i < 0 {
		return ""
	}
	fields := strings.Fields(out[i+len(marker):])
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// majorVersion 取首个数字大版本。n8.0/8.1/8.9 均返回 "8"。
func majorVersion(version string) string {
	version = strings.TrimPrefix(strings.TrimSpace(version), "n")
	return leadingDigits(version)
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

func sameMajorVersion(a, b string) bool {
	am, bm := majorVersion(a), majorVersion(b)
	return am != "" && am == bm
}

// systemPair 在系统 PATH 中查找 ffmpeg/ffprobe;仅当数字大版本与要求一致才采纳。
func systemPair(wantVersion string) (string, string, error) {
	if majorVersion(wantVersion) == "" {
		return "", "", fmt.Errorf("无有效数字大版本要求,不采纳系统 PATH")
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", "", fmt.Errorf("PATH 中未找到 ffmpeg")
	}
	fp, err := exec.LookPath("ffprobe")
	if err != nil {
		return "", "", fmt.Errorf("PATH 中未找到 ffprobe")
	}
	if _, err := checkPair(ff, fp, wantVersion); err != nil {
		return "", "", err
	}
	return ff, fp, nil
}

// tail 读取文件末尾最多 n 字节。
func tail(path string, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return ""
	}
	off := st.Size() - n
	if off < 0 {
		off = 0
	}
	buf := make([]byte, st.Size()-off)
	f.ReadAt(buf, off)
	return string(buf)
}

type ThreadConfig struct {
	Decoder       int
	Filter        int
	FilterComplex int
	Encoder       int
}

type threadConfigKey struct{}

func WithThreadConfig(ctx context.Context, cfg ThreadConfig) context.Context {
	return context.WithValue(ctx, threadConfigKey{}, normalizeThreadConfig(cfg))
}

func normalizeThreadConfig(cfg ThreadConfig) ThreadConfig {
	if cfg.Decoder < 1 {
		cfg.Decoder = 1
	}
	if cfg.Filter < 1 {
		cfg.Filter = 1
	}
	if cfg.FilterComplex < 1 {
		cfg.FilterComplex = 1
	}
	if cfg.Encoder < 1 {
		cfg.Encoder = 1
	}
	return cfg
}

func ThreadArgs(ctx context.Context, args []string) []string {
	cfg, _ := ctx.Value(threadConfigKey{}).(ThreadConfig)
	cfg = normalizeThreadConfig(cfg)
	out := []string{
		"-filter_threads", strconv.Itoa(cfg.Filter),
		"-filter_complex_threads", strconv.Itoa(cfg.FilterComplex),
	}
	for _, arg := range args {
		if arg == "-i" {
			out = append(out, "-threads", strconv.Itoa(cfg.Decoder))
		}
		out = append(out, arg)
	}
	if len(args) > 0 {
		last := len(out) - 1
		out = append(out[:last], append([]string{"-threads", strconv.Itoa(cfg.Encoder)}, out[last:]...)...)
	}
	return out
}

func SerialArgs(args []string) []string {
	return ThreadArgs(context.Background(), args)
}

// StepAttempts 单个子任务的最大尝试次数:第 1 次正常参数,第 2/3 次最低并发。
const StepAttempts = 3

// MinConcurrencyCtx 最低并发上下文:四类 FFmpeg 线程全 1(重试专用)。
func MinConcurrencyCtx(ctx context.Context) context.Context {
	return WithThreadConfig(ctx, ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 1})
}

type encodeAttemptKey struct{}

// WithEncodeAttempt 标记当前是第几次尝试(重试梯子,2026-09-10 拍板①):
// 1=正常参数;2=继续用 GPU(清上次失败的冷却标记);3=CPU 软编辅助。
func WithEncodeAttempt(ctx context.Context, n int) context.Context {
	return context.WithValue(ctx, encodeAttemptKey{}, n)
}

// EncodeAttempt 读当前尝试次数;未标记(直接调用 RunEncode)按 1 处理。
func EncodeAttempt(ctx context.Context) int {
	n, _ := ctx.Value(encodeAttemptKey{}).(int)
	if n < 1 {
		return 1
	}
	return n
}

// RunWithMinRetry 全流程子任务统一重试:attempt 收到当次实际生效的 ctx;
// 第 2/3 次强制最低并发;ctx 取消即停(不重试);三次全败返回最后一次错误。
func RunWithMinRetry(ctx context.Context, attempt func(ctx context.Context) error, onRetry func(n int, err error)) error {
	var last error
	for n := 1; n <= StepAttempts; n++ {
		actx := WithEncodeAttempt(ctx, n)
		if n > 1 {
			actx = MinConcurrencyCtx(actx)
		}
		last = attempt(actx)
		if last == nil || ctx.Err() != nil {
			return last
		}
		if n < StepAttempts && onRetry != nil {
			onRetry(n, last)
		}
	}
	return last
}

// Run 执行 ffmpeg。stderr 写 stderrFile（防管道缓冲死锁），失败 error 附 stderr 尾 3KB。
func (r *Runner) Run(ctx context.Context, args []string, stderrFile string) error {
	if stderrFile != "" {
		os.MkdirAll(filepath.Dir(stderrFile), 0o755)
	}
	ef, err := os.Create(stderrFile)
	if err != nil && stderrFile != "" {
		return err
	}
	if ef != nil {
		defer ef.Close()
	}
	cmd := HiddenCommand(ctx, r.FFmpeg, ThreadArgs(ctx, args)...)
	cmd.Stdout = io.Discard
	if ef != nil {
		cmd.Stderr = ef
	}
	if err := cmd.Run(); err != nil {
		detail := ""
		if stderrFile != "" {
			detail = tail(stderrFile, 3000)
		}
		return fmt.Errorf("ffmpeg 失败: %v\n%s", err, detail)
	}
	return nil
}

func (r *Runner) Output(ctx context.Context, args []string) ([]byte, error) {
	cmd := HiddenCommand(ctx, r.FFmpeg, ThreadArgs(ctx, args)...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg 失败: %v\n%s", err, output)
	}
	return output, nil
}

// ProbeDuration 读取媒体时长（秒）。
func (r *Runner) ProbeDuration(ctx context.Context, file string) (float64, error) {
	out, err := HiddenCommand(ctx, r.FFprobe,
		"-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", file).Output()
	if err != nil {
		return 0, err
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return 0, fmt.Errorf("时长为空")
	}
	return strconv.ParseFloat(v, 64)
}

// ProbeVideoStream 读取首个视频流的显示宽高与帧率。
// 编码宽高须先按 SAR 换算,再应用显示旋转;ffmpeg 解码默认 autorotate,画布口径必须一致。
func (r *Runner) ProbeVideoStream(ctx context.Context, file string) (w, h int, fps string, err error) {
	out, err := HiddenCommand(ctx, r.FFprobe,
		"-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,r_frame_rate,sample_aspect_ratio:stream_side_data=rotation", "-of", "json", file).Output()
	if err != nil {
		return 0, 0, "", err
	}
	var res struct {
		Streams []struct {
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			RFrameRate string `json:"r_frame_rate"`
			SAR        string `json:"sample_aspect_ratio"`
			SideData   []struct {
				Rotation int `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return 0, 0, "", err
	}
	if len(res.Streams) == 0 {
		return 0, 0, "", fmt.Errorf("无视频流")
	}
	s := res.Streams[0]
	w, h = s.Width, s.Height
	if parts := strings.FieldsFunc(s.SAR, func(c rune) bool { return c == ':' || c == '/' }); len(parts) == 2 {
		n, ne := strconv.ParseFloat(parts[0], 64)
		d, de := strconv.ParseFloat(parts[1], 64)
		if ne == nil && de == nil && n > 0 && d > 0 {
			w = int(math.Round(float64(w) * n / d))
		}
	}
	for _, sd := range s.SideData {
		if int(math.Abs(float64(sd.Rotation)))%180 == 90 {
			w, h = h, w
			break
		}
	}
	// 4:2:0 编码要求偶数尺寸。
	w += w % 2
	h += h % 2
	return w, h, s.RFrameRate, nil
}

// RunWithProgress 执行 ffmpeg 并按 out_time 回调进度（-progress pipe:1）。
// totalSec 为目标总时长；cb 收到 0~1 的估算百分比。
func (r *Runner) RunWithProgress(ctx context.Context, args []string, totalSec float64, cb func(pct float64), stderrFile string) error {
	return r.runWithProgress(ctx, args, totalSec, 0, cb, stderrFile, false)
}

// runWithProgress totalFrames>0 时按 frame= 行回调进度(帧数口径):
// 分段 -copyts 模式的 out_time 沿用母带原始时间轴(负起点+跳段),不能当进度;
// totalFrames=0 时保持 out_time_us ÷ totalSec 口径。
func (r *Runner) runWithProgress(ctx context.Context, args []string, totalSec float64, totalFrames int64, cb func(pct float64), stderrFile string, cpuLimited bool) error {
	full := append([]string{"-progress", "pipe:1", "-nostats"}, ThreadArgs(ctx, args)...)
	if stderrFile != "" {
		os.MkdirAll(filepath.Dir(stderrFile), 0o755)
	}
	ef, _ := os.Create(stderrFile)
	if ef != nil {
		defer ef.Close()
	}
	cmd := HiddenCommand(ctx, r.FFmpeg, full...)
	// 工作目录设为任务目录:GPU 色彩流水线的 program_opencl 只能吃相对文件名
	// (Windows 绝对路径的盘符冒号在 filter_complex 里无法可靠转义),
	// 而 kernel 源文件就落在这个目录。删掉这行会让 GPU 链找不到 kernel。
	if stderrFile != "" {
		cmd.Dir = filepath.Dir(stderrFile)
	}
	if ef != nil {
		cmd.Stderr = ef
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if cpuLimited {
		err = startCPULimitedCommand(cmd)
	} else {
		err = cmd.Start()
	}
	if err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 64*1024)
	for sc.Scan() {
		if cb == nil {
			continue
		}
		if totalFrames > 0 {
			if frame, ok := ParseFrameLine(sc.Text()); ok {
				pct := float64(frame) / float64(totalFrames)
				if pct > 1 {
					pct = 1
				}
				cb(pct)
			}
			continue
		}
		if seconds, ok := ParseProgressLine(sc.Text()); ok && totalSec > 0 {
			pct := seconds / totalSec
			if pct > 1 {
				pct = 1
			}
			cb(pct)
		}
	}
	if err := cmd.Wait(); err != nil {
		detail := ""
		if stderrFile != "" {
			detail = tail(stderrFile, 3000)
		}
		return fmt.Errorf("ffmpeg 失败: %v\n%s", err, detail)
	}
	if cb != nil {
		cb(1)
	}
	return nil
}

// ParseProgressLine 解析 -progress 行（抽出来便于测试）。
// 返回 (秒, ok)。
func ParseProgressLine(line string) (float64, bool) {
	if !strings.HasPrefix(line, "out_time_us=") {
		return 0, false
	}
	us, err := strconv.ParseInt(strings.TrimPrefix(line, "out_time_us="), 10, 64)
	if err != nil || us < 0 || us >= 9_000_000_000_000_000_000 {
		return 0, false
	}
	return float64(us) / 1e6, true
}

// ParseFrameLine 解析 -progress 的 frame= 行(已写出视频帧数)。返回 (帧数, ok)。
func ParseFrameLine(line string) (int64, bool) {
	if !strings.HasPrefix(line, "frame=") {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "frame=")), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// Downloader 带代理的下载器。
type Downloader struct {
	Proxy string // 空=直连
}

func (d *Downloader) client() *http.Client {
	tr := &http.Transport{}
	if d.Proxy != "" {
		if u, err := url.Parse(d.Proxy); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{Transport: tr, Timeout: 30 * time.Minute}
}

// Download 下载 URL 到 destPath（重试 3 次，cb 收百分比，总长未知时 cb 收 -1×已下载MB）。
func (d *Downloader) Download(ctx context.Context, urlStr, destPath string, cb func(pct float64)) error {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		if err := d.downloadOnce(ctx, urlStr, destPath, cb); err != nil {
			lastErr = err
			if attempt < 3 { // 末次失败后不再空等:没有第 4 次尝试,sleep 纯属延迟报错
				time.Sleep(time.Duration(attempt) * 2 * time.Second)
			}
			continue
		}
		return nil
	}
	return fmt.Errorf("下载失败（3 次重试后）: %v", lastErr)
}

func (d *Downloader) downloadOnce(ctx context.Context, urlStr, destPath string, cb func(pct float64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	resp, err := d.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer f.Close()
	total := resp.ContentLength
	var got int64
	buf := make([]byte, 256*1024)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			got += int64(n)
			if cb != nil && total > 0 {
				cb(float64(got) / float64(total))
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ExtractFFmpeg 从 zip 中仅提取 ffmpeg.exe/ffprobe.exe 到 destDir，拒绝 ZipSlip。
func ExtractFFmpeg(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	destAbs, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	found := map[string]bool{}
	for _, f := range zr.File {
		base := filepath.Base(f.Name)
		if base != "ffmpeg.exe" && base != "ffprobe.exe" {
			continue
		}
		dst := filepath.Join(destAbs, base)
		// ZipSlip 防护：目标必须位于 destDir 内
		if !strings.HasPrefix(dst, destAbs+string(os.PathSeparator)) && dst != destAbs {
			return fmt.Errorf("拒绝 ZipSlip 路径: %s", f.Name)
		}
		if err := os.MkdirAll(destAbs, 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		w, err := os.Create(dst)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(w, rc)
		w.Close()
		rc.Close()
		if err != nil {
			return err
		}
		found[base] = true
	}
	if !found["ffmpeg.exe"] || !found["ffprobe.exe"] {
		return fmt.Errorf("zip 中未找到 ffmpeg.exe/ffprobe.exe")
	}
	return nil
}
