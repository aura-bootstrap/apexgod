package cardkey

// 开发版本地模型/Provider 配置(spec 需求 5.4、附录 B、tasks T4.06/T4.07;设计决策 #3)。
//
// 用户版的 V3Config(生成允许范围 + UI)只在服务端下发、Provider 端点/密钥/模型只在
// generation_server 侧 SecretsManager。开发版反转此策略:把「V3Config 生成参数 + Provider」
// 一并落到引擎数据根的本地文件,开发者就地读写编辑、改即本地生效,不依赖任何服务端下发。
//
// 落盘为可读 JSON(0600)以便开发者直接手编(需求 5.4「就地读写编辑」);HTTP 读 API 对
// api_key 掩码(不回流明文,遵循凭据纯星号约定)。这是开发版专用面,用户版不引入。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// LocalProviderConfig 开发版本地自备的生成 Provider(端点/模型/密钥)。
// Endpoint 为本地/开发者自备生成服务基址(如本地 devlocal http://127.0.0.1:18093);
// 空 = 未配置本地生成端点(依赖检查据此报「本地生成能力未就绪」,不回退远端)。
type LocalProviderConfig struct {
	Endpoint string `json:"endpoint"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key"`
}

// LocalGenerationConfig 开发版本地生成配置(落盘 dataRoot/generation-config.json)。
// 生成参数对应原服务端下发的 V3Config(允许范围 + UI),Provider 为本地自备凭据。
// Version 为本地参数版本,每次写自增,充当 V3ConfigRef.ParamVersion(本地单调,无服务端)。
type LocalGenerationConfig struct {
	Version                  int64               `json:"version"`
	Resolutions              []string            `json:"resolutions"`
	ResolutionCredits        map[string]int      `json:"resolution_credits"`
	DurationSeconds          V3DurationConfig    `json:"duration_seconds"`
	AllowedRatios            []string            `json:"allowed_ratios"`
	AllowedOutputResolutions []string            `json:"allowed_output_resolutions"`
	DefaultOutputResolution  string              `json:"default_output_resolution"`
	UI                       V3UIConfig          `json:"ui"`
	Provider                 LocalProviderConfig `json:"provider"`
}

// ErrLocalGenerationConfig 本地生成配置缺失/非法(经 err.Error() 供依赖详单/门禁展示)。
var ErrLocalGenerationConfig = errors.New("本地生成配置非法")

// LocalGenerationConfigPath 本地生成配置落盘位置(与 device_identity.json/license.json 同数据根)。
func LocalGenerationConfigPath(exeDir string) string {
	return filepath.Join(exeDir, "generation-config.json")
}

// DefaultLocalGenerationConfig 开发版本地生成配置默认值:生成参数取与远端 V3Config
// 一致的允许范围(见 decodeV3CachedConfig 默认),Provider 留空待开发者就地填写。
func DefaultLocalGenerationConfig() LocalGenerationConfig {
	return LocalGenerationConfig{
		Version:                  1,
		Resolutions:              []string{"480p", "768P", "1080p", "2K"},
		ResolutionCredits:        map[string]int{"480p": 1, "768P": 1, "1080p": 2, "2K": 2},
		DurationSeconds:          V3DurationConfig{Min: 4, Max: 30, Default: 8},
		AllowedRatios:            []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"},
		AllowedOutputResolutions: []string{"original", "720P", "1080P", "2K", "4K"},
		DefaultOutputResolution:  "original",
		UI:                       V3UIConfig{PromptPlaceholder: "描述你想生成的人像视频画面", AutoDownload: true},
	}
}

// Validate 校验本地生成配置的生成参数部分(复用远端 V3Config 的同一套判据,确保
// 开发版本地允许范围与出片链校验一致)。Provider 端点/密钥不在此校验(就绪判据另算)。
func (c LocalGenerationConfig) Validate() error {
	if c.Version < 1 {
		return fmt.Errorf("%w: version 须为正整数", ErrLocalGenerationConfig)
	}
	v3, err := c.ToV3Config()
	if err != nil {
		return err
	}
	if err := validateV3ResolutionsForClient(v3.Resolutions); err != nil {
		return fmt.Errorf("%w: %v", ErrLocalGenerationConfig, err)
	}
	if err := validateV3GenerationConfigForClient(v3); err != nil {
		return fmt.Errorf("%w: %v", ErrLocalGenerationConfig, err)
	}
	return nil
}

// ToV3Config 把本地生成配置投影为出片链消费的 V3Config(ContractVersion 固定为当前线协议)。
// Templates 留空:开发版模板来自本地 v3.Repository(Development.Snapshot),不经此字段。
func (c LocalGenerationConfig) ToV3Config() (*V3Config, error) {
	credits := make(map[string]int, len(c.ResolutionCredits))
	for resolution, value := range c.ResolutionCredits {
		credits[resolution] = value
	}
	config := &V3Config{
		ContractVersion:          V3ContractVersion,
		Client:                   V3ClientConfig{UI: c.UI},
		Templates:                []string{},
		Resolutions:              append([]string(nil), c.Resolutions...),
		ResolutionCredits:        credits,
		DurationSeconds:          c.DurationSeconds,
		AllowedRatios:            append([]string(nil), c.AllowedRatios...),
		AllowedOutputResolutions: append([]string(nil), c.AllowedOutputResolutions...),
		DefaultOutputResolution:  c.DefaultOutputResolution,
	}
	if config.Client.UI.PromptPlaceholder == "" {
		return nil, fmt.Errorf("%w: ui.prompt_placeholder 缺失", ErrLocalGenerationConfig)
	}
	return config, nil
}

// LoadLocalGenerationConfig 读取本地生成配置;文件缺失时落一份默认值并返回(首启即就绪),
// 读取/解析失败返回 ErrLocalGenerationConfig(不静默回落远端)。
func LoadLocalGenerationConfig(exeDir string) (LocalGenerationConfig, error) {
	data, err := os.ReadFile(LocalGenerationConfigPath(exeDir))
	if err != nil {
		if os.IsNotExist(err) {
			def := DefaultLocalGenerationConfig()
			if serr := SaveLocalGenerationConfig(exeDir, def); serr != nil {
				return LocalGenerationConfig{}, serr
			}
			return def, nil
		}
		return LocalGenerationConfig{}, err
	}
	var config LocalGenerationConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return LocalGenerationConfig{}, fmt.Errorf("%w: %v", ErrLocalGenerationConfig, err)
	}
	if err := config.Validate(); err != nil {
		return LocalGenerationConfig{}, err
	}
	return config, nil
}

// SaveLocalGenerationConfig 校验后原子落盘本地生成配置。
func SaveLocalGenerationConfig(exeDir string, config LocalGenerationConfig) error {
	if err := config.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(LocalGenerationConfigPath(exeDir), append(data, '\n'), 0o600)
}
