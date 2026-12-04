package deps

import "fmt"

// 工作模式(与 cmd/engine mode.go 的 modeTraditional/modeAI 同值)。
const (
	ModeTraditional = "traditional"
	ModeAI          = "ai"
)

// Edition 发行版形态:user=用户版(远端 cardkey/生成服务真实往返);
// dev=开发版(spec 需求 5「开发版全本地」,远端往返项替换为本地能力项,3.13)。
type Edition string

const (
	EditionUser  Edition = "user"
	EditionDev   Edition = "dev"
	EditionAdmin Edition = "admin"
)

// 依赖 id(注册表键名)。ffmpeg 为两模式共享探针(同项同检)。
// localauth/modelconfig 仅开发版清单引用(本地授权、模型/Provider 配置就绪)。
const (
	IDFFmpeg        = "ffmpeg"
	IDLibASS        = "libass"
	IDOpenCL        = "opencl"
	IDMask          = "mask"
	IDFonts         = "fonts"
	IDSubtitleFonts = "subtitlefonts"
	IDCardKey       = "cardkey"
	IDLocalAuth     = "localauth"
	IDGeneration    = "generation"
	IDFaceDetect    = "facedetect"
	IDModelConfig   = "modelconfig"
)

// ChecksFor 返回 (mode, edition) 的依赖检查清单;未知 mode 返回 error(端点据此 400)。
// 顺序 = 三中心分组展平:资源中心 → 模型中心 → 授权中心(客户端 depsGroupsFor 同源)。
//
//	traditional(user) = [assets ffmpeg libass opencl mask fonts subtitlefonts | modelcenter modelcomponents modelweights | cardkey]
//	traditional(dev)  = 同上,授权中心换 localauth
//	ai(user)          = [assets ffmpeg | modelcenter modelcomponents modelweights generation facedetect | cardkey]
//	ai(dev)           = 同上,模型中心加 modelconfig,授权中心 localauth
func ChecksFor(mode string, edition Edition) ([]string, error) {
	switch mode {
	case ModeTraditional:
		ids := []string{IDAssets, IDFFmpeg, IDLibASS, IDOpenCL, IDMask, IDFonts, IDSubtitleFonts,
			IDModelCenter, IDModelComponents, IDModelWeights}
		if edition == EditionUser {
			ids = append(ids, IDCardKey)
		} else {
			ids = append(ids, IDLocalAuth)
		}
		return ids, nil
	case ModeAI:
		ids := []string{IDAssets, IDFFmpeg, IDModelCenter, IDModelComponents, IDModelWeights, IDGeneration}
		if edition == EditionDev {
			return append(ids, IDModelConfig, IDFaceDetect, IDLocalAuth), nil
		}
		return append(ids, IDFaceDetect, IDCardKey), nil
	}
	return nil, fmt.Errorf("未知工作模式: %q", mode)
}
