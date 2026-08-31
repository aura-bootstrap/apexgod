package ui

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"fengshen-slicer/internal/config"
)

// navigate 按 json 路径反射读取叶子值（保持原始类型）。
func navigate(cfg *config.Config, key string) (any, error) {
	v := reflect.ValueOf(cfg).Elem()
	for _, part := range strings.Split(key, ".") {
		if v.Kind() == reflect.Ptr {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return nil, fmt.Errorf("路径不存在: %s", key)
		}
		found := false
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			tag := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
			if tag == part {
				v = v.Field(i)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("路径不存在: %s", key)
		}
	}
	return v.Interface(), nil
}

func toMap(cfg *config.Config) (map[string]any, error) {
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func fromMap(m map[string]any, cfg *config.Config) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, cfg)
}
