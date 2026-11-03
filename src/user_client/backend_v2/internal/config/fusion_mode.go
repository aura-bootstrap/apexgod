package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Old directory values are read only to choose a bundled mode, never as paths.
func normalizeFusionMode(data []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("overlay.template_fusion 须为对象")
	}
	if raw, exists := fields["directory"]; exists {
		var directory string
		if err := json.Unmarshal(raw, &directory); err != nil {
			return nil, err
		}
		if _, hasMode := fields["mode"]; !hasMode {
			mode := "mode1"
			parts := strings.Split(strings.TrimRight(strings.ReplaceAll(directory, `\`, "/"), "/"), "/")
			if parts[len(parts)-1] == "【特制模版】带中间噪点" {
				mode = "mode2"
			}
			fields["mode"], _ = json.Marshal(mode)
		}
		delete(fields, "directory")
	}
	return json.Marshal(fields)
}

// Preserve partial-update merge semantics while consuming legacy directory fields.
// Marshal uses only the new struct fields, so external paths never survive a save.
func (c *TemplateFusionCfg) UnmarshalJSON(data []byte) error {
	normalized, err := normalizeFusionMode(data)
	if err != nil {
		return err
	}
	type plain TemplateFusionCfg
	value := plain(*c)
	if value.Mode == "" {
		value.Mode = "mode1"
	}
	decoder := json.NewDecoder(bytes.NewReader(normalized))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*c = TemplateFusionCfg(value)
	return nil
}
