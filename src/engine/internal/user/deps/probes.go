package deps

// probes.go 生产探针接线:每个探针都是既有子系统的薄包装(真跑功能,不猜版本串)。
// 单元测试不走这里 —— 直接向 Registry 注入假探针(见 deps_test.go)。

import (
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/shared/fusion"
	"fengshen-slicer/engine/internal/shared/textimg"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/generationapi"
	"fengshen-slicer/engine/internal/user/timbre"
)

// Env 生产探针接线句柄,由 cmd/engine 从真实子系统字段填充。
type Env struct {
	Mode        string
	ModelCenter func(context.Context) (Snapshot, error) // 只读 integration 接线；nil 明确 degraded
	Edition     Edition
	ExeDir      string
	VoiceDir    string                // 音色库目录(绝对路径直接使用;相对路径相对 ExeDir 解析);空 = "voices"
	FontsDir    string                // 字体目录;空 = ExeDir/fonts(未安装 assets 清单时的回退)
	FontPath    string                // 全局字体回落(config env.font);FontsDir 有字体时优先用目录内字体
	Runner      *ffmpeg.Runner        // ffmpeg 成对自检 + OpenCL 最小真跑 + 音色样本 ffprobe 解码
	Guard       *cardkey.Guard        // cardkey 服务端真实往返(共享探针,两模式同一实现)
	GenAPI      *generationapi.Client // 生成服务 Health 真实往返 + opencv_haar 正脸检测信号(user 版)
	Local       LocalChecks           // dev 版本地能力项闭包(不做远端往返)
	Assets      assetclient.Assets    // 启动期资源清单解析结果;清单缺失时为 Fallback
	AssetsErr   error                 // 清单不可用原因;nil = 清单就绪
}

// LocalChecks 开发版本地就绪检查闭包;cmd 侧接真实本地子系统
// (V3 引擎/存储/开发模板仓库、V3 配置缓存本地读、本地生成端点 Health)。
type LocalChecks struct {
	Generation  func(ctx context.Context) error
	ModelConfig func(ctx context.Context) error
	FaceDetect  func(ctx context.Context) error
}

// NewProductionRegistry 按 Env 接线生产注册表。所有 id 只注册一次;
// generation/facedetect 的语义随 Edition 切换(user=远端真实往返,dev=本地能力项)。
func NewProductionRegistry(env Env) *Registry {
	r := NewRegistry()
	registerModelCenter(r, env)
	registerAssets(r, env)
	r.Register(IDFFmpeg, ffmpegProbe(env.Runner))
	r.Register(IDOpenCL, openclProbe(env.Runner))
	r.Register(IDMask, maskProbe(env.ExeDir))
	r.Register(IDSideModel, sideModelProbe(env.ExeDir))
	r.Register(IDVoices, voicesProbe(env.Runner, env.ExeDir, env.VoiceDir))
	r.Register(IDFonts, fontsProbe(fontsDirOrDefault(env), env.FontPath))
	// 共享探针:cardkey 只此一份,traditional(user) 与 ai(user) 清单引用同一 id。
	r.Register(IDCardKey, cardKeyProbe(env.Guard))
	if env.Edition == EditionDev {
		r.Register(IDGeneration, localProbe("生成栈本地就绪", env.Local.Generation))
		r.Register(IDModelConfig, localProbe("模型/Provider 配置本地就绪", env.Local.ModelConfig))
		r.Register(IDFaceDetect, localProbe("正脸检测本地信号", env.Local.FaceDetect))
		return r
	}
	r.Register(IDGeneration, generationProbe(env.GenAPI))
	r.Register(IDFaceDetect, faceDetectProbe(env.GenAPI))
	r.Register(IDModelConfig, localProbe("模型/Provider 配置本地就绪", env.Local.ModelConfig))
	return r
}

// ffmpegProbe internal/ffmpeg:成对真跑 ffmpeg/ffprobe --version 且数字大版本须为 8(Runner.Exist)。
func ffmpegProbe(runner *ffmpeg.Runner) Probe {
	return func(_ context.Context) Result {
		if runner == nil {
			return Result{Status: StatusFail, Detail: "ffmpeg 运行器未接线"}
		}
		if err := runner.Exist(); err != nil {
			return Result{Status: StatusFail, Detail: err.Error()}
		}
		ff, _, source := runner.Snapshot()
		return Result{Status: StatusPass, Detail: fmt.Sprintf("ffmpeg/ffprobe 大版本 8 成对自检通过(%s: %s)", source, ff)}
	}
}

// openclProbe internal/ffmpeg(供 compose GPU 链消费):真跑最小 program_opencl 管线。
// 失败判 degraded 而非 fail —— OpenCL 是清单里仅有的降级项之一,缺失时 GPU 色彩流水线回退 CPU。
func openclProbe(runner *ffmpeg.Runner) Probe {
	return func(ctx context.Context) Result {
		if runner == nil {
			return Result{Status: StatusDegraded, Detail: "ffmpeg 运行器未接线,无法探测 OpenCL(GPU 色彩流水线回退 CPU)"}
		}
		if err := runner.Exist(); err != nil {
			return Result{Status: StatusDegraded, Detail: "ffmpeg 不可用,无法探测 OpenCL(GPU 色彩流水线回退 CPU)"}
		}
		if !runner.ProbeOpenCL(ctx) {
			return Result{Status: StatusDegraded, Detail: "OpenCL 最小 program_opencl 真跑失败(GPU 色彩流水线回退 CPU 滤镜链)"}
		}
		return Result{Status: StatusPass, Detail: "OpenCL 最小 program_opencl 管线真跑通过"}
	}
}

// maskProbe internal/fusion:真实加载并解析 mode1/mode2 蒙版模板集
// (BundledDirectory + NewPool 目录扫描 + 抽样 png.Decode 证明模板可解析)。
func maskProbe(exeDir string) Probe {
	return func(_ context.Context) Result {
		for _, mode := range []string{"mode1", "mode2"} {
			dir, err := fusion.BundledDirectory(exeDir, mode)
			if err != nil {
				return Result{Status: StatusFail, Detail: err.Error()}
			}
			pool, err := fusion.NewPool(dir)
			if err != nil {
				return Result{Status: StatusFail, Detail: fmt.Sprintf("%s 蒙版模板集加载失败: %v", mode, err)}
			}
			sample := pool.Next()
			if sample == "" {
				return Result{Status: StatusFail, Detail: fmt.Sprintf("%s 蒙版模板集为空", mode)}
			}
			if err := decodePNGFile(sample); err != nil {
				return Result{Status: StatusFail, Detail: fmt.Sprintf("%s 蒙版模板解析失败(%s): %v", mode, filepath.Base(sample), err)}
			}
		}
		return Result{Status: StatusPass, Detail: "蒙版模板集 mode1/mode2 真实加载并抽样解析通过"}
	}
}

func decodePNGFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = png.Decode(f)
	return err
}

// sideModelProbe internal/timbre:sidecar 自 2026-11-10 起停止分发,缺席属产品形态
// (音色链内置 DSP),判 pass;仅当 sidecar 在场却自检失败才判 degraded。
func sideModelProbe(exeDir string) Probe {
	return func(ctx context.Context) Result {
		if !timbre.SidecarInstalled(exeDir) {
			return Result{Status: StatusPass, Detail: "sidecar 不再分发,音色处理使用内置 DSP"}
		}
		if err := timbre.SidecarSelfCheck(ctx, exeDir); err != nil {
			return Result{Status: StatusDegraded, Detail: err.Error() + "(音色处理回落 DSP)"}
		}
		return Result{Status: StatusPass, Detail: "sidecar venv python 真启动自检通过"}
	}
}

// voicesProbe internal/timbre:解析 exeDir/voices 音色库清单并用 ffprobe 真解码一个样本。
// 失败判 degraded:音色库属降级项,缺失时 VC 层禁用、人声保持原干声。
func voicesProbe(runner *ffmpeg.Runner, exeDir, voiceDir string) Probe {
	if strings.TrimSpace(voiceDir) == "" {
		voiceDir = "voices"
	}
	return func(ctx context.Context) Result {
		sample, err := timbre.VoicesSelfCheck(ctx, runner, exeDir, voiceDir)
		if err != nil {
			return Result{Status: StatusDegraded, Detail: err.Error() + "(语音转换层禁用,人声保持原干声)"}
		}
		return Result{Status: StatusPass, Detail: "音色库清单解析 + 样本真解码通过: " + sample}
	}
}

func fontsDirOrDefault(env Env) string {
	if strings.TrimSpace(env.FontsDir) != "" {
		return env.FontsDir
	}
	return filepath.Join(env.ExeDir, "fonts")
}

// fontsProbe internal/textimg(compose 文字渲染同源):用真实字体把最小文本渲染成 PNG。
func fontsProbe(fontsDir, fallbackFont string) Probe {
	return func(_ context.Context) Result {
		fontPath, err := pickFont(fontsDir, fallbackFont)
		if err != nil {
			return Result{Status: StatusFail, Detail: err.Error()}
		}
		out := filepath.Join(os.TempDir(), fmt.Sprintf("fengshen_deps_font_%d.png", time.Now().UnixNano()))
		defer os.Remove(out)
		w, h, err := textimg.Render("依赖检查Aa", 24, textimg.ParseColor("white"), fontPath, out, false, 0)
		if err != nil {
			return Result{Status: StatusFail, Detail: "最小文本渲染失败: " + err.Error()}
		}
		if w <= 0 || h <= 0 {
			return Result{Status: StatusFail, Detail: "最小文本渲染产物尺寸非法"}
		}
		return Result{Status: StatusPass, Detail: fmt.Sprintf("最小文本渲染通过(%dx%d,字体 %s)", w, h, filepath.Base(fontPath))}
	}
}

// pickFont 字体候选:优先字体目录下任一真实字体文件(与 /api/fonts 同扩展名约定),
// 其次全局 env.font 回落,最后 Windows 系统雅黑。
func pickFont(fontsDir, fallbackFont string) (string, error) {
	dir := fontsDir
	if entries, err := os.ReadDir(dir); err == nil {
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			switch strings.ToLower(filepath.Ext(e.Name())) {
			case ".ttf", ".ttc", ".otf":
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			return filepath.Join(dir, names[0]), nil
		}
	}
	for _, candidate := range []string{fallbackFont, `C:\Windows\Fonts\msyh.ttc`} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", errors.New("无可用字体(fonts/ 目录与系统字体均缺失)")
}

// cardKeyProbe internal/cardkey:本地凭据在场 + 与服务端真实往返对账一次
// (Guard.Reconcile,与 /api/cardkey/reconcile 同判据)。共享探针,只此一份实现。
func cardKeyProbe(guard *cardkey.Guard) Probe {
	return func(ctx context.Context) Result {
		if guard == nil {
			return Result{Status: StatusFail, Detail: "授权守护未配置"}
		}
		if _, err := guard.Status(); err != nil {
			if errors.Is(err, cardkey.ErrNotActivated) {
				return Result{Status: StatusFail, Detail: "卡密未激活"}
			}
			return Result{Status: StatusFail, Detail: "本地授权凭据读取失败: " + err.Error()}
		}
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if _, err := guard.Reconcile(tctx); err != nil {
			if errors.Is(err, cardkey.ErrNotActivated) {
				return Result{Status: StatusFail, Detail: "卡密未激活"}
			}
			return Result{Status: StatusFail, Detail: "授权服务真实往返失败: " + err.Error()}
		}
		return Result{Status: StatusPass, Detail: "卡密已激活且服务端真实往返对账通过"}
	}
}

// generationProbe internal/generationapi(user 版):生成服务 Health 真实往返。
func generationProbe(api *generationapi.Client) Probe {
	return func(ctx context.Context) Result {
		if api == nil {
			return Result{Status: StatusFail, Detail: "生成服务未配置"}
		}
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := api.Health(tctx); err != nil {
			return Result{Status: StatusFail, Detail: "生成服务真实往返失败: " + err.Error()}
		}
		return Result{Status: StatusPass, Detail: "生成服务 Health 真实往返通过"}
	}
}

// faceDetectProbe internal/generationapi(user 版):Health 正脸检测健康信号,
// 判据 = FaceDetection.Ready 且 Engine=="opencv_haar"(与 /api/generation/status 同语义)。
func faceDetectProbe(api *generationapi.Client) Probe {
	return func(ctx context.Context) Result {
		if api == nil {
			return Result{Status: StatusFail, Detail: "生成服务未配置,无正脸检测健康信号"}
		}
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		health, err := api.Health(tctx)
		if err != nil {
			return Result{Status: StatusFail, Detail: "正脸检测健康信号往返失败: " + err.Error()}
		}
		fd := health.FaceDetection
		if fd.Ready && fd.Engine == "opencv_haar" {
			return Result{Status: StatusPass, Detail: "正脸检测健康信号就绪(engine=opencv_haar)"}
		}
		return Result{Status: StatusFail, Detail: fmt.Sprintf("正脸检测未就绪(ready=%v engine=%q)", fd.Ready, fd.Engine)}
	}
}

// localProbe dev 版本地能力项:闭包由 cmd 侧接真实本地子系统;未接线判 fail。
func localProbe(label string, check func(ctx context.Context) error) Probe {
	return func(ctx context.Context) Result {
		if check == nil {
			return Result{Status: StatusFail, Detail: label + ": 检查未接线"}
		}
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := check(tctx); err != nil {
			return Result{Status: StatusFail, Detail: label + ": " + err.Error()}
		}
		return Result{Status: StatusPass, Detail: label}
	}
}
