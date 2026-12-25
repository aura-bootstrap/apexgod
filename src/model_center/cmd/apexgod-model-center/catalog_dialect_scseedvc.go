package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

func appendDialectSCSeedModels(models []Model) []Model {
	return append(models,
		dialectCatalogModel("py-runtime-scseed-src", "川话保音色源合成 Python 运行时 · SCSeed", "Python Runtime", "川话源语音合成阶段绑定的 Python 解释器描述。", "模型中心 shim → dialect-scseed-src-runner", "运行时描述 JSON", "dialect-scseed-src-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
		dialectCatalogModel("py-runtime-scseed-vc", "川话保音色音色转换 Python 运行时 · SCSeed", "Python Runtime", "川话原音色转换阶段绑定的 Python 解释器描述。", "模型中心 shim → dialect-scseed-vc-runner", "运行时描述 JSON", "dialect-scseed-vc-runner",
			[]string{"runtime.json"}, []string{".json"}, nil),
	)
}

func init() {
	dialectCatalogAppenders = append(dialectCatalogAppenders, appendDialectSCSeedModels)
	dialectSceneProtocols["dialect.tts-scseed-src"] = integration.DialectSCSeedSrcProtocol
	dialectSceneProtocols["dialect.vc-scseed"] = integration.DialectSCSeedVCProtocol
	dialectGPUScenes["dialect.tts-scseed-src"] = true
	dialectGPUScenes["dialect.vc-scseed"] = true
	dialectComponentAdapters["dialect.tts-scseed-src"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-scseed-src-runner" && c.Protocol == integration.DialectSCSeedSrcProtocol
	}
	dialectComponentAdapters["dialect.vc-scseed"] = func(c integration.ExecutionComponentRef) bool {
		return c.ID == "dialect-scseed-vc-runner" && c.Protocol == integration.DialectSCSeedVCProtocol
	}
}
