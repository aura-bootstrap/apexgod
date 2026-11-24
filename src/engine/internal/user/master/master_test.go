package master

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/channel"
	"fengshen-slicer/engine/internal/shared/dataroot"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/dedup"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/scan"
)

func TestListEscaping(t *testing.T) {
	// 单引号转义规则：' → '\''
	p := `W:\proj\it's\seg_001.mp4`
	esc := strings.ReplaceAll(ffpath(p), `'`, `'\''`)
	line := "file '" + esc + "'"
	if !strings.Contains(line, `it'\''s`) {
		t.Fatalf("escape wrong: %s", line)
	}
	if strings.Contains(ffpath(p), `\`) {
		t.Fatal("ffpath should use forward slashes")
	}
}

func TestMinDurRule(t *testing.T) {
	// 裁剪下限规则（window=target_max；full=head_trim_max+1）：此处仅校验算术
	windowMin := 900.0
	fullMin := 1.5 + 1
	if fullMin != 2.5 {
		t.Fatalf("fullMin = %v", fullMin)
	}
	if windowMin <= fullMin {
		t.Fatal("sanity")
	}
}

// 删除语义:自定义母版校验不合格只报错、文件必须还在(用户原片);
// 拼接产物不合格则清理(防 Build 缓存复用坏母带)。无 ffprobe 时 ProbeDuration 必失败。
func TestValidateExternalKeepsUserFile(t *testing.T) {
	dir := t.TempDir()
	r := ffmpeg.NewRunner(filepath.Join(dir, "bin"))
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("不是视频"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	ext := mk("用户母版.mp4")
	if err := ValidateExternal(context.Background(), r, ext, 2.5); err == nil {
		t.Fatal("坏母版应校验失败")
	}
	if _, err := os.Stat(ext); err != nil {
		t.Fatalf("ValidateExternal 绝不删除用户文件: %v", err)
	}

	built := mk("master.mp4")
	if err := ValidateMaster(context.Background(), r, built, 2.5); err == nil {
		t.Fatal("坏拼接产物应校验失败")
	}
	if _, err := os.Stat(built); !os.IsNotExist(err) {
		t.Fatal("ValidateMaster 应删除不合格的拼接产物")
	}
}

func TestAVOffsetFix(t *testing.T) {
	// 正常 AAC 起始偏移(0.02~0.05s)不纠偏
	if _, ok := avOffsetFix(0, 0.046, true); ok {
		t.Fatal("0.046s 起始差应视为正常,不纠偏")
	}
	// 音频偏晚 1.476s:纠偏量原样返回
	d, ok := avOffsetFix(0, 1.476, true)
	if !ok || d != 1.476 {
		t.Fatalf("音频偏晚应纠偏: d=%v ok=%v", d, ok)
	}
	// 音频偏早(负向):纠偏量为负
	d, ok = avOffsetFix(0.5, 0, true)
	if !ok || d != -0.5 {
		t.Fatalf("音频偏早应纠偏: d=%v ok=%v", d, ok)
	}
	// 无音轨不纠偏
	if _, ok := avOffsetFix(0, 9, false); ok {
		t.Fatal("无音轨不应纠偏")
	}
}

func TestSegmentInputArgs(t *testing.T) {
	eq := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v want %v", got, want)
			}
		}
	}
	// 无纠偏+无裁头:单输入直给
	eq(segmentInputArgs(`W:\a\ep1.mp4`, 0, 0, false), "-i", "W:/a/ep1.mp4")
	// 无纠偏+裁头:单 -ss
	eq(segmentInputArgs("ep.mp4", 1.25, 0, false), "-ss", "1.25", "-i", "ep.mp4")
	// 纠偏:双 -ss 双输入,音频在 trim+delta 处裁
	eq(segmentInputArgs("ep.mp4", 2, 1.476, true),
		"-ss", "2.00", "-i", "ep.mp4", "-ss", "3.48", "-i", "ep.mp4")
	// 负向纠偏导致音频 seek<0 时钳 0
	eq(segmentInputArgs("ep.mp4", 0.1, -0.5, true),
		"-ss", "0.10", "-i", "ep.mp4", "-ss", "0.00", "-i", "ep.mp4")
}

// 12.2/12.3:真实母带单轮扫描出镜头边界,按时间升序、score 超阈值、耗时可观测。
func TestAnalyzeShots(t *testing.T) {
	master := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(master); err != nil {
		t.Skip("无测试母带")
	}
	r := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`)
	ctx := context.Background()
	t0 := time.Now()
	a, err := Analyze(ctx, r, master, 0.3, BadDetect{})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	cost := time.Since(t0)
	t.Logf("shots=%d cost=%.2fs", len(a.Shots), cost.Seconds())
	if len(a.Shots) == 0 {
		t.Fatal("clip45 应检出镜头边界")
	}
	prev := 0.0
	for i, s := range a.Shots {
		if s.T <= 0 || s.T > 45.3 {
			t.Fatalf("shot %d T=%v 越出母带时长", i, s.T)
		}
		if s.T < prev {
			t.Fatalf("shot %d T=%v 非升序(前一个 %v)", i, s.T, prev)
		}
		if s.Score <= 0.3 {
			t.Fatalf("shot %d score=%v 未超阈值", i, s.Score)
		}
		prev = s.T
	}
	// 高阈值单调性:阈值越高边界越少
	a2, err := Analyze(ctx, r, master, 0.6, BadDetect{})
	if err != nil {
		t.Fatalf("Analyze(0.6): %v", err)
	}
	if len(a2.Shots) > len(a.Shots) {
		t.Fatalf("阈值 0.6 边界 %d 多于阈值 0.3 的 %d", len(a2.Shots), len(a.Shots))
	}
}

// 13.2/13.3:同一轮解码产出黑帧/静帧区间,两口径分别成清单;BadDetect 关闭时 Bads 为空。
func TestAnalyzeBadIntervals(t *testing.T) {
	r := ffmpeg.NewRunner(`W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins`)
	if _, err := os.Stat(r.FFmpeg); err != nil {
		t.Skip("无内置 ffmpeg")
	}
	src := `W:\QoderCN\fs-build\clip45.mp4`
	if _, err := os.Stat(src); err != nil {
		t.Skip("无测试母带")
	}
	ctx := context.Background()
	// 构造样本:2s 黑场 + 3s 真实画面 + 1.5s 纯色静帧 + 1s 黑场
	dir := t.TempDir()
	sample := filepath.Join(dir, "bad.mp4")
	cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg,
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "color=black:s=320x576:r=25:d=2",
		"-i", ffpath(src),
		"-f", "lavfi", "-i", "color=red:s=320x576:r=25:d=1.5",
		"-f", "lavfi", "-i", "color=black:s=320x576:r=25:d=1",
		"-filter_complex", "[1:v]trim=5:8,setpts=PTS-STARTPTS,scale=320:576,setsar=1[v1];[0:v]setsar=1[v0];[2:v]setsar=1[v2];[3:v]setsar=1[v3];[v0][v1][v2][v3]concat=n=4:v=1[out]",
		"-map", "[out]", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-crf", "30", sample)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构造样本失败: %v\n%s", err, out)
	}
	a, err := Analyze(ctx, r, sample, 0.9, BadDetect{Enable: true, BlackMinDur: 0.5, BlackPixTh: 0.10, FreezeMinDur: 1.0})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	var blacks, freezes []dedup.BadInterval
	for _, b := range a.Bads {
		if b.Kind == "black" {
			blacks = append(blacks, b)
		} else if b.Kind == "freeze" {
			freezes = append(freezes, b)
		}
	}
	// 黑帧区间(源片质量口径):[0,2] 与 [6.5,7.5] 两处
	if len(blacks) != 2 {
		t.Fatalf("black intervals=%d want 2: %+v", len(blacks), blacks)
	}
	if math.Abs(blacks[0].Start) > 0.2 || math.Abs(blacks[0].End-2) > 0.2 {
		t.Fatalf("black[0]=%+v want [0,2]", blacks[0])
	}
	if blacks[1].Start < 6.0 || blacks[1].Start > 7.0 {
		t.Fatalf("black[1]=%+v want start~6.5", blacks[1])
	}
	// 静帧区间(另一口径):必须含覆盖红色纯色段 [5,6.5] 的一条
	found := false
	for _, f := range freezes {
		if f.Start <= 5.3 && f.End >= 6.2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("freeze covering red segment missing: %+v", freezes)
	}
	// 关闭检测:Bads 为空(与 R9 行为一致)
	a2, err := Analyze(ctx, r, sample, 0.9, BadDetect{})
	if err != nil {
		t.Fatalf("Analyze(off): %v", err)
	}
	if len(a2.Bads) != 0 {
		t.Fatalf("BadDetect off must yield no bads: %+v", a2.Bads)
	}
}

// 回归:concat demuxer 按每段最长流对齐偏移,AAC 补帧逐段累积进母带时间轴。
// 钳制目标须 Σmax(v,a):旧口径 Σvd 使音频比视频短 Σ补帧,8 段必超 0.1s 校验线。
func TestConcatClampAACPadding(t *testing.T) {
	binDir := `W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg`
	if _, err := os.Stat(filepath.Join(binDir, "ffmpeg.exe")); err != nil {
		if configRoot, cfgErr := dataroot.ConfigRoot(channel.User); cfgErr == nil {
			if assets, loadErr := assetclient.LoadDefault(configRoot); loadErr == nil {
				binDir = assets.FFmpegBinDir
			}
		}
	}
	r := ffmpeg.NewRunner(binDir)
	if _, err := os.Stat(r.FFmpeg); err != nil {
		t.Skip("无内置 ffmpeg")
	}
	ctx := context.Background()
	dir := t.TempDir()
	var segs []string
	for i := 0; i < 8; i++ {
		seg := filepath.Join(dir, fmt.Sprintf("seg_%02d.mp4", i))
		cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg,
			"-y", "-v", "error",
			"-f", "lavfi", "-i", "color=s=64x64:r=30:d=2",
			"-f", "lavfi", "-i", "sine=frequency=440:duration=2.02",
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "30", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-ar", "44100", "-ac", "2", seg)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("合成分段 %d 失败: %v\n%s", i, err, out)
		}
		segs = append(segs, seg)
	}
	enc := config.EncodingCfg{Encoder: config.EncoderCfg{Codec: "libx264", Preset: "veryfast"}}
	spec := config.SpecCfg{OutputSpec: config.OutputSpecCfg{
		VideoTargetBitrate: "500k", VideoMaxBitrate: "1000k", VideoBufferSize: "2000k",
		AudioBitrate: "128k", AudioSampleRateHz: 44100}}
	masterPath, err := concatSegments(ctx, r, segs, enc, spec, dir, dir, 16, nil, nil)
	if err != nil {
		t.Fatalf("concatSegments: %v", err)
	}
	if err := ValidateMaster(ctx, r, masterPath, 1); err != nil {
		t.Fatalf("多段 AAC 补帧场景母带校验必须过: %v", err)
	}
	vd, ad, err := streamDurations(ctx, r, masterPath)
	if err != nil {
		t.Fatalf("streamDurations: %v", err)
	}
	t.Logf("master v=%.3f a=%.3f diff=%.3f", vd, ad, vd-ad)
}

// 混合画幅回归:母带画布按首集显示尺寸(含旋转)确定,其余集等比补边;
// 所有分段与母带都必须输出 SAR=1:1,不得把比例补偿留给播放器。
func TestBuildNormalizesDisplayAspectRotationAndSAR(t *testing.T) {
	binDir := `W:\github.com\aura-bootstrap\fengshen-slicer\assets\runtime_bins\ffmpeg`
	r := ffmpeg.NewRunner(binDir)
	if _, err := os.Stat(r.FFmpeg); err != nil {
		t.Skip("无内置 ffmpeg")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	ctx = ffmpeg.WithThreadConfig(ctx, ffmpeg.ThreadConfig{Decoder: 1, Filter: 1, FilterComplex: 1, Encoder: 2})
	dir := t.TempDir()
	makeSource := func(path, size, color string) {
		t.Helper()
		cmd := ffmpeg.HiddenCommand(ctx, r.FFmpeg, "-y", "-v", "error",
			"-f", "lavfi", "-i", fmt.Sprintf("color=c=%s:s=%s:r=25:d=1", color, size),
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=1",
			"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-shortest", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("构造源片失败: %v\n%s", err, out)
		}
	}
	// 首集编码尺寸 576x320,显示旋转 90°,所以母带画布必须为 320x576。
	base := filepath.Join(dir, "rotation-base.mp4")
	portrait := filepath.Join(dir, "001.mp4")
	landscape := filepath.Join(dir, "002.mp4")
	makeSource(base, "576x320", "blue")
	if out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, "-y", "-v", "error",
		"-display_rotation:v:0", "90", "-i", base, "-c", "copy", portrait).CombinedOutput(); err != nil {
		t.Fatalf("写入显示旋转失败: %v\n%s", err, out)
	}
	makeSource(landscape, "576x320", "red")
	enc := config.EncodingCfg{Encoder: config.EncoderCfg{Codec: "libx264", Preset: "veryfast"}}
	spec := config.SpecCfg{OutputSpec: config.OutputSpecCfg{
		VideoTargetBitrate: "500k", VideoMaxBitrate: "1000k", VideoBufferSize: "2000k",
		AudioBitrate: "128k", AudioSampleRateHz: 48000}}
	masterPath, err := Build(ctx, r, []scan.Episode{{Num: 1, Path: portrait, Dur: 1}, {Num: 2, Path: landscape, Dur: 1}},
		map[string]float64{}, enc, spec, dir, nil, nil)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, path := range []string{filepath.Join(dir, "segments", "seg_001.mp4"), filepath.Join(dir, "segments", "seg_002.mp4"), masterPath} {
		out, err := ffmpeg.HiddenCommand(ctx, r.FFprobe, "-v", "error", "-select_streams", "v:0",
			"-show_entries", "stream=width,height,sample_aspect_ratio,display_aspect_ratio", "-of", "json", path).Output()
		if err != nil {
			t.Fatalf("探测 %s: %v", path, err)
		}
		var info struct {
			Streams []struct {
				Width  int    `json:"width"`
				Height int    `json:"height"`
				SAR    string `json:"sample_aspect_ratio"`
				DAR    string `json:"display_aspect_ratio"`
			} `json:"streams"`
		}
		if err := json.Unmarshal(out, &info); err != nil || len(info.Streams) != 1 {
			t.Fatalf("解析视频参数失败: %v %s", err, out)
		}
		got := info.Streams[0]
		if got.Width != 320 || got.Height != 576 || got.SAR != "1:1" || got.DAR != "5:9" {
			t.Fatalf("%s 显示参数异常: %+v", filepath.Base(path), got)
		}
	}
	// 横屏红场应等比放在竖屏画布中央:顶部为补边黑色,中心仍为红色。
	seg := filepath.Join(dir, "segments", "seg_002.mp4")
	pixel := func(x, y int) []byte {
		t.Helper()
		out, err := ffmpeg.HiddenCommand(ctx, r.FFmpeg, "-v", "error", "-i", seg,
			"-vf", fmt.Sprintf("crop=1:1:%d:%d:exact=1", x, y), "-frames:v", "1",
			"-f", "rawvideo", "-pix_fmt", "rgb24", "-").Output()
		if err != nil || len(out) != 3 {
			t.Fatalf("读取像素(%d,%d)失败: %v len=%d", x, y, err, len(out))
		}
		return out
	}
	if top := pixel(160, 10); top[0] > 20 || top[1] > 20 || top[2] > 20 {
		t.Fatalf("横屏素材未居中补边,顶部像素=%v", top)
	}
	if center := pixel(160, 288); center[0] < 180 || center[1] > 60 || center[2] > 60 {
		t.Fatalf("横屏素材中心内容异常,像素=%v", center)
	}
}
