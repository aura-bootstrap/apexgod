package config

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func validLocalCropMode(mode string) bool {
	return mode == "full" || mode == "window" || mode == "shuffle"
}

// 本地文件与任务快照的 mode 归一:缺省字段补 full;空串是「跟随服务端」移除前
// 的遗留形态,迁移为 full(完整视频)。远端核心配置保持严格,不走本归一。
func normalizeLocalCropMode(data []byte) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	var master, cropping map[string]json.RawMessage
	if json.Unmarshal(object["master"], &master) != nil || master == nil {
		return data, nil
	}
	if json.Unmarshal(master["cropping"], &cropping) != nil || cropping == nil {
		return data, nil
	}
	migrate := func(raw json.RawMessage) ([]byte, error) {
		cropping["mode"] = raw
		var err error
		master["cropping"], err = json.Marshal(cropping)
		if err != nil {
			return nil, err
		}
		object["master"], err = json.Marshal(master)
		if err != nil {
			return nil, err
		}
		return json.Marshal(object)
	}
	if raw, exists := cropping["mode"]; exists {
		var mode string
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &mode) != nil {
			return nil, fmt.Errorf("master.cropping.mode 必须是 full、window 或 shuffle")
		}
		if mode == "" {
			// 「跟随服务端」遗留值:迁移为完整视频
			return migrate(json.RawMessage(`"full"`))
		}
		if !validLocalCropMode(mode) {
			return nil, fmt.Errorf("master.cropping.mode 必须是 full、window 或 shuffle")
		}
		return data, nil
	}
	return migrate(json.RawMessage(`"full"`))
}
