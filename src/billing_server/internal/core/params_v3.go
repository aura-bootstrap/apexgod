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

const (
	v3SecondsPerDay         = 24 * 60 * 60
	v3MillisecondsPerSecond = 1000
)

// V3ServerPolicy 是 generation_auth 的 server_policy_snapshot wire DTO。
// 字段与 generation_server/contracts.PolicySnapshot 一一对应；字段名冻结字节、毫秒和秒单位。
type V3ServerPolicy struct {
	Provider                 string   `json:"provider"`
	AllowedArtifactKinds     []string `json:"allowed_artifact_kinds"`
	MaxJobsPerPrincipal      int      `json:"max_jobs_per_principal"`
	QuotaUnits               int64    `json:"quota_units"`
	MaxActiveQuotaUnits      int64    `json:"max_active_quota_units"`
	MaxInputBytes            int64    `json:"max_input_bytes"`
	MaxMaterials             int      `json:"max_materials"`
	MaxSourceDurationMS      int64    `json:"max_source_duration_ms"`
	MaxPlanSegments          int      `json:"max_plan_segments"`
	MaxOutputDurationMS      int64    `json:"max_output_duration_ms"`
	MaxWidth                 int      `json:"max_width"`
	MaxHeight                int      `json:"max_height"`
	MaxFPS                   int      `json:"max_fps"`
	MaxArtifacts             int      `json:"max_artifacts"`
	MaxArtifactBytes         int64    `json:"max_artifact_bytes"`
	MaxSubmitAttempts        int      `json:"max_submit_attempts"`
	SubmitLeaseMS            int64    `json:"submit_lease_ms"`
	PollInitialMS            int64    `json:"poll_initial_ms"`
	PollMaxMS                int64    `json:"poll_max_ms"`
	PollLeaseMS              int64    `json:"poll_lease_ms"`
	MaxPolls                 int      `json:"max_polls"`
	ArtifactRetentionSeconds int64    `json:"artifact_retention_seconds"`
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
	if err := allowOnlyKeys(server, "server",
		"provider", "allowed_artifact_kinds", "max_jobs_per_principal",
		"quota_units", "max_active_quota_units", "max_input_bytes", "max_materials",
		"max_source_duration_ms", "max_plan_segments", "max_output_duration_ms",
		"max_width", "max_height", "max_fps", "max_artifacts", "max_artifact_bytes",
		"max_submit_attempts", "submit_lease_ms", "poll_lease_ms",
		"artifact_retention_days", "poll_interval_seconds", "poll_timeout_seconds",
	); err != nil {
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
	if _, err := v3ServerPolicyFromConfig(server); err != nil {
		return err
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

// v3ServerPolicyFromConfig 将管理端单位显式换算为 generation wire 单位。
// V3 首版采用固定轮询间隔，因此 poll_initial_ms 与 poll_max_ms 都由同一
// poll_interval_seconds 得出；poll_timeout_seconds 必须是该间隔的整数倍，
// 使 max_polls 是唯一、确定的结果，而不是另猜一个默认值。
func v3ServerPolicyFromConfig(server map[string]any) (V3ServerPolicy, error) {
	values := make(map[string]int64, 20)
	for _, field := range []string{
		"max_jobs_per_principal", "quota_units", "max_active_quota_units", "max_input_bytes",
		"max_materials", "max_source_duration_ms", "max_plan_segments", "max_output_duration_ms",
		"max_width", "max_height", "max_fps", "max_artifacts", "max_artifact_bytes",
		"max_submit_attempts", "submit_lease_ms", "poll_lease_ms",
		"artifact_retention_days", "poll_interval_seconds", "poll_timeout_seconds",
	} {
		value, ok := positiveInt64(server[field])
		if !ok {
			return V3ServerPolicy{}, fmt.Errorf("server.%s 须为 1..%d 的整数", field, int64(math.MaxInt32))
		}
		values[field] = value
	}
	intervalSeconds := values["poll_interval_seconds"]
	timeoutSeconds := values["poll_timeout_seconds"]
	if timeoutSeconds < intervalSeconds {
		return V3ServerPolicy{}, fmt.Errorf("server.poll_timeout_seconds 不得小于 poll_interval_seconds")
	}
	if timeoutSeconds%intervalSeconds != 0 {
		return V3ServerPolicy{}, fmt.Errorf("server.poll_timeout_seconds 须为 poll_interval_seconds 的整数倍")
	}
	configuredKinds := server["allowed_artifact_kinds"].([]any)
	kinds := make([]string, 0, len(configuredKinds))
	for _, configured := range configuredKinds {
		kinds = append(kinds, configured.(string))
	}
	policy := V3ServerPolicy{
		Provider:                 server["provider"].(string),
		AllowedArtifactKinds:     kinds,
		MaxJobsPerPrincipal:      int(values["max_jobs_per_principal"]),
		QuotaUnits:               values["quota_units"],
		MaxActiveQuotaUnits:      values["max_active_quota_units"],
		MaxInputBytes:            values["max_input_bytes"],
		MaxMaterials:             int(values["max_materials"]),
		MaxSourceDurationMS:      values["max_source_duration_ms"],
		MaxPlanSegments:          int(values["max_plan_segments"]),
		MaxOutputDurationMS:      values["max_output_duration_ms"],
		MaxWidth:                 int(values["max_width"]),
		MaxHeight:                int(values["max_height"]),
		MaxFPS:                   int(values["max_fps"]),
		MaxArtifacts:             int(values["max_artifacts"]),
		MaxArtifactBytes:         values["max_artifact_bytes"],
		MaxSubmitAttempts:        int(values["max_submit_attempts"]),
		SubmitLeaseMS:            values["submit_lease_ms"],
		PollInitialMS:            intervalSeconds * v3MillisecondsPerSecond,
		PollMaxMS:                intervalSeconds * v3MillisecondsPerSecond,
		PollLeaseMS:              values["poll_lease_ms"],
		MaxPolls:                 int(timeoutSeconds / intervalSeconds),
		ArtifactRetentionSeconds: values["artifact_retention_days"] * v3SecondsPerDay,
	}
	if err := policy.validate(); err != nil {
		return V3ServerPolicy{}, fmt.Errorf("server 策略无效: %w", err)
	}
	return policy, nil
}

// validate 应用 generation PolicySnapshot.Validate 的全部资源上限；
// positiveInt64 另保留 billing 原有 MaxInt32 上限，并保证数值可安全转换为 int。
func (p V3ServerPolicy) validate() error {
	if p.MaxJobsPerPrincipal <= 0 {
		return fmt.Errorf("max_jobs_per_principal 必须为正整数")
	}
	if len(p.AllowedArtifactKinds) == 0 {
		return fmt.Errorf("allowed_artifact_kinds 不得为空")
	}
	seenKinds := make(map[string]struct{}, len(p.AllowedArtifactKinds))
	for _, kind := range p.AllowedArtifactKinds {
		if kind != "video" && kind != "slice_plan" {
			return fmt.Errorf("allowed_artifact_kinds 含不支持的类型")
		}
		if _, exists := seenKinds[kind]; exists {
			return fmt.Errorf("allowed_artifact_kinds 含重复类型")
		}
		seenKinds[kind] = struct{}{}
	}
	if p.QuotaUnits > p.MaxActiveQuotaUnits {
		return fmt.Errorf("quota_units 不得超过 max_active_quota_units")
	}
	if p.PollInitialMS > p.PollMaxMS {
		return fmt.Errorf("poll_initial_ms 不得超过 poll_max_ms")
	}
	for _, bound := range []struct {
		name  string
		value int64
		max   int64
	}{
		{"max_active_quota_units", p.MaxActiveQuotaUnits, 1_000_000_000_000},
		{"max_input_bytes", p.MaxInputBytes, 1 << 30},
		{"max_source_duration_ms", p.MaxSourceDurationMS, 7 * v3SecondsPerDay * v3MillisecondsPerSecond},
		{"max_output_duration_ms", p.MaxOutputDurationMS, 7 * v3SecondsPerDay * v3MillisecondsPerSecond},
		{"max_artifact_bytes", p.MaxArtifactBytes, 1 << 40},
		{"submit_lease_ms", p.SubmitLeaseMS, v3SecondsPerDay * v3MillisecondsPerSecond},
		{"poll_initial_ms", p.PollInitialMS, v3SecondsPerDay * v3MillisecondsPerSecond},
		{"poll_max_ms", p.PollMaxMS, v3SecondsPerDay * v3MillisecondsPerSecond},
		{"poll_lease_ms", p.PollLeaseMS, v3SecondsPerDay * v3MillisecondsPerSecond},
		{"artifact_retention_seconds", p.ArtifactRetentionSeconds, 366 * v3SecondsPerDay},
	} {
		if bound.value > bound.max {
			return fmt.Errorf("%s 超过上限 %d", bound.name, bound.max)
		}
	}
	for _, bound := range []struct {
		name  string
		value int
		max   int
	}{
		{"max_materials", p.MaxMaterials, 10000},
		{"max_plan_segments", p.MaxPlanSegments, 100000},
		{"max_width", p.MaxWidth, 16384},
		{"max_height", p.MaxHeight, 16384},
		{"max_fps", p.MaxFPS, 1000},
		{"max_artifacts", p.MaxArtifacts, 1000},
		{"max_submit_attempts", p.MaxSubmitAttempts, 1000},
		{"max_polls", p.MaxPolls, 100000},
	} {
		if bound.value > bound.max {
			return fmt.Errorf("%s 超过上限 %d", bound.name, bound.max)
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

// V3ServerPolicyForRow 输出仅用于 generation_auth 的完整服务端策略快照。
func V3ServerPolicyForRow(row *ParamsRow) (V3ServerPolicy, error) {
	root, err := decodeDynamicObject(row.Payload)
	if err != nil {
		return V3ServerPolicy{}, err
	}
	if err := validateV3Payload(root); err != nil {
		return V3ServerPolicy{}, err
	}
	return v3ServerPolicyFromConfig(root["server"].(map[string]any))
}
