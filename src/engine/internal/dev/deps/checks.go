package deps

import "fmt"

// 工作模式(与 cmd/fengshen-engine mode.go 的 modeTraditional/modeAI 同值)。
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
	IDFFmpeg      = "ffmpeg"
	IDOpenCL      = "opencl"
	IDMask        = "mask"
	IDSideModel   = "sidemodel"
	IDVoices      = "voices"
	IDFonts       = "fonts"
	IDCardKey     = "cardkey"
	IDLocalAuth   = "localauth"
	IDGeneration  = "generation"
	IDFaceDetect  = "facedetect"
	IDModelConfig = "modelconfig"
)

// ChecksFor 返回 (mode, edition) 的依赖检查清单;未知 mode 返回 error(端点据此 400)。
//
//	traditional(user) = [ffmpeg opencl mask sidemodel voices fonts cardkey]
//	traditional(dev)  = [ffmpeg opencl mask sidemodel voices fonts localauth]
//	ai(user)          = [cardkey generation facedetect ffmpeg]
//	ai(dev)           = [ffmpeg generation modelconfig facedetect]
func ChecksFor(mode string, edition Edition) ([]string, error) {
	switch mode {
	case ModeTraditional:
		ids := []string{IDFFmpeg, IDOpenCL, IDMask, IDSideModel, IDVoices, IDFonts}
		if edition == EditionUser {
			ids = append(ids, IDCardKey)
		} else {
			ids = append(ids, IDLocalAuth)
		}
		return append(ids, IDModelCenter, IDModelComponents, IDModelWeights), nil
	case ModeAI:
		if edition == EditionDev {
			return []string{IDFFmpeg, IDGeneration, IDModelConfig, IDFaceDetect, IDModelCenter, IDModelComponents, IDModelWeights}, nil
		}
		return []string{IDCardKey, IDGeneration, IDFaceDetect, IDFFmpeg, IDModelCenter, IDModelComponents, IDModelWeights}, nil
	}
	return nil, fmt.Errorf("未知工作模式: %q", mode)
}
