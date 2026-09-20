package config

import (
	"bytes"
	"encoding/json"
	"fmt"
)

func validLocalCropMode(mode string) bool {
	return mode == "" || mode == "full" || mode == "window" || mode == "shuffle"
}

// Only local files and task snapshots may omit mode. An empty mode preserves
// the historical server-owned choice; remote core profiles remain strict.
func normalizeLocalCropMode(data []byte) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, err
	}
	var clip, cropping map[string]json.RawMessage
	if json.Unmarshal(object["clip"], &clip) != nil || clip == nil {
		return data, nil
	}
	if json.Unmarshal(clip["cropping"], &cropping) != nil || cropping == nil {
		return data, nil
	}
	if raw, exists := cropping["mode"]; exists {
		var mode string
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &mode) != nil || !validLocalCropMode(mode) {
			return nil, fmt.Errorf("clip.cropping.mode 必须是跟随服务端、full、window 或 shuffle")
		}
		return data, nil
	}
	cropping["mode"] = json.RawMessage(`""`)
	var err error
	clip["cropping"], err = json.Marshal(cropping)
	if err != nil {
		return nil, err
	}
	object["clip"], err = json.Marshal(clip)
	if err != nil {
		return nil, err
	}
	return json.Marshal(object)
}
