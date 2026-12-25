package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectSCCosyModels(models []Model) []Model {
	return append(models,
		dialectCatalogModel("py-runtime-sccosy-src", "川话保音色源合成 Python 运行时 · SCCosy", "Python Runtime", "川话源语音合成阶段绑定的 Python 解释器描述。", "模型中心 shim → dialect-sccosy-src-runner", "运行时描述 JSON", "dialect-sccosy-src-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
		dialectCatalogModel("py-runtime-sccosy-vc", "川话保音色音色转换 Python 运行时 · SCCosy", "Python Runtime", "川话原音色转换阶段绑定的 Python 解释器描述。", "模型中心 shim → dialect-sccosy-vc-runner", "运行时描述 JSON", "dialect-sccosy-vc-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectSCCosyModels)
	dialectSceneProtocols["dialect.tts-sccosy-src"] = integration.DialectSCCosySrcProtocol
	dialectSceneProtocols["dialect.vc-sccosy"] = integration.DialectSCCosyVCProtocol
	dialectGPUScenes["dialect.tts-sccosy-src"] = true
	dialectGPUScenes["dialect.vc-sccosy"] = true
	dialectComponentAdapters["dialect.tts-sccosy-src"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-sccosy-src-runner" && c.Protocol == integration.DialectSCCosySrcProtocol
	}
	dialectComponentAdapters["dialect.vc-sccosy"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-sccosy-vc-runner" && c.Protocol == integration.DialectSCCosyVCProtocol
	}
}
