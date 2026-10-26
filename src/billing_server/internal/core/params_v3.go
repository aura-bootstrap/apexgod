package core

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

//go:embed params_defaults_v3.json
var paramsDefaultsV3JSON []byte

// V3ServerPolicy 是 generation_auth 内部返回的不可变策略快照。
type V3ServerPolicy struct {
	Provider              string   `json:"provider"`
	AllowedArtifactKinds  []string `json:"allowed_artifact_kinds"`
	MaxJobsPerPrincipal   int64    `json:"max_jobs_per_principal"`
	MaxArtifacts          int64    `json:"max_artifacts"`
	MaxArtifactBytes      int64    `json:"max_artifact_bytes"`
	ArtifactRetentionDays int64    `json:"artifact_retention_days"`
	PollIntervalSeconds   int64    `json:"poll_interval_seconds"`
	PollTimeoutSeconds    int64    `json:"poll_timeout_seconds"`
}

// completeParamsPayloadForTrack 冻结 V2 overlay 语义；V3 使用独立严格 schema。
func completeParamsPayloadForTrack(track ConfigTrack, payload, current json.RawMessage) (json.RawMessage, error) {
	if track == ConfigTrackV2 {
		return completeParamsPayload(payload, current)
	}
	if track != ConfigTrackV3 {
		return nil, cerr(CodeBadRequest, "config_track 非法")
	}
	return completeV3ParamsPayload(payload, current)
}

func completeV3ParamsPayload(payload, current json.RawMessage) (json.RawMessage, error) {
	cur, err := decodeDynamicObject(payload)
	if err != nil {
		return nil, err
	}
	prev, err := decodeDynamicObject(current)
	if err != nil && len(current) != 0 {
		return nil, err
	}
	def, err := decodeDynamicObject(paramsDefaultsV3JSON)
	if err != nil {
		return nil, fmt.Errorf("内置 V3 默认值表解析失败: %w", err)
	}
	mergeMissingObjects(cur, prev)
	mergeMissingObjects(cur, def)
	if err := validateV3Payload(cur); err != nil {
		return nil, err
	}
	return json.Marshal(cur)
}

func mergeMissingObjects(dst, src map[string]any) {
	for key, sourceValue := range src {
		dstValue, exists := dst[key]
		if !exists {
			dst[key] = sourceValue
			continue
		}
		dstObject, dstOK := dstValue.(map[string]any)
		srcObject, srcOK := sourceValue.(map[string]any)
		if dstOK && srcOK {
			mergeMissingObjects(dstObject, srcObject)
		}
	}
}

func validateV3Payload(raw any) error {
	root, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("V3 payload 须为 JSON 对象")
	}
	if err := allowOnlyKeys(root, "根对象", "contract_version", "client", "server"); err != nil {
		return err
	}
	contract, ok := positiveInt64(root["contract_version"])
	if !ok || contract != V3ContractVersion {
		return fmt.Errorf("contract_version 须为整数 1")
	}
	client, ok := root["client"].(map[string]any)
	if !ok {
		return fmt.Errorf("client 须为对象")
	}
	if err := allowOnlyKeys(client, "client", "ui"); err != nil {
		return err
	}
	ui, ok := client["ui"].(map[string]any)
	if !ok {
		return fmt.Errorf("client.ui 须为对象")
	}
	if err := allowOnlyKeys(ui, "client.ui", "prompt_placeholder", "auto_download"); err != nil {
		return err
	}
	prompt, ok := ui["prompt_placeholder"].(string)
	if !ok || len(prompt) > 4096 {
		return fmt.Errorf("client.ui.prompt_placeholder 须为长度不超过 4096 的字符串")
	}
	if _, ok := ui["auto_download"].(bool); !ok {
		return fmt.Errorf("client.ui.auto_download 须为 bool")
	}
	server, ok := root["server"].(map[string]any)
	if !ok {
		return fmt.Errorf("server 须为对象")
	}
	if err := allowOnlyKeys(server, "server", "provider", "allowed_artifact_kinds", "max_jobs_per_principal", "max_artifacts", "max_artifact_bytes", "artifact_retention_days", "poll_interval_seconds", "poll_timeout_seconds"); err != nil {
		return err
	}
	if provider, ok := server["provider"].(string); !ok || provider != "minimax-h3" {
		return fmt.Errorf("server.provider 首版仅支持 minimax-h3")
	}
	kinds, ok := server["allowed_artifact_kinds"].([]any)
	if !ok || len(kinds) == 0 {
		return fmt.Errorf("server.allowed_artifact_kinds 须为非空字符串数组")
	}
	seenKinds := map[string]bool{}
	for _, item := range kinds {
		kind, ok := item.(string)
		if !ok || (kind != "video" && kind != "slice_plan") || seenKinds[kind] {
			return fmt.Errorf("server.allowed_artifact_kinds 仅允许不重复的 video/slice_plan")
		}
		seenKinds[kind] = true
	}
	for _, field := range []string{"max_jobs_per_principal", "max_artifacts", "max_artifact_bytes", "artifact_retention_days", "poll_interval_seconds", "poll_timeout_seconds"} {
		value, ok := positiveInt64(server[field])
		if !ok || value > math.MaxInt32 {
			return fmt.Errorf("server.%s 须为 1..%d 的整数", field, int64(math.MaxInt32))
		}
	}
	interval, _ := positiveInt64(server["poll_interval_seconds"])
	timeout, _ := positiveInt64(server["poll_timeout_seconds"])
	if timeout < interval {
		return fmt.Errorf("server.poll_timeout_seconds 不得小于 poll_interval_seconds")
	}
	return rejectSecretKeys(root)
}

func allowOnlyKeys(object map[string]any, path string, allowed ...string) error {
	known := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		known[key] = true
	}
	for key := range object {
		if !known[key] {
			return fmt.Errorf("%s 含未知字段 %s", path, key)
		}
	}
	return nil
}

func positiveInt64(raw any) (int64, bool) {
	value, ok := raw.(float64)
	if !ok || value < 1 || value > math.MaxInt32 || value != math.Trunc(value) {
		return 0, false
	}
	return int64(value), true
}

func rejectSecretKeys(raw any) error {
	switch value := raw.(type) {
	case map[string]any:
		for key, child := range value {
			normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), "-", ""))
			for _, secret := range []string{"token", "secret", "password", "authorization", "apikey", "credential", "headers", "privatekey", "accesskey"} {
				if strings.Contains(normalized, secret) {
					return fmt.Errorf("字段 %s 可能承载秘密材料,禁止进入配置", key)
				}
			}
			if err := rejectSecretKeys(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range value {
			if err := rejectSecretKeys(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// V3ClientParams 输出 client-only 投影，绝不携带 server 策略或上游秘密。
func V3ClientParams(row *ParamsRow) (map[string]any, error) {
	root, err := decodeDynamicObject(row.Payload)
	if err != nil {
		return nil, err
	}
	if err := validateV3Payload(root); err != nil {
		return nil, err
	}
	client := root["client"].(map[string]any)
	ui := client["ui"].(map[string]any)
	return map[string]any{
		"contract_version": V3ContractVersion,
		"client": map[string]any{
			"ui": map[string]any{
				"prompt_placeholder": ui["prompt_placeholder"],
				"auto_download":      ui["auto_download"],
			},
		},
	}, nil
}

// V3ServerPolicyForRow 输出仅用于 generation_auth 的服务端策略快照。
func V3ServerPolicyForRow(row *ParamsRow) (V3ServerPolicy, error) {
	root, err := decodeDynamicObject(row.Payload)
	if err != nil {
		return V3ServerPolicy{}, err
	}
	if err := validateV3Payload(root); err != nil {
		return V3ServerPolicy{}, err
	}
	server := root["server"].(map[string]any)
	kindValues := server["allowed_artifact_kinds"].([]any)
	kinds := make([]string, 0, len(kindValues))
	for _, value := range kindValues {
		kinds = append(kinds, value.(string))
	}
	return V3ServerPolicy{
		Provider:              server["provider"].(string),
		AllowedArtifactKinds:  kinds,
		MaxJobsPerPrincipal:   mustPositiveInt64(server["max_jobs_per_principal"]),
		MaxArtifacts:          mustPositiveInt64(server["max_artifacts"]),
		MaxArtifactBytes:      mustPositiveInt64(server["max_artifact_bytes"]),
		ArtifactRetentionDays: mustPositiveInt64(server["artifact_retention_days"]),
		PollIntervalSeconds:   mustPositiveInt64(server["poll_interval_seconds"]),
		PollTimeoutSeconds:    mustPositiveInt64(server["poll_timeout_seconds"]),
	}, nil
}

func mustPositiveInt64(raw any) int64 {
	value, _ := positiveInt64(raw)
	return value
}
