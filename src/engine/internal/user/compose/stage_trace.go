package compose

import (
	"context"
	"fmt"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// 逐版本流程痕迹:每条成片在 Version 内采集六域(剪辑/去重/蒙版/编码/规格/并发)的
// 实际执行状态,成功后摘要进运行日志、逐项明细走诊断级。
// 判据一律取自真实执行分支——分段并行看 chunkBuild 是否被调用、GPU 色彩看 kernel
// 是否真落盘、文字层看渲染是否真成功——不按配置开关推断"应该执行了"。

type stageDebugKey struct{}
type traditionalEditingSkippedKey struct{}

// WithTraditionalEditingSkipped marks highlight composition so diagnostics cannot imply that
// traditional editing ran. Ordinary Run never sets this marker.
func WithTraditionalEditingSkipped(ctx context.Context) context.Context {
	return context.WithValue(ctx, traditionalEditingSkippedKey{}, true)
}

func traditionalEditingSkipped(ctx context.Context) bool {
	skipped, _ := ctx.Value(traditionalEditingSkippedKey{}).(bool)
	return skipped
}

// WithStageDebug 接线诊断级明细输出。未接线时明细静默丢弃,摘要不受影响。
func WithStageDebug(ctx context.Context, fn func(msg string)) context.Context {
	return context.WithValue(ctx, stageDebugKey{}, fn)
}

func stageDebug(ctx context.Context, msg string) {
	if fn, _ := ctx.Value(stageDebugKey{}).(func(string)); fn != nil {
		fn(msg)
	}
}

type stageTrace struct {
	clipMode                  string
	traditionalEditingSkipped bool
	bookendIntro              bool
	bookendOutro              bool

	videoParts int
	audioParts int
	videoChain string
	audioChain string
	gpuColor   bool

	declaredDur   bool
	displayMatrix bool
	metaJitter    bool

	template      bool
	textRequested int
	textRendered  int

	codec string

	chunked bool
	chunks  int

	sizeMB float64
}

func stageOnOff(on bool) string {
	if on {
		return "开"
	}
	return "关"
}

// Summary 是运行日志可见的域级摘要:只报执行/未启用/降级与计数,不含任何参数值
// (裁剪区间/fps/crf/文案/颜色等一律只进 Details)。
func (t *stageTrace) Summary() string {
	clip := "已执行"
	if t.bookendIntro || t.bookendOutro {
		clip = "已执行(含片头片尾)"
	}
	if t.traditionalEditingSkipped {
		clip = "跳过(高光)"
	}
	dedup := fmt.Sprintf("已执行(视频%d项/音频%d项)", t.videoParts, t.audioParts)
	if t.videoParts == 0 && t.audioParts == 0 {
		dedup = "未生效(本版无变换)"
	}
	mask := "未启用"
	switch {
	case t.textRequested > t.textRendered:
		mask = fmt.Sprintf("降级(文字%d/%d)", t.textRendered, t.textRequested)
	case t.template || t.textRendered > 0:
		mask = "已执行"
	}
	encode := "已执行(软编"
	if ffmpeg.IsHardwareCodec(t.codec) {
		encode = "已执行(硬编"
	}
	if t.gpuColor {
		encode += ",色彩=GPU)"
	} else {
		encode += ",色彩=CPU)"
	}
	concurrency := "已执行(整段编码)"
	if t.chunked {
		concurrency = fmt.Sprintf("已执行(分段并行%d路)", t.chunks)
	}
	return fmt.Sprintf("流程核对: 剪辑=%s 去重=%s 蒙版=%s 编码=%s 规格=已执行 并发=%s",
		clip, dedup, mask, encode, concurrency)
}

// Details 是诊断级逐项明细,含参数值,仅 internal flavor 落盘。
func (t *stageTrace) Details() []string {
	chunks := "未分段"
	if t.chunked {
		chunks = fmt.Sprintf("%d路", t.chunks)
	}
	clipDetail := fmt.Sprintf("剪辑: 模式=%s 片头=%s 片尾=%s", t.clipMode, stageOnOff(t.bookendIntro), stageOnOff(t.bookendOutro))
	if t.traditionalEditingSkipped {
		clipDetail = "剪辑=跳过(高光)"
	}
	lines := []string{
		clipDetail,
		fmt.Sprintf("去重: 视频滤镜%d项 音频滤镜%d项 显示矩阵=%s 声明时长=%s 元数据伪装=%s",
			t.videoParts, t.audioParts, stageOnOff(t.displayMatrix), stageOnOff(t.declaredDur), stageOnOff(t.metaJitter)),
		fmt.Sprintf("蒙版: 模板融合=%s 文字层=%d/%d", stageOnOff(t.template), t.textRendered, t.textRequested),
		fmt.Sprintf("编码: %s GPU色彩=%s", t.codec, stageOnOff(t.gpuColor)),
		fmt.Sprintf("规格: 产物%.1fMB 体积门槛=已过", t.sizeMB),
		fmt.Sprintf("并发: 分段并行=%s", chunks),
	}
	if t.videoChain != "" {
		lines = append(lines, "去重/视频链: "+t.videoChain)
	}
	if t.audioChain != "" {
		lines = append(lines, "去重/音频链: "+t.audioChain)
	}
	if t.gpuColor {
		lines = append(lines, "去重/色彩搬运=OpenCL kernel(视频链中色彩项由 kernel 执行,其余仍走 CPU 滤镜)")
	}
	return lines
}
