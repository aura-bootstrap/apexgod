package core

import (
	"encoding/json"
	"fmt"
	"math"
)

// Only the newly introduced media groups are validated here. The existing
// dynamic payload contract and version-locked legacy recipes remain unchanged.
func validateMediaFeatures(payload map[string]any) error {
	type feature struct {
		domain, group string
		kinds         map[string]string
	}
	features := []feature{
		{"clip", "bookends", map[string]string{"intro_enabled": "bool", "intro_path": "string", "outro_enabled": "bool", "outro_path": "string"}},
		{"overlay", "template_fusion", map[string]string{"enabled": "bool", "mode": "mode", "skip_seconds": "delay", "opacity": "opacity"}},
		{"dedup", "display_matrix", map[string]string{"zero_key_values": "bool"}},
	}
	for _, f := range features {
		domain := objectAt(payload, f.domain)
		raw, exists := domain[f.group]
		if !exists {
			continue
		}
		values, ok := raw.(map[string]any)
		if !ok || values == nil {
			return fmt.Errorf("%s.%s 须为对象", f.domain, f.group)
		}
		for key, value := range values {
			kind, known := f.kinds[key]
			if !known {
				return fmt.Errorf("不支持参数 %s.%s.%s", f.domain, f.group, key)
			}
			valid := false
			switch kind {
			case "bool":
				_, valid = value.(bool)
			case "string":
				_, valid = value.(string)
			case "mode":
				mode, stringOK := value.(string)
				valid = stringOK && (mode == "mode1" || mode == "mode2")
			case "delay", "opacity":
				var number float64
				switch v := value.(type) {
				case json.Number:
					var err error
					number, err = v.Float64()
					valid = err == nil
				case float64:
					number, valid = v, true
				case int:
					number, valid = float64(v), true
				}
				valid = valid && !math.IsNaN(number) && !math.IsInf(number, 0) && number >= 0
				if kind == "opacity" {
					valid = valid && number <= 1
					if enabled, _ := values["enabled"].(bool); enabled && number == 0 {
						valid = false
					}
				}
			}
			if !valid {
				return fmt.Errorf("参数 %s.%s.%s 无效", f.domain, f.group, key)
			}
		}
	}
	return nil
}
