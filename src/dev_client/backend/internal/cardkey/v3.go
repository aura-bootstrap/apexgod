package cardkey

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	V3ConfigTrack            = "v3"
	V3ContractVersion        = 2
	codeLocalV3ServerUpgrade = "LOCAL_V3_SERVER_UPGRADE"
	codeLocalV3Config        = "LOCAL_V3_CONFIG_INVALID"
)

var ErrV3ServerUpgrade = errors.New("服务器需升级以支持 V3")
var ErrV3Config = errors.New("V3 配置校验失败")

type V3Config struct {
	ContractVersion          int              `json:"contract_version"`
	Client                   V3ClientConfig   `json:"client"`
	Templates                []string         `json:"templates"`
	Resolutions              []string         `json:"resolutions"`
	ResolutionCredits        map[string]int   `json:"resolution_credits"`
	DurationSeconds          V3DurationConfig `json:"duration_seconds"`
	AllowedRatios            []string         `json:"allowed_ratios"`
	AllowedOutputResolutions []string         `json:"allowed_output_resolutions"`
	DefaultOutputResolution  string           `json:"default_output_resolution"`
}

type V3DurationConfig struct {
	Min     int `json:"min"`
	Max     int `json:"max"`
	Default int `json:"default"`
}

type V3ClientConfig struct {
	UI V3UIConfig `json:"ui"`
}

type V3UIConfig struct {
	PromptPlaceholder string `json:"prompt_placeholder"`
	AutoDownload      bool   `json:"auto_download"`
}

type V3ConfigRef struct {
	Track           string `json:"track"`
	ParamVersion    int64  `json:"param_version"`
	ContractVersion int    `json:"contract_version"`
}

type V3TemplateSummary struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
}

func validateV3ResolutionsForClient(resolutions []string) error {
	if len(resolutions) == 0 {
		return fmt.Errorf("%w: resolutions 不得为空", ErrV3Config)
	}
	seen := make(map[string]struct{}, len(resolutions))
	for _, resolution := range resolutions {
		if !v3GenerationResolutionAllowedForClient(resolution) {
			return fmt.Errorf("%w: resolutions 含不支持的分辨率", ErrV3Config)
		}
		if _, exists := seen[resolution]; exists {
			return fmt.Errorf("%w: resolutions 含重复项", ErrV3Config)
		}
		seen[resolution] = struct{}{}
	}
	return nil
}

func v3GenerationResolutionAllowedForClient(value string) bool {
	switch value {
	case "480p", "768P", "1080p", "2K":
		return true
	default:
		return false
	}
}

func validateV3OptionsForClient(field string, values, allowed []string) error {
	if len(values) == 0 {
		return fmt.Errorf("%w: %s 不得为空", ErrV3Config, field)
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		valid := false
		for _, candidate := range allowed {
			if value == candidate {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("%w: %s 含不支持的选项", ErrV3Config, field)
		}
		if _, exists := seen[value]; exists {
			return fmt.Errorf("%w: %s 含重复项", ErrV3Config, field)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func validateV3GenerationConfigForClient(config *V3Config) error {
	if len(config.ResolutionCredits) == 0 {
		return fmt.Errorf("%w: resolution_credits 不得为空", ErrV3Config)
	}
	for resolution, credits := range config.ResolutionCredits {
		if !v3GenerationResolutionAllowedForClient(resolution) || credits <= 0 {
			return fmt.Errorf("%w: resolution_credits 内容非法", ErrV3Config)
		}
	}
	for _, resolution := range config.Resolutions {
		if config.ResolutionCredits[resolution] <= 0 {
			return fmt.Errorf("%w: 已开放分辨率缺少 credit", ErrV3Config)
		}
	}
	duration := config.DurationSeconds
	if duration.Min < 4 || duration.Min > duration.Default || duration.Default > duration.Max || duration.Max > 30 {
		return fmt.Errorf("%w: duration_seconds 范围非法", ErrV3Config)
	}
	if err := validateV3OptionsForClient("allowed_ratios", config.AllowedRatios, []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}); err != nil {
		return err
	}
	outputs := []string{"original", "720P", "1080P", "2K", "4K"}
	if err := validateV3OptionsForClient("allowed_output_resolutions", config.AllowedOutputResolutions, outputs); err != nil {
		return err
	}
	for _, output := range config.AllowedOutputResolutions {
		if config.DefaultOutputResolution == output {
			return nil
		}
	}
	return fmt.Errorf("%w: default_output_resolution 不在允许列表", ErrV3Config)
}

func V3TaskInfo(clientVersion string) (json.RawMessage, error) {
	return V3TaskInfoAt(clientVersion, 0)
}

func V3TaskInfoAt(clientVersion string, baseParamVersion int64) (json.RawMessage, error) {
	clientVersion = strings.TrimSpace(clientVersion)
	if !validV3ClientVersion(clientVersion) {
		return nil, fmt.Errorf("V3 客户端版本须为 3.x.y 数字形式")
	}
	if baseParamVersion < 0 {
		return nil, fmt.Errorf("V3 基准参数版本不得为负数")
	}
	return json.Marshal(struct {
		ConfigTrack      string `json:"config_track"`
		Version          string `json:"ver"`
		ContractVersion  int    `json:"contract_version"`
		BaseParamVersion int64  `json:"base_param_version,omitempty"`
	}{ConfigTrack: V3ConfigTrack, Version: clientVersion, ContractVersion: V3ContractVersion, BaseParamVersion: baseParamVersion})
}

func validV3ClientVersion(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 3 || parts[0] != "3" {
		return false
	}
	for _, part := range parts {
		if part == "" || len(part) > 10 {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// ProtectV3Secret and UnprotectV3Secret keep V3 bearer credentials behind the
// same current-user DPAPI boundary as the existing authorization credential.
func ProtectV3Secret(plaintext []byte) ([]byte, error)    { return protect(plaintext) }
func UnprotectV3Secret(ciphertext []byte) ([]byte, error) { return unprotect(ciphertext) }
