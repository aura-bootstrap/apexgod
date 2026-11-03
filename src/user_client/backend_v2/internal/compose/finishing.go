package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/dedup"
	"fengshen-slicer/internal/ffmpeg"
	"fengshen-slicer/internal/fusion"
)

// A session owns the shuffled template bag and keeps each version's selection
// stable across encoder retries. Sessions never share selections across tasks.
type finishSession struct {
	pool     *fusion.Pool
	mu       sync.Mutex
	selected map[int]string
	nextSeq  int
}

func (s *finishSession) selectTemplate(seq int) string {
	if s == nil || s.pool == nil || seq < 1 {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Assign logical output order, independent of parallel worker arrival.
	for s.nextSeq < seq {
		s.nextSeq++
		s.selected[s.nextSeq] = s.pool.Next()
	}
	return s.selected[seq]
}

type finishSessionKey struct{}

func finishingEnabled(cfg *config.Config) bool {
	return cfg.Clip.Bookends.IntroEnabled || cfg.Clip.Bookends.OutroEnabled || cfg.Overlay.TemplateFusion.Enabled
}

// Finishing errors require repairing local media or resources. Retrying an
// encoder cannot fix them; the engine stops the task with versions still pending.
type finishingError struct{ err error }

func (e *finishingError) Error() string { return e.err.Error() }
func (e *finishingError) Unwrap() error { return e.err }
func IsFinishingError(err error) bool {
	var target *finishingError
	return errors.As(err, &target)
}

// ValidateBookendMedia probes before version reservation so damaged or audio-only
// files can be repaired without consuming the task's pending versions.
func ValidateBookendMedia(ctx context.Context, r *ffmpeg.Runner, cfg *config.Config) error {
	for _, item := range []struct {
		enabled    bool
		path, name string
	}{
		{cfg.Clip.Bookends.IntroEnabled, cfg.Clip.Bookends.IntroPath, "片头"},
		{cfg.Clip.Bookends.OutroEnabled, cfg.Clip.Bookends.OutroPath, "片尾"},
	} {
		if item.enabled {
			if _, err := probeFinishMedia(ctx, r, item.path); err != nil {
				return fmt.Errorf("%s: %w", item.name, err)
			}
		}
	}
	return nil
}

// PrepareFinishing validates local selections before the task starts rendering.
func PrepareFinishing(ctx context.Context, cfg *config.Config) (context.Context, error) {
	exe, err := os.Executable()
	if err != nil {
		return ctx, fmt.Errorf("无法定位内置模板: %w", err)
	}
	return prepareFinishingAt(ctx, cfg, filepath.Dir(exe))
}

func prepareFinishingAt(ctx context.Context, cfg *config.Config, exeDir string) (context.Context, error) {
	if !finishingEnabled(cfg) {
		return ctx, nil
	}
	for _, item := range []struct {
		enabled    bool
		path, name string
	}{
		{cfg.Clip.Bookends.IntroEnabled, cfg.Clip.Bookends.IntroPath, "片头"},
		{cfg.Clip.Bookends.OutroEnabled, cfg.Clip.Bookends.OutroPath, "片尾"},
	} {
		if item.enabled {
			if err := localMediaFile(item.path); err != nil {
				return ctx, fmt.Errorf("%s: %w", item.name, err)
			}
		}
	}
	s := &finishSession{selected: make(map[int]string)}
	if cfg.Overlay.TemplateFusion.Enabled {
		f := cfg.Overlay.TemplateFusion
		if math.IsNaN(f.SkipSeconds) || math.IsInf(f.SkipSeconds, 0) || f.SkipSeconds < 0 ||
			math.IsNaN(f.Opacity) || math.IsInf(f.Opacity, 0) || f.Opacity <= 0 || f.Opacity > 1 {
			return ctx, fmt.Errorf("模板融合的延迟或透明度无效")
		}
		directory, err := fusion.BundledDirectory(exeDir, f.Mode)
		if err != nil {
			return ctx, err
		}
		s.pool, err = fusion.NewPool(directory)
		if err != nil {
			return ctx, fmt.Errorf("内置模板 %s 不完整，请使用包含模板资源的完整程序包: %w", f.Mode, err)
		}
	}
	return context.WithValue(ctx, finishSessionKey{}, s), nil
}

func localMediaFile(path string) error {
	p := strings.TrimSpace(path)
	if p == "" || strings.Contains(p, "://") || strings.HasPrefix(p, "\\\\") || strings.HasPrefix(p, "//") {
		return fmt.Errorf("请选择本地媒体文件")
	}
	info, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("无法读取媒体文件 %q: %w", p, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("不是普通媒体文件: %s", p)
	}
	return nil
}

func sameMediaFile(a, b string) bool {
	aa, ea := filepath.Abs(a)
	bb, eb := filepath.Abs(b)
	if ea == nil && eb == nil && strings.EqualFold(aa, bb) {
		return true
	}
	ai, ea := os.Stat(a)
	bi, eb := os.Stat(b)
	return ea == nil && eb == nil && os.SameFile(ai, bi)
}

type finishMedia struct {
	path                   string
	duration               float64
	width, height          int
	fps                    string
	sar                    string
	videoStart, audioStart float64
	audio                  bool
}

// Probe video duration rather than container duration: audio padding must not
// turn into a frozen extra tail. FFmpeg handles display rotation on decode.
func probeFinishMedia(ctx context.Context, r *ffmpeg.Runner, path string) (finishMedia, error) {
	m := finishMedia{path: path}
	if err := localMediaFile(path); err != nil {
		return m, err
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := ffmpeg.HiddenCommand(pctx, r.FFprobe, "-v", "error",
		"-protocol_whitelist", "file,pipe", "-show_entries",
		"stream=codec_type,width,height,avg_frame_rate,r_frame_rate,sample_aspect_ratio,start_time,duration:format=duration", "-of", "json", path).Output()
	if err != nil {
		return m, fmt.Errorf("媒体探测失败 %q: %w", path, err)
	}
	var data struct {
		Streams []struct {
			Kind     string `json:"codec_type"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
			FPS      string `json:"avg_frame_rate"`
			RFPS     string `json:"r_frame_rate"`
			Duration string `json:"duration"`
			Start    string `json:"start_time"`
			SAR      string `json:"sample_aspect_ratio"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return m, err
	}
	for _, stream := range data.Streams {
		if stream.Kind == "audio" && !m.audio {
			m.audio = true
			m.audioStart, _ = strconv.ParseFloat(stream.Start, 64)
		}
		if stream.Kind == "video" && m.width == 0 {
			m.width, m.height, m.fps, m.sar = stream.Width, stream.Height, stream.FPS, stream.SAR
			m.videoStart, _ = strconv.ParseFloat(stream.Start, 64)
			if !validFinishFPS(m.fps) {
				m.fps = stream.RFPS
			}
			m.duration, _ = strconv.ParseFloat(stream.Duration, 64)
		}
	}
	if m.duration <= 0 {
		m.duration, _ = strconv.ParseFloat(data.Format.Duration, 64)
	}
	if m.width < 1 || m.height < 1 || !validFinishFPS(m.fps) || m.duration <= 0 || math.IsNaN(m.duration) || math.IsInf(m.duration, 0) {
		return m, fmt.Errorf("媒体没有有效的视频尺寸、帧率或时长: %s", path)
	}
	return m, nil
}

// probeFinishImage 只取静态模板图的尺寸;PNG 没有有意义的时长与帧率。
func probeFinishImage(ctx context.Context, r *ffmpeg.Runner, path string) (int, int, error) {
	if err := localMediaFile(path); err != nil {
		return 0, 0, err
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := ffmpeg.HiddenCommand(pctx, r.FFprobe, "-v", "error",
		"-protocol_whitelist", "file,pipe", "-show_entries",
		"stream=codec_type,width,height", "-of", "json", path).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("模板图探测失败 %q: %w", path, err)
	}
	var data struct {
		Streams []struct {
			Kind   string `json:"codec_type"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &data); err != nil {
		return 0, 0, err
	}
	for _, stream := range data.Streams {
		if stream.Kind == "video" && stream.Width > 0 && stream.Height > 0 {
			return stream.Width, stream.Height, nil
		}
	}
	return 0, 0, fmt.Errorf("模板图缺少有效视频流: %s", path)
}

func validFinishFPS(v string) bool {
	parts := strings.Split(v, "/")
	if len(parts) > 2 {
		return false
	}
	n, err := strconv.ParseFloat(parts[0], 64)
	if err != nil {
		return false
	}
	if len(parts) == 2 {
		d, err := strconv.ParseFloat(parts[1], 64)
		if err != nil || d <= 0 {
			return false
		}
		n /= d
	}
	return n > 0 && n <= 1000 && !math.IsNaN(n) && !math.IsInf(n, 0)
}

type finishPlan struct {
	intro, outro  *finishMedia
	template      string
	templateW     int
	templateH     int
	anim          fusion.Animation
	skip, opacity float64
}

func prepareFinishPlan(ctx context.Context, r *ffmpeg.Runner, cfg *config.Config, seq int, masterPath, outPath string) (_ *finishPlan, err error) {
	defer func() {
		if err != nil && !IsFinishingError(err) {
			err = &finishingError{err: err}
		}
	}()

	if !finishingEnabled(cfg) {
		return nil, nil
	}
	s, _ := ctx.Value(finishSessionKey{}).(*finishSession)
	if s == nil {
		ctx, err = PrepareFinishing(ctx, cfg)
		if err != nil {
			return nil, err
		}
		s = ctx.Value(finishSessionKey{}).(*finishSession)
	}
	p := &finishPlan{skip: cfg.Overlay.TemplateFusion.SkipSeconds, opacity: cfg.Overlay.TemplateFusion.Opacity}
	for _, item := range []struct {
		enabled    bool
		path, name string
		dst        **finishMedia
	}{
		{cfg.Clip.Bookends.IntroEnabled, cfg.Clip.Bookends.IntroPath, "片头", &p.intro},
		{cfg.Clip.Bookends.OutroEnabled, cfg.Clip.Bookends.OutroPath, "片尾", &p.outro},
	} {
		if !item.enabled {
			continue
		}
		if sameMediaFile(item.path, outPath) {
			return nil, fmt.Errorf("%s文件不能与输出文件相同", item.name)
		}
		m, probeErr := probeFinishMedia(ctx, r, item.path)
		if probeErr != nil {
			return nil, fmt.Errorf("%s: %w", item.name, probeErr)
		}
		*item.dst = &m
	}
	if cfg.Overlay.TemplateFusion.Enabled {
		selected := s.selectTemplate(seq)
		if selected == "" {
			return nil, fmt.Errorf("模板目录中没有可用的 PNG")
		}
		if sameMediaFile(selected, outPath) || sameMediaFile(selected, masterPath) {
			return nil, fmt.Errorf("模板不能与母带或输出文件相同")
		}
		p.template = selected
		p.anim = fusion.NewAnimation(seq)
		if p.templateW, p.templateH, err = probeFinishImage(ctx, r, p.template); err != nil {
			return nil, fmt.Errorf("模板: %w", err)
		}
	}
	return p, nil
}

func finishAspectRatio(v string) float64 {
	parts := strings.FieldsFunc(v, func(c rune) bool { return c == ':' || c == '/' })
	if len(parts) != 2 {
		return 0
	}
	n, ne := strconv.ParseFloat(parts[0], 64)
	d, de := strconv.ParseFloat(parts[1], 64)
	if ne != nil || de != nil || n <= 0 || d <= 0 {
		return 0
	}
	ratio := n / d
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return 0
	}
	return ratio
}

func finishSeconds(v float64) string { return strconv.FormatFloat(v, 'f', 9, 64) }

// buildTemplateChain 把静态 PNG 模板实时动画化:loop 单次解码,边缘扩透明边后
// 正弦摆动+窗口漂移(幅度/周期/相位按版本号确定),mode2 再叠时域噪点;
// 放大到成片尺寸并套用透明度后按 skip 偏移时间轴,供 overlay 取用。
func buildTemplateChain(p *finishPlan, cfg *config.Config, input, w, h int) string {
	a := p.anim
	tw, th := p.templateW, p.templateH
	margin := int(math.Ceil(math.Max(float64(tw)/2*a.RotateAmp+a.DriftX, float64(th)/2*a.RotateAmp+a.DriftY))) + 2
	chain := fmt.Sprintf("[%d:v:0]loop=loop=-1:size=1,fps=15,format=rgba,pad=iw+%d:ih+%d:%d:%d:color=0x00000000,rotate='%s*sin(2*PI*t/%s+%s)':fillcolor=none:c=none,crop=%d:%d:'%d+%s*sin(2*PI*t/%s+%s)':'%d+%s*cos(2*PI*t/%s+%s)'",
		input, 2*margin, 2*margin, margin, margin,
		finishSeconds(a.RotateAmp*a.RotateSign), finishSeconds(a.RotateSec), finishSeconds(a.Phase1),
		tw, th,
		margin, finishSeconds(a.DriftX), finishSeconds(a.DriftXSec), finishSeconds(a.Phase2),
		margin, finishSeconds(a.DriftY), finishSeconds(a.DriftYSec), finishSeconds(a.Phase3))
	if cfg.Overlay.TemplateFusion.Mode == "mode2" {
		chain += fmt.Sprintf(",noise=alls=%d:allf=t+u:all_seed=%d", a.NoiseLevel, a.NoiseSeed)
	}
	return chain + fmt.Sprintf(",scale=%d:%d,colorchannelmixer=aa=%s,setsar=1,settb=AVTB,setpts=PTS+%s/TB[template]", w, h, finishSeconds(p.opacity), finishSeconds(p.skip))
}

func buildFinishArgs(p *finishPlan, body finishMedia, params *dedup.Params, cfg *config.Config, codec, preset, out string) ([]string, float64) {
	media := []finishMedia{body}
	introIdx, outroIdx := -1, -1
	if p.intro != nil {
		introIdx = len(media)
		media = append(media, *p.intro)
	}
	if p.outro != nil {
		outroIdx = len(media)
		media = append(media, *p.outro)
	}
	args := []string{"-y"}
	for _, m := range media {
		args = append(args, "-protocol_whitelist", "file,pipe", "-i", ffpath(m.path))
	}
	useTemplate := p.template != "" && p.skip < body.duration
	if useTemplate {
		args = append(args, "-protocol_whitelist", "file,pipe", "-i", ffpath(p.template))
	}
	w, h := body.width, body.height
	if ratio := finishAspectRatio(body.sar); ratio > 0 {
		w = int(math.Round(float64(w) * ratio))
	}
	// Encoders requiring 4:2:0 cannot accept odd dimensions.
	w += w % 2
	h += h % 2
	rate := cfg.Spec.OutputSpec.AudioSampleRateHz
	if rate <= 0 {
		rate = 48000
	}
	var graph []string
	for i, m := range media {
		graph = append(graph, fmt.Sprintf("[%d:v:0]setpts=PTS-STARTPTS,scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=%s,settb=AVTB,trim=duration=%s[v%d]", i, w, h, w, h, body.fps, finishSeconds(m.duration), i))
		if m.audio {
			graph = append(graph, fmt.Sprintf("[%d:a:0]asetpts=PTS-STARTPTS+%s/TB,aresample=%d:async=1:first_pts=0,aformat=sample_fmts=fltp:sample_rates=%d:channel_layouts=stereo,apad,atrim=duration=%s[a%d]", i, finishSeconds(m.audioStart-m.videoStart), rate, rate, finishSeconds(m.duration), i))
		} else {
			graph = append(graph, fmt.Sprintf("anullsrc=r=%d:cl=stereo,atrim=duration=%s,asetpts=PTS-STARTPTS[a%d]", rate, finishSeconds(m.duration), i))
		}
	}
	bodyLabel := "v0"
	if useTemplate {
		graph = append(graph, buildTemplateChain(p, cfg, len(media), w, h))
		graph = append(graph, fmt.Sprintf("[v0][template]overlay=x=0:y=0:format=auto:shortest=0:eof_action=pass:repeatlast=0:enable='gte(t,%s)',format=yuv420p,trim=duration=%s[vbody]", finishSeconds(p.skip), finishSeconds(body.duration)))
		bodyLabel = "vbody"
	}
	var ordered strings.Builder
	total := body.duration
	if introIdx >= 0 {
		fmt.Fprintf(&ordered, "[v%d][a%d]", introIdx, introIdx)
		total += p.intro.duration
	}
	fmt.Fprintf(&ordered, "[%s][a0]", bodyLabel)
	if outroIdx >= 0 {
		fmt.Fprintf(&ordered, "[v%d][a%d]", outroIdx, outroIdx)
		total += p.outro.duration
	}
	graph = append(graph, fmt.Sprintf("%sconcat=n=%d:v=1:a=1[vout][aout]", ordered.String(), len(media)))
	args = append(args, "-filter_complex", strings.Join(graph, ";"), "-map", "[vout]", "-map", "[aout]", "-t", finishSeconds(total), "-max_muxing_queue_size", "4096")
	return append(args, encodeTail(params, cfg, codec, preset, out)...), total
}

func (p *finishPlan) apply(ctx context.Context, r *ffmpeg.Runner, params *dedup.Params, cfg *config.Config, bodyPath, workDir string, onLog func(string), onProgress func(float64)) error {
	body, err := probeFinishMedia(ctx, r, bodyPath)
	if err != nil {
		return err
	}
	if p.intro == nil && p.outro == nil && (p.template == "" || p.skip >= body.duration) {
		if onProgress != nil {
			onProgress(1)
		}
		return nil
	}
	file, err := os.CreateTemp(filepath.Dir(bodyPath), ".fengshen-finish-*.mp4")
	if err != nil {
		return err
	}
	target := file.Name()
	if err = file.Close(); err != nil {
		os.Remove(target)
		return err
	}
	defer os.Remove(target)
	_, total := buildFinishArgs(p, body, params, cfg, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, target)
	build := func(codec, preset string, _ bool) []string {
		a, _ := buildFinishArgs(p, body, params, cfg, codec, preset, target)
		return a
	}
	logPath := filepath.Join(workDir, filepath.Base(target)+".log")
	if err = r.RunEncode(ctx, cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset, build, nil, total, 0, onProgress, logPath, target, onLog); err != nil {
		return fmt.Errorf("融合或片头片尾拼接失败: %w", err)
	}
	finished, err := probeFinishMedia(ctx, r, target)
	if err != nil {
		return err
	}
	if math.Abs(finished.duration-total) > 0.25 {
		return fmt.Errorf("成片时长不符合拼接结果: 实际 %.3f 秒，预期 %.3f 秒", finished.duration, total)
	}
	if err = os.Rename(target, bodyPath); err != nil {
		return fmt.Errorf("替换完成的视频失败: %w", err)
	}
	return nil
}
