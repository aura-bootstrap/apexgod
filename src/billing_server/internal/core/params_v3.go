package core

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

//go:embed params_defaults_v3.json
var paramsDefaultsV3JSON []byte

//go:embed params_defaults_v3_system.json
var paramsDefaultsV3SystemJSON []byte

const (
	v3SecondsPerDay         = 24 * 60 * 60
	v3MillisecondsPerSecond = 1000
)

var v3SystemConfigKeys = []string{"provider", "deepseek", "minimax"}
var v3GenerationConfigKeys = []string{
	"resolution_credits", "duration_seconds", "allowed_ratios",
	"allowed_output_resolutions", "default_output_resolution",
}

// V3ServerPolicy 是 generation_auth 的 server_policy_snapshot wire DTO。
// 字段与 generation_server/contracts.PolicySnapshot 一一对应；字段名冻结字节、毫秒和秒单位。
type V3ServerPolicy struct {
	Provider                 string   `json:"provider"`
	AllowedArtifactKinds     []string `json:"allowed_artifact_kinds"`
	MaxJobsPerPrincipal      int      `json:"max_jobs_per_principal"`
	QuotaUnits               int64    `json:"quota_units"`
	MaxActiveQuotaUnits      int64    `json:"max_active_quota_units"`
	MaxInputBytes            int64    `json:"max_input_bytes"`
	MaxOutputDurationMS      int64    `json:"max_output_duration_ms"`
	MaxWidth                 int      `json:"max_width"`
	MaxHeight                int      `json:"max_height"`
	MaxFPS                   int      `json:"max_fps"`
	MaxArtifacts             int      `json:"max_artifacts"`
	MaxArtifactBytes         int64    `json:"max_artifact_bytes"`
	MaxRefinementAttempts    int      `json:"max_refinement_attempts"`
	RefineLeaseMS            int64    `json:"refine_lease_ms"`
	MaxSubmitAttempts        int      `json:"max_submit_attempts"`
	SubmitLeaseMS            int64    `json:"submit_lease_ms"`
	PollInitialMS            int64    `json:"poll_initial_ms"`
	PollMaxMS                int64    `json:"poll_max_ms"`
	PollLeaseMS              int64    `json:"poll_lease_ms"`
	MaxPolls                 int      `json:"max_polls"`
	ArtifactRetentionSeconds int64    `json:"artifact_retention_seconds"`
}

type V3TextTemplate struct {
	ID                string `json:"id"`
	Version           int64  `json:"version"`
	Name              string `json:"name"`
	VisualRequirement string `json:"visual_requirement"`
	CameraRequirement string `json:"camera_requirement"`
	DialogueText      string `json:"dialogue_text"`
}

type V3ProviderExecution struct {
	URL       string `json:"url"`
	Model     string `json:"model"`
	SecretARN string `json:"secret_arn"`
}

type V3ExecutionSnapshot struct {
	Template V3TextTemplate      `json:"template"`
	DeepSeek V3ProviderExecution `json:"deepseek"`
	MiniMax  V3ProviderExecution `json:"minimax"`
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
	if err := rejectSecretKeys(cur); err != nil {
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
	stripV3SystemConfig(cur)
	stripV3SystemConfig(prev)
	mergeMissingObjects(cur, prev)
	mergeMissingObjects(cur, def)
	if err := hydrateV3TemplateRefs(cur, prev); err != nil {
		return nil, err
	}
	if err := validateV3UserPayload(cur); err != nil {
		return nil, err
	}
	return json.Marshal(cur)
}

func completeV3SystemPayload(payload, current json.RawMessage) (json.RawMessage, error) {
	cur, err := decodeDynamicObject(payload)
	if err != nil {
		return nil, err
	}
	prev, err := decodeDynamicObject(current)
	if err != nil && len(current) != 0 {
		return nil, err
	}
	def, err := decodeDynamicObject(paramsDefaultsV3SystemJSON)
	if err != nil {
		return nil, fmt.Errorf("内置 V3 系统默认值表解析失败: %w", err)
	}
	mergeMissingObjects(cur, prev)
	mergeMissingObjects(cur, def)
	if err := validateV3SystemPayload(cur); err != nil {
		return nil, err
	}
	return json.Marshal(cur)
}

func stripV3SystemConfig(root map[string]any) {
	server, ok := root["server"].(map[string]any)
	if !ok {
		return
	}
	for _, key := range v3SystemConfigKeys {
		delete(server, key)
	}
}

func projectV3UserPayload(payload json.RawMessage) (json.RawMessage, error) {
	root, err := decodeDynamicObject(payload)
	if err != nil {
		return nil, err
	}
	if err := applyV3GenerationDefaults(root); err != nil {
		return nil, err
	}
	stripV3SystemConfig(root)
	if err := projectV3TemplateIDs(root); err != nil {
		return nil, err
	}
	return json.Marshal(root)
}

func projectV3TemplateIDs(root map[string]any) error {
	server, ok := root["server"].(map[string]any)
	if !ok {
		return fmt.Errorf("server 须为对象")
	}
	rawTemplates, present := server["templates"]
	if !present {
		return nil
	}
	templates, ok := rawTemplates.([]any)
	if !ok {
		return fmt.Errorf("server.templates 须为数组")
	}
	ids := make([]any, 0, len(templates))
	for _, rawTemplate := range templates {
		template, ok := rawTemplate.(map[string]any)
		if !ok {
			return fmt.Errorf("server.templates 含非法模板")
		}
		id, ok := template["id"].(string)
		if !ok || !v3TemplateIDPattern.MatchString(id) {
			return fmt.Errorf("server.templates 含非法模板 ID")
		}
		ids = append(ids, id)
	}
	server["templates"] = ids
	return nil
}

func hydrateV3TemplateRefs(cur, prev map[string]any) error {
	server, ok := cur["server"].(map[string]any)
	if !ok {
		return fmt.Errorf("server 须为对象")
	}
	rawTemplates, ok := server["templates"].([]any)
	if !ok {
		return fmt.Errorf("server.templates 须为数组")
	}
	byID := make(map[string]any)
	if previousServer, ok := prev["server"].(map[string]any); ok {
		if previousTemplates, ok := previousServer["templates"].([]any); ok {
			for _, rawTemplate := range previousTemplates {
				if template, ok := rawTemplate.(map[string]any); ok {
					if id, ok := template["id"].(string); ok {
						byID[id] = template
					}
				}
			}
		}
	}
	for index, rawTemplate := range rawTemplates {
		id, ok := rawTemplate.(string)
		if !ok {
			continue
		}
		template, exists := byID[id]
		if !exists {
			return fmt.Errorf("server.templates[%d] 引用了当前配置中不存在的模板 %s", index, id)
		}
		rawTemplates[index] = template
	}
	return nil
}

func overlayV3SystemConfig(userPayload, systemPayload json.RawMessage) (json.RawMessage, error) {
	user, err := decodeDynamicObject(userPayload)
	if err != nil {
		return nil, err
	}
	if err := applyV3GenerationDefaults(user); err != nil {
		return nil, err
	}
	system, err := decodeDynamicObject(systemPayload)
	if err != nil {
		return nil, err
	}
	stripV3SystemConfig(user)
	if err := validateV3UserPayload(user); err != nil {
		return nil, err
	}
	if err := validateV3SystemPayload(system); err != nil {
		return nil, err
	}
	userServer := user["server"].(map[string]any)
	systemServer := system["server"].(map[string]any)
	for _, key := range v3SystemConfigKeys {
		userServer[key] = systemServer[key]
	}
	if err := validateV3Payload(user); err != nil {
		return nil, err
	}
	return json.Marshal(user)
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

func applyV3GenerationDefaults(root map[string]any) error {
	server, ok := root["server"].(map[string]any)
	if !ok {
		return nil
	}
	defaults, err := decodeDynamicObject(paramsDefaultsV3JSON)
	if err != nil {
		return fmt.Errorf("内置 V3 默认值表解析失败: %w", err)
	}
	defaultServer := defaults["server"].(map[string]any)
	for _, key := range v3GenerationConfigKeys {
		if key != "resolution_credits" {
			if _, present := server[key]; !present {
				server[key] = defaultServer[key]
			}
		}
	}
	if _, present := server["resolution_credits"]; !present {
		credits := defaultServer["resolution_credits"]
		if quota, ok := positiveInt64(server["quota_units"]); ok {
			if resolutions, ok := server["allowed_resolutions"].([]any); ok {
				legacyCredits := map[string]any{}
				for _, rawResolution := range resolutions {
					if resolution, ok := rawResolution.(string); ok {
						legacyCredits[resolution] = quota
					}
				}
				credits = legacyCredits
			}
		}
		server["resolution_credits"] = credits
	}
	return nil
}

func decodeV3PayloadWithGenerationDefaults(payload json.RawMessage) (map[string]any, error) {
	root, err := decodeDynamicObject(payload)
	if err != nil {
		return nil, err
	}
	if err := applyV3GenerationDefaults(root); err != nil {
		return nil, err
	}
	return root, nil
}

func validateV3Payload(raw any) error {
	return validateV3PayloadScope(raw, true)
}

func validateV3UserPayload(raw any) error {
	return validateV3PayloadScope(raw, false)
}

func validateV3PayloadScope(raw any, includeSystem bool) error {
	root, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("V3 payload 须为 JSON 对象")
	}
	if err := allowOnlyKeys(root, "根对象", "contract_version", "client", "server"); err != nil {
		return err
	}
	contract, ok := positiveInt64(root["contract_version"])
	if !ok || contract != V3ContractVersion {
		return fmt.Errorf("contract_version 须为整数 %d", V3ContractVersion)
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
	allowedServerKeys := []string{
		"templates", "allowed_resolutions", "resolution_credits", "duration_seconds", "allowed_ratios",
		"allowed_output_resolutions", "default_output_resolution", "allowed_artifact_kinds", "max_jobs_per_principal",
		"quota_units", "max_active_quota_units", "max_input_bytes", "max_output_duration_ms",
		"max_width", "max_height", "max_fps", "max_artifacts", "max_artifact_bytes",
		"max_refinement_attempts", "refine_lease_ms", "max_submit_attempts", "submit_lease_ms", "poll_lease_ms",
		"artifact_retention_days", "poll_interval_seconds", "poll_timeout_seconds",
	}
	if includeSystem {
		allowedServerKeys = append(allowedServerKeys, v3SystemConfigKeys...)
	}
	if err := allowOnlyKeys(server, "server", allowedServerKeys...); err != nil {
		return err
	}
	if includeSystem {
		if provider, ok := server["provider"].(string); !ok || provider != "minimax-h3" {
			return fmt.Errorf("server.provider 仅支持 minimax-h3")
		}
		if err := validateV3ProviderConfigs(server); err != nil {
			return err
		}
	}
	if err := validateV3Templates(server["templates"]); err != nil {
		return err
	}
	if err := validateV3Resolutions(server["allowed_resolutions"]); err != nil {
		return err
	}
	if err := validateV3GenerationConfig(server); err != nil {
		return err
	}
	kinds, ok := server["allowed_artifact_kinds"].([]any)
	if !ok || len(kinds) != 1 || kinds[0] != "video" {
		return fmt.Errorf("server.allowed_artifact_kinds 必须仅为 [video]")
	}
	if _, err := v3ServerPolicyFromConfig(server); err != nil {
		return err
	}
	return rejectSecretKeys(root)
}

func validateV3SystemPayload(raw any) error {
	root, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("V3 系统配置须为 JSON 对象")
	}
	if err := allowOnlyKeys(root, "系统配置根对象", "contract_version", "server"); err != nil {
		return err
	}
	contract, ok := positiveInt64(root["contract_version"])
	if !ok || contract != V3ContractVersion {
		return fmt.Errorf("contract_version 须为整数 %d", V3ContractVersion)
	}
	server, ok := root["server"].(map[string]any)
	if !ok {
		return fmt.Errorf("server 须为对象")
	}
	if err := allowOnlyKeys(server, "server", v3SystemConfigKeys...); err != nil {
		return err
	}
	if provider, ok := server["provider"].(string); !ok || provider != "minimax-h3" {
		return fmt.Errorf("server.provider 仅支持 minimax-h3")
	}
	if err := validateV3ProviderConfigs(server); err != nil {
		return err
	}
	return rejectSecretKeys(root)
}

var v3TemplateIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validateV3ProviderConfigs(server map[string]any) error {
	for _, provider := range []struct {
		name  string
		model string
	}{{"deepseek", "deepseek-v4.1-flash"}, {"minimax", "MiniMax-H3"}} {
		config, ok := server[provider.name].(map[string]any)
		if !ok {
			return fmt.Errorf("server.%s 须为对象", provider.name)
		}
		if err := allowOnlyKeys(config, "server."+provider.name, "url", "model"); err != nil {
			return err
		}
		rawURL, ok := config["url"].(string)
		if !ok || len(rawURL) > 4096 || !utf8.ValidString(rawURL) {
			return fmt.Errorf("server.%s.url 须为空或有效 HTTPS 端点", provider.name)
		}
		if rawURL != "" {
			endpoint, err := url.Parse(rawURL)
			if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil ||
				endpoint.RawQuery != "" || endpoint.Fragment != "" {
				return fmt.Errorf("server.%s.url 须为不含凭据、查询或 fragment 的 HTTPS 端点", provider.name)
			}
		}
		if config["model"] != provider.model {
			return fmt.Errorf("server.%s.model 固定为 %s", provider.name, provider.model)
		}
	}
	return nil
}

func validateV3Templates(raw any) error {
	templates, ok := raw.([]any)
	if !ok {
		return fmt.Errorf("server.templates 须为数组")
	}
	seen := make(map[string]struct{}, len(templates))
	for index, rawTemplate := range templates {
		path := fmt.Sprintf("server.templates[%d]", index)
		template, ok := rawTemplate.(map[string]any)
		if !ok {
			return fmt.Errorf("%s 须为对象", path)
		}
		if err := allowOnlyKeys(template, path,
			"id", "version", "name", "visual_requirement", "camera_requirement", "dialogue_text"); err != nil {
			return err
		}
		id, ok := template["id"].(string)
		if !ok || !v3TemplateIDPattern.MatchString(id) {
			return fmt.Errorf("%s.id 须为 1..64 位字母、数字、下划线或连字符", path)
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("server.templates 含重复 id %s", id)
		}
		seen[id] = struct{}{}
		if version, ok := positiveInt64(template["version"]); !ok || version < 1 {
			return fmt.Errorf("%s.version 须为正整数", path)
		}
		for _, field := range []struct {
			name     string
			maxRunes int
		}{{"name", 256}, {"visual_requirement", 16384}, {"camera_requirement", 16384}, {"dialogue_text", 16384}} {
			value, ok := template[field.name].(string)
			if !ok || !utf8.ValidString(value) || strings.TrimSpace(value) == "" || utf8.RuneCountInString(value) > field.maxRunes {
				return fmt.Errorf("%s.%s 须为非空且不超过 %d 字符的字符串", path, field.name, field.maxRunes)
			}
		}
	}
	return nil
}

func validateV3Resolutions(raw any) error {
	resolutions, ok := raw.([]any)
	if !ok || len(resolutions) == 0 {
		return fmt.Errorf("server.allowed_resolutions 须为非空数组")
	}
	seen := make(map[string]struct{}, len(resolutions))
	for _, rawResolution := range resolutions {
		resolution, ok := rawResolution.(string)
		if !ok || !v3GenerationResolutionAllowed(resolution) {
			return fmt.Errorf("server.allowed_resolutions 仅支持 480p、768P、1080p、2K")
		}
		if _, exists := seen[resolution]; exists {
			return fmt.Errorf("server.allowed_resolutions 含重复项 %s", resolution)
		}
		seen[resolution] = struct{}{}
	}
	return nil
}

func v3GenerationResolutionAllowed(value string) bool {
	switch value {
	case "480p", "768P", "1080p", "2K":
		return true
	default:
		return false
	}
}

func v3GenerationRatioAllowed(value string) bool {
	switch value {
	case "adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16":
		return true
	default:
		return false
	}
}

func validateV3GenerationConfig(server map[string]any) error {
	credits, err := v3ResolutionCredits(server)
	if err != nil {
		return err
	}
	maxActive, maxOK := positiveInt64(server["max_active_quota_units"])
	for _, rawResolution := range server["allowed_resolutions"].([]any) {
		resolution := rawResolution.(string)
		credit, present := credits[resolution]
		if !present {
			return fmt.Errorf("server.resolution_credits 缺少 %s", resolution)
		}
		if maxOK && credit > maxActive {
			return fmt.Errorf("server.resolution_credits.%s 不得超过 max_active_quota_units", resolution)
		}
	}
	duration, ok := server["duration_seconds"].(map[string]any)
	if !ok {
		return fmt.Errorf("server.duration_seconds 须为对象")
	}
	if err := allowOnlyKeys(duration, "server.duration_seconds", "min", "max", "default"); err != nil {
		return err
	}
	minimum, minOK := positiveInt64(duration["min"])
	maximum, maxOK := positiveInt64(duration["max"])
	defaultDuration, defaultOK := positiveInt64(duration["default"])
	if !minOK || !maxOK || !defaultOK || minimum < 4 || maximum > 30 || minimum > maximum || defaultDuration < minimum || defaultDuration > maximum {
		return fmt.Errorf("server.duration_seconds 须满足 4 ≤ min ≤ default ≤ max ≤ 30")
	}
	if err := validateV3StringOptions(server["allowed_ratios"], "server.allowed_ratios", []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}); err != nil {
		return err
	}
	if err := validateV3StringOptions(server["allowed_output_resolutions"], "server.allowed_output_resolutions", []string{"original", "720P", "1080P", "2K", "4K"}); err != nil {
		return err
	}
	defaultOutput, ok := server["default_output_resolution"].(string)
	if !ok || !v3StringOptionAllowed(server["allowed_output_resolutions"], defaultOutput) {
		return fmt.Errorf("server.default_output_resolution 必须属于 allowed_output_resolutions")
	}
	return nil
}

func validateV3StringOptions(raw any, path string, allowed []string) error {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return fmt.Errorf("%s 须为非空数组", path)
	}
	seen := make(map[string]struct{}, len(items))
	for _, rawItem := range items {
		item, ok := rawItem.(string)
		if !ok {
			return fmt.Errorf("%s 含非法选项", path)
		}
		valid := false
		for _, candidate := range allowed {
			if item == candidate {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("%s 含不支持的选项 %s", path, item)
		}
		if _, exists := seen[item]; exists {
			return fmt.Errorf("%s 含重复项 %s", path, item)
		}
		seen[item] = struct{}{}
	}
	return nil
}

func v3StringOptionAllowed(raw any, wanted string) bool {
	items, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		if item == wanted {
			return true
		}
	}
	return false
}

func v3StringOptions(raw any) []string {
	items := raw.([]any)
	options := make([]string, 0, len(items))
	for _, item := range items {
		options = append(options, item.(string))
	}
	return options
}

func v3ResolutionCredits(server map[string]any) (map[string]int64, error) {
	raw, ok := server["resolution_credits"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("server.resolution_credits 须为对象")
	}
	if err := allowOnlyKeys(raw, "server.resolution_credits", "480p", "768P", "1080p", "2K"); err != nil {
		return nil, err
	}
	credits := make(map[string]int64, len(raw))
	for resolution, rawCredit := range raw {
		credit, ok := positiveInt64(rawCredit)
		if !ok {
			return nil, fmt.Errorf("server.resolution_credits.%s 须为正整数", resolution)
		}
		credits[resolution] = credit
	}
	return credits, nil
}

func validateV3GenerationSelection(server map[string]any, resolution string, durationSeconds int, ratio string) error {
	if !v3StringOptionAllowed(server["allowed_resolutions"], resolution) {
		return fmt.Errorf("所选生成分辨率不在当前配置允许范围")
	}
	duration := server["duration_seconds"].(map[string]any)
	minimum, _ := positiveInt64(duration["min"])
	maximum, _ := positiveInt64(duration["max"])
	if int64(durationSeconds) < minimum || int64(durationSeconds) > maximum {
		return fmt.Errorf("所选时长不在当前配置允许范围")
	}
	if !v3StringOptionAllowed(server["allowed_ratios"], ratio) {
		return fmt.Errorf("所选画面比例不在当前配置允许范围")
	}
	return nil
}

func v3TextTemplateFromConfig(raw map[string]any) V3TextTemplate {
	version, _ := positiveInt64(raw["version"])
	return V3TextTemplate{
		ID: raw["id"].(string), Version: version, Name: raw["name"].(string),
		VisualRequirement: raw["visual_requirement"].(string),
		CameraRequirement: raw["camera_requirement"].(string),
		DialogueText:      raw["dialogue_text"].(string),
	}
}

func v3ExecutionSnapshotForRow(row *ParamsRow, templateID string, templateVersion int64) (V3ExecutionSnapshot, error) {
	root, err := decodeV3PayloadWithGenerationDefaults(row.Payload)
	if err != nil {
		return V3ExecutionSnapshot{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	if err := validateV3Payload(root); err != nil {
		return V3ExecutionSnapshot{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	server := root["server"].(map[string]any)
	var selected *V3TextTemplate
	for _, rawTemplate := range server["templates"].([]any) {
		template := v3TextTemplateFromConfig(rawTemplate.(map[string]any))
		if template.ID == templateID && template.Version == templateVersion {
			selected = &template
			break
		}
	}
	if selected == nil {
		return V3ExecutionSnapshot{}, cerr(CodeTemplateInvalid, "所选模板不存在或版本不匹配")
	}
	return v3ExecutionSnapshotForTemplate(server, *selected)
}

func v3ExecutionSnapshotForDevelopmentRow(row *ParamsRow, template V3TextTemplate) (V3ExecutionSnapshot, error) {
	root, err := decodeV3PayloadWithGenerationDefaults(row.Payload)
	if err != nil {
		return V3ExecutionSnapshot{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	if err := validateV3Payload(root); err != nil {
		return V3ExecutionSnapshot{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	return v3ExecutionSnapshotForTemplate(root["server"].(map[string]any), template)
}

func validateDevelopmentV3Template(template V3TextTemplate) error {
	raw, err := json.Marshal(template)
	if err != nil {
		return err
	}
	decoded, err := decodeDynamicObject(raw)
	if err != nil {
		return err
	}
	return validateV3Templates([]any{decoded})
}

func v3ExecutionSnapshotForTemplate(server map[string]any, template V3TextTemplate) (V3ExecutionSnapshot, error) {
	execution := V3ExecutionSnapshot{Template: template}
	for _, provider := range []struct {
		name        string
		destination *V3ProviderExecution
	}{{"deepseek", &execution.DeepSeek}, {"minimax", &execution.MiniMax}} {
		config := server[provider.name].(map[string]any)
		provider.destination.URL = config["url"].(string)
		provider.destination.Model = config["model"].(string)
		if provider.destination.URL == "" {
			return V3ExecutionSnapshot{}, cerr(CodeProviderNotConfigured, "DeepSeek/MiniMax URL 与 Key 必须全部配置")
		}
	}
	return execution, nil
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
	if value, ok := raw.(int64); ok {
		return value, value >= 1 && value <= math.MaxInt32
	}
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
			for _, secret := range []string{"key", "token", "secret", "password", "authorization", "apikey", "credential", "headers", "privatekey", "accesskey"} {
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
	values := make(map[string]int64, 19)
	for _, field := range []string{
		"max_jobs_per_principal", "quota_units", "max_active_quota_units", "max_input_bytes",
		"max_output_duration_ms", "max_width", "max_height", "max_fps", "max_artifacts", "max_artifact_bytes",
		"max_refinement_attempts", "refine_lease_ms", "max_submit_attempts", "submit_lease_ms", "poll_lease_ms",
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
	provider, _ := server["provider"].(string)
	if provider == "" {
		provider = "minimax-h3"
	}
	policy := V3ServerPolicy{
		Provider:                 provider,
		AllowedArtifactKinds:     kinds,
		MaxJobsPerPrincipal:      int(values["max_jobs_per_principal"]),
		QuotaUnits:               values["quota_units"],
		MaxActiveQuotaUnits:      values["max_active_quota_units"],
		MaxInputBytes:            values["max_input_bytes"],
		MaxOutputDurationMS:      values["max_output_duration_ms"],
		MaxWidth:                 int(values["max_width"]),
		MaxHeight:                int(values["max_height"]),
		MaxFPS:                   int(values["max_fps"]),
		MaxArtifacts:             int(values["max_artifacts"]),
		MaxArtifactBytes:         values["max_artifact_bytes"],
		MaxRefinementAttempts:    int(values["max_refinement_attempts"]),
		RefineLeaseMS:            values["refine_lease_ms"],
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
	if len(p.AllowedArtifactKinds) != 1 || p.AllowedArtifactKinds[0] != "video" {
		return fmt.Errorf("allowed_artifact_kinds 必须仅为 [video]")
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
		{"max_output_duration_ms", p.MaxOutputDurationMS, 7 * v3SecondsPerDay * v3MillisecondsPerSecond},
		{"max_artifact_bytes", p.MaxArtifactBytes, 1 << 40},
		{"refine_lease_ms", p.RefineLeaseMS, v3SecondsPerDay * v3MillisecondsPerSecond},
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
		{"max_width", p.MaxWidth, 16384},
		{"max_height", p.MaxHeight, 16384},
		{"max_fps", p.MaxFPS, 1000},
		{"max_artifacts", p.MaxArtifacts, 1000},
		{"max_refinement_attempts", p.MaxRefinementAttempts, 1000},
		{"max_submit_attempts", p.MaxSubmitAttempts, 1000},
		{"max_polls", p.MaxPolls, 100000},
	} {
		if bound.value > bound.max {
			return fmt.Errorf("%s 超过上限 %d", bound.name, bound.max)
		}
	}
	return nil
}

// V3ClientParams 输出 client-only 投影，绝不携带 server 策略、Provider 配置或上游秘密。
func V3ClientParams(row *ParamsRow) (map[string]any, error) {
	root, err := decodeV3PayloadWithGenerationDefaults(row.Payload)
	if err != nil {
		return nil, err
	}
	stripV3SystemConfig(root)
	if err := validateV3UserPayload(root); err != nil {
		return nil, err
	}
	client := root["client"].(map[string]any)
	ui := client["ui"].(map[string]any)
	server := root["server"].(map[string]any)
	rawTemplates := server["templates"].([]any)
	templates := make([]string, 0, len(rawTemplates))
	for _, rawTemplate := range rawTemplates {
		templates = append(templates, rawTemplate.(map[string]any)["id"].(string))
	}
	rawResolutions := server["allowed_resolutions"].([]any)
	resolutions := make([]string, 0, len(rawResolutions))
	for _, rawResolution := range rawResolutions {
		resolutions = append(resolutions, rawResolution.(string))
	}
	credits, _ := v3ResolutionCredits(server)
	duration := server["duration_seconds"].(map[string]any)
	minimum, _ := positiveInt64(duration["min"])
	maximum, _ := positiveInt64(duration["max"])
	defaultDuration, _ := positiveInt64(duration["default"])
	return map[string]any{
		"contract_version": V3ContractVersion,
		"client": map[string]any{
			"ui": map[string]any{
				"prompt_placeholder": ui["prompt_placeholder"],
				"auto_download":      ui["auto_download"],
			},
		},
		"templates":                  templates,
		"resolutions":                resolutions,
		"resolution_credits":         credits,
		"duration_seconds":           map[string]int64{"min": minimum, "max": maximum, "default": defaultDuration},
		"allowed_ratios":             v3StringOptions(server["allowed_ratios"]),
		"allowed_output_resolutions": v3StringOptions(server["allowed_output_resolutions"]),
		"default_output_resolution":  server["default_output_resolution"],
	}, nil
}

// V3ServerPolicyForRow 输出仅用于 generation_auth 的完整服务端策略快照。
func V3ServerPolicyForRow(row *ParamsRow) (V3ServerPolicy, error) {
	root, err := decodeV3PayloadWithGenerationDefaults(row.Payload)
	if err != nil {
		return V3ServerPolicy{}, err
	}
	if err := validateV3Payload(root); err != nil {
		return V3ServerPolicy{}, err
	}
	return v3ServerPolicyFromConfig(root["server"].(map[string]any))
}

func V3ServerPolicyForGeneration(row *ParamsRow, resolution string, durationSeconds int, ratio string) (V3ServerPolicy, error) {
	root, err := decodeV3PayloadWithGenerationDefaults(row.Payload)
	if err != nil {
		return V3ServerPolicy{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	if err := validateV3Payload(root); err != nil {
		return V3ServerPolicy{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	server := root["server"].(map[string]any)
	if err := validateV3GenerationSelection(server, resolution, durationSeconds, ratio); err != nil {
		return V3ServerPolicy{}, cerr(CodeBadRequest, err.Error())
	}
	policy, err := v3ServerPolicyFromConfig(server)
	if err != nil {
		return V3ServerPolicy{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	credits, _ := v3ResolutionCredits(server)
	policy.QuotaUnits = credits[resolution]
	if err := policy.validate(); err != nil {
		return V3ServerPolicy{}, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	return policy, nil
}
