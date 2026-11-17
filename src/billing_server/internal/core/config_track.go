package core

import (
	"fmt"
)

// ConfigTrack 是配置的唯一命名空间标识。ParamPack.V 和客户端版本号都不参与选轨。
// generation/V3 支持下线后仅保留 v2；track 机制保留以兼容旧客户端/管理端上行字段。
type ConfigTrack string

const (
	ConfigTrackV2 ConfigTrack = "v2"
)

func validConfigTrack(track ConfigTrack) bool {
	return track == ConfigTrackV2
}

// ParseConfigTrack 只接受精确的 v2；兼容缺省由调用方显式处理。
func ParseConfigTrack(raw string) (ConfigTrack, error) {
	track := ConfigTrack(raw)
	if !validConfigTrack(track) {
		return "", cerr(CodeBadRequest, "config_track/track 须为 v2")
	}
	return track, nil
}

func validateConfigTrack(track ConfigTrack) error {
	if !validConfigTrack(track) {
		return cerr(CodeBadRequest, "config_track 须为 v2")
	}
	return nil
}

func configTrackFromTaskInfo(ti map[string]any) (ConfigTrack, error) {
	raw, present := ti["config_track"]
	if !present {
		return ConfigTrackV2, nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("task_info.config_track 须为 v2 字符串")
	}
	track, err := ParseConfigTrack(text)
	if err != nil {
		return "", fmt.Errorf("task_info.config_track 非法")
	}
	return track, nil
}

// ParamAADForTrack 保留 V2 legacy AAD 字节不变。
func ParamAADForTrack(track ConfigTrack, cardKey, taskNonce string, paramVersion int64) (string, error) {
	if !validConfigTrack(track) {
		return "", cerr(CodeBadRequest, "config_track 非法")
	}
	return ParamAAD(cardKey, taskNonce, paramVersion), nil
}

const (
	CodeProviderNotConfigured = "PROVIDER_NOT_CONFIGURED"
)

// resolvedConfig 是 verify-task 的授权/配置解析结果。
type resolvedConfig struct {
	Track        ConfigTrack
	ParamVersion int64
	Unchanged    bool
	ClientParams map[string]any
	ParamKeyEnc  string
	Principal    string
	ExpiresAt    int64
}
