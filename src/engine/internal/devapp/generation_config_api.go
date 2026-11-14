package devapp

// 开发版本地模型/Provider 配置就地读写 API(spec 需求 5.4;tasks T4.08/T4.09)。
//
// 开发版全本地:生成允许范围(V3Config 参数)+ Provider(端点/模型/密钥)落数据根
// generation-config.json,开发者就地读写编辑、改即本地生效,不经任何服务端下发。
// 密钥遵循纯星号约定:GET 恒不回显明文(api_key 置空 + api_key_set 标记是否已配置);
// PUT 收到空 api_key 即保留原值(未改即不动),非空则替换。Version 由引擎权威自增,
// 充当 V3ConfigRef.ParamVersion——引擎 FetchV3 每次直读本地文件,写后立读到新版,故"改即生效"。

import (
	"net/http"
	"strings"

	"fengshen-slicer/engine/internal/dev/cardkey"
)

// generationConfigEnvelope 读写共用的线上信封:GET 的输出即 PUT 的合法输入(对称往返)。
// APIKeySet 为服务端派生的只读标记(是否已配置密钥),PUT 忽略其值。
type generationConfigEnvelope struct {
	Config    cardkey.LocalGenerationConfig `json:"config"`
	APIKeySet bool                          `json:"api_key_set"`
}

// maskGenerationConfig 值拷贝配置并抹去 api_key 明文(绝不回显),附「已配置密钥」标记。
func maskGenerationConfig(config cardkey.LocalGenerationConfig) generationConfigEnvelope {
	set := strings.TrimSpace(config.Provider.APIKey) != ""
	config.Provider.APIKey = ""
	return generationConfigEnvelope{Config: config, APIKeySet: set}
}

// handleGetGenerationConfig GET /api/generation-config —— 读本地生成配置(api_key 掩码)。
// 文件缺失时 LoadLocalGenerationConfig 落一份默认值并返回,故首启即有可读配置。
func (s *server) handleGetGenerationConfig(w http.ResponseWriter, _ *http.Request) {
	config, err := cardkey.LoadLocalGenerationConfig(s.cfgRoot())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "本地生成配置读取失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, maskGenerationConfig(config))
}

// handlePutGenerationConfig PUT /api/generation-config —— 整包写本地生成配置。
// 空 api_key 保留原密钥;Version 引擎自增(忽略客户端值);校验失败 422 不落盘。
func (s *server) handlePutGenerationConfig(w http.ResponseWriter, r *http.Request) {
	var req generationConfigEnvelope
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "配置解析失败: "+err.Error())
		return
	}
	existing, err := cardkey.LoadLocalGenerationConfig(s.cfgRoot())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "本地生成配置读取失败: "+err.Error())
		return
	}
	incoming := req.Config
	if strings.TrimSpace(incoming.Provider.APIKey) == "" {
		incoming.Provider.APIKey = existing.Provider.APIKey
	}
	incoming.Version = existing.Version + 1
	if err := cardkey.SaveLocalGenerationConfig(s.cfgRoot(), incoming); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "配置保存失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, maskGenerationConfig(incoming))
}
