package config

// 旧开发版 config.json(旧六域或当前七域 + 任务级标量 + env)向新形态的拆分:
// 本地投影留在 config.json,完整参数 seeding 进本地参数库。
// 同时剥除已下线的 env.ffmpeg_url——它会让 DisallowUnknownFields 整包拒绝旧文件。

import "encoding/json"

// LooksLikeLegacyFull 只做形态判定(旧六域或当前七域是否齐全),不校验形状:
// 形状校验交给 SplitLegacyFull,失败时上层保留原文件并如实报错。
func LooksLikeLegacyFull(data []byte) bool {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return false
	}
	domains := fullDomains
	if _, hasSubtitle := object["subtitle"]; !hasSubtitle {
		domains = fullDomains[:len(fullDomains)-1]
	}
	for _, domain := range domains {
		if _, ok := object[domain]; !ok {
			return false
		}
	}
	return true
}

// StripRemovedEnvFields 精确剥除 env.ffmpeg_url(已下线字段),不动其他键。
func StripRemovedEnvFields(data []byte) []byte {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil || object == nil {
		return data
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(object["env"], &env); err != nil || env == nil {
		return data
	}
	if _, ok := env["ffmpeg_url"]; !ok {
		return data
	}
	delete(env, "ffmpeg_url")
	raw, err := json.Marshal(env)
	if err != nil {
		return data
	}
	object["env"] = raw
	out, err := json.Marshal(object)
	if err != nil {
		return data
	}
	return out
}

// MarshalParams 本地参数库 payload 的规范编码:沿用既有 config_history 口径
// (七域 + 任务级标量 + env),但强制剔除 highlight 执行快照——它含 Provider 凭据,
// 只允许存在于任务快照与 dataRoot 的 DPAPI 密文,不进参数库。
func MarshalParams(c *Config) ([]byte, error) {
	snapshot := *c
	snapshot.Highlight = nil
	return json.Marshal(&snapshot)
}

// SplitLegacyFull 把旧全量配置拆成「本地投影」与「参数库 payload」两份字节。
func SplitLegacyFull(data []byte) (local, params []byte, err error) {
	data = StripRemovedEnvFields(data)
	if err := RequireFullSchema(data); err != nil {
		return nil, nil, err
	}
	var c Config
	if err := DecodeStrict(data, &c); err != nil {
		return nil, nil, err
	}
	if local, err = MarshalLocal(&c); err != nil {
		return nil, nil, err
	}
	if params, err = MarshalParams(&c); err != nil {
		return nil, nil, err
	}
	return local, params, nil
}
