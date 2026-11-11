package cardkey

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	V3ConfigTrack      = "v3"
	V3ContractVersion  = 2
	v3ParamAADPrefix   = "fengshen-slicer:param:v3\x00"
	v3MaxPromptBytes   = 4096
	v3ParamPackVersion = 3

	codeLocalV3ServerUpgrade = "LOCAL_V3_SERVER_UPGRADE"
	codeLocalV3Config        = "LOCAL_V3_CONFIG_INVALID"
)

var ErrV3ServerUpgrade = errors.New("服务器需升级以支持 V3")
var ErrV3Config = errors.New("V3 配置校验失败")

type V3Config struct {
	ContractVersion          int              `json:"contract_version"`
	Client                   V3ClientConfig   `json:"client"`
	Templates                []string         `json:"templates"`
	Resolutions              []string         `json:"resolutions"`
	ResolutionCredits        map[string]int   `json:"resolution_credits"`
	DurationSeconds          V3DurationConfig `json:"duration_seconds"`
	AllowedRatios            []string         `json:"allowed_ratios"`
	AllowedOutputResolutions []string         `json:"allowed_output_resolutions"`
	DefaultOutputResolution  string           `json:"default_output_resolution"`
}

type V3DurationConfig struct {
	Min     int `json:"min"`
	Max     int `json:"max"`
	Default int `json:"default"`
}

type V3ClientConfig struct {
	UI V3UIConfig `json:"ui"`
}

type V3UIConfig struct {
	PromptPlaceholder string `json:"prompt_placeholder"`
	AutoDownload      bool   `json:"auto_download"`
}

type V3TextTemplate struct {
	ID                string `json:"id"`
	Version           int64  `json:"version"`
	Name              string `json:"name"`
	VisualRequirement string `json:"visual_requirement"`
	CameraRequirement string `json:"camera_requirement"`
	DialogueText      string `json:"dialogue_text"`
}

type V3TemplateSummary struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
}

type V3ConfigRef struct {
	Track           string `json:"track"`
	ParamVersion    int64  `json:"param_version"`
	ContractVersion int    `json:"contract_version"`
}

type v3ParamDownload struct {
	Pack      *ParamPack
	Nonce     string
	Ref       V3ConfigRef
	Unchanged bool
}

type v3ConfigWire struct {
	ContractVersion          *int            `json:"contract_version"`
	Client                   *v3ClientWire   `json:"client"`
	Templates                *[]string       `json:"templates"`
	Resolutions              *[]string       `json:"resolutions"`
	ResolutionCredits        *map[string]int `json:"resolution_credits"`
	DurationSeconds          *v3DurationWire `json:"duration_seconds"`
	AllowedRatios            *[]string       `json:"allowed_ratios"`
	AllowedOutputResolutions *[]string       `json:"allowed_output_resolutions"`
	DefaultOutputResolution  *string         `json:"default_output_resolution"`
}

type v3DurationWire struct {
	Min     *int `json:"min"`
	Max     *int `json:"max"`
	Default *int `json:"default"`
}

type v3ClientWire struct {
	UI *v3UIWire `json:"ui"`
}

type v3UIWire struct {
	PromptPlaceholder *string `json:"prompt_placeholder"`
	AutoDownload      *bool   `json:"auto_download"`
}

var v3TemplateIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validateV3TemplatesForClient(templates []V3TextTemplate) error {
	seen := make(map[string]struct{}, len(templates))
	for _, template := range templates {
		if !v3TemplateIDPattern.MatchString(template.ID) || template.Version < 1 || template.Version > 1<<31-1 {
			return fmt.Errorf("%w: 模板 ID 或版本非法", ErrV3Config)
		}
		if _, exists := seen[template.ID]; exists {
			return fmt.Errorf("%w: 模板 ID 重复", ErrV3Config)
		}
		seen[template.ID] = struct{}{}
		for _, field := range []struct {
			value    string
			maxRunes int
		}{{template.Name, 256}, {template.VisualRequirement, 16384}, {template.CameraRequirement, 16384}, {template.DialogueText, 16384}} {
			if !utf8.ValidString(field.value) || strings.TrimSpace(field.value) == "" || utf8.RuneCountInString(field.value) > field.maxRunes {
				return fmt.Errorf("%w: 模板文本缺失或超长", ErrV3Config)
			}
		}
	}
	return nil
}

func validateV3TemplateIDsForClient(templates []string) error {
	seen := make(map[string]struct{}, len(templates))
	for _, id := range templates {
		if !v3TemplateIDPattern.MatchString(id) {
			return fmt.Errorf("%w: 模板 ID 非法", ErrV3Config)
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("%w: 模板 ID 重复", ErrV3Config)
		}
		seen[id] = struct{}{}
	}
	return nil
}

func validateV3ResolutionsForClient(resolutions []string) error {
	if len(resolutions) == 0 {
		return fmt.Errorf("%w: resolutions 不得为空", ErrV3Config)
	}
	seen := make(map[string]struct{}, len(resolutions))
	for _, resolution := range resolutions {
		if !v3GenerationResolutionAllowedForClient(resolution) {
			return fmt.Errorf("%w: resolutions 含不支持的分辨率", ErrV3Config)
		}
		if _, exists := seen[resolution]; exists {
			return fmt.Errorf("%w: resolutions 含重复项", ErrV3Config)
		}
		seen[resolution] = struct{}{}
	}
	return nil
}

func v3GenerationResolutionAllowedForClient(value string) bool {
	switch value {
	case "480p", "768P", "1080p", "2K":
		return true
	default:
		return false
	}
}

func validateV3OptionsForClient(field string, values, allowed []string) error {
	if len(values) == 0 {
		return fmt.Errorf("%w: %s 不得为空", ErrV3Config, field)
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		valid := false
		for _, candidate := range allowed {
			if value == candidate {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("%w: %s 含不支持的选项", ErrV3Config, field)
		}
		if _, exists := seen[value]; exists {
			return fmt.Errorf("%w: %s 含重复项", ErrV3Config, field)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func validateV3GenerationConfigForClient(config *V3Config) error {
	if len(config.ResolutionCredits) == 0 {
		return fmt.Errorf("%w: resolution_credits 不得为空", ErrV3Config)
	}
	for resolution, credits := range config.ResolutionCredits {
		if !v3GenerationResolutionAllowedForClient(resolution) || credits <= 0 {
			return fmt.Errorf("%w: resolution_credits 内容非法", ErrV3Config)
		}
	}
	for _, resolution := range config.Resolutions {
		if config.ResolutionCredits[resolution] <= 0 {
			return fmt.Errorf("%w: 已开放分辨率缺少 credit", ErrV3Config)
		}
	}
	duration := config.DurationSeconds
	if duration.Min < 4 || duration.Min > duration.Default || duration.Default > duration.Max || duration.Max > 30 {
		return fmt.Errorf("%w: duration_seconds 范围非法", ErrV3Config)
	}
	if err := validateV3OptionsForClient("allowed_ratios", config.AllowedRatios, []string{"adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}); err != nil {
		return err
	}
	outputs := []string{"original", "720P", "1080P", "2K", "4K"}
	if err := validateV3OptionsForClient("allowed_output_resolutions", config.AllowedOutputResolutions, outputs); err != nil {
		return err
	}
	for _, output := range config.AllowedOutputResolutions {
		if config.DefaultOutputResolution == output {
			return nil
		}
	}
	return fmt.Errorf("%w: default_output_resolution 不在允许列表", ErrV3Config)
}

func V3TaskInfo(clientVersion string) (json.RawMessage, error) {
	return V3TaskInfoAt(clientVersion, 0)
}

func V3TaskInfoAt(clientVersion string, baseParamVersion int64) (json.RawMessage, error) {
	clientVersion = strings.TrimSpace(clientVersion)
	if !validV3ClientVersion(clientVersion) {
		return nil, fmt.Errorf("V3 客户端版本须为 3.x.y 数字形式")
	}
	if baseParamVersion < 0 {
		return nil, fmt.Errorf("V3 基准参数版本不得为负数")
	}
	return json.Marshal(struct {
		ConfigTrack      string `json:"config_track"`
		Version          string `json:"ver"`
		ContractVersion  int    `json:"contract_version"`
		BaseParamVersion int64  `json:"base_param_version,omitempty"`
	}{ConfigTrack: V3ConfigTrack, Version: clientVersion, ContractVersion: V3ContractVersion, BaseParamVersion: baseParamVersion})
}

func V3TemplateTaskInfo(clientVersion, query, templateID string, baseParamVersion int64) (json.RawMessage, error) {
	if _, err := V3TaskInfoAt(clientVersion, baseParamVersion); err != nil {
		return nil, err
	}
	if query != "summaries" && query != "detail" {
		return nil, fmt.Errorf("V3 模板查询类型非法")
	}
	if query == "summaries" && templateID != "" || query == "detail" && !v3TemplateIDPattern.MatchString(templateID) {
		return nil, fmt.Errorf("V3 模板查询 ID 非法")
	}
	return json.Marshal(struct {
		ConfigTrack      string `json:"config_track"`
		Version          string `json:"ver"`
		ContractVersion  int    `json:"contract_version"`
		BaseParamVersion int64  `json:"base_param_version,omitempty"`
		TemplateQuery    string `json:"template_query"`
		TemplateID       string `json:"template_id,omitempty"`
	}{ConfigTrack: V3ConfigTrack, Version: clientVersion, ContractVersion: V3ContractVersion,
		BaseParamVersion: baseParamVersion, TemplateQuery: query, TemplateID: templateID})
}

func validV3ClientVersion(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 3 || parts[0] != "3" {
		return false
	}
	for _, part := range parts {
		if part == "" || len(part) > 10 {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// V3ParamAAD 的前缀是线协议常量，V2 legacy AAD 不得据此改写。
func V3ParamAAD(cardKey, taskNonce string, paramVersion int64) string {
	return v3ParamAADPrefix + ParamAAD(cardKey, taskNonce, paramVersion)
}

func (c *Client) fetchV3ParamsDevice(ctx context.Context, cardKey, machineHash, clientVersion string, baseParamVersion int64, identity *DeviceIdentity, fingerprints []HardwareFingerprint) (*v3ParamDownload, error) {
	taskInfo, err := V3TaskInfoAt(clientVersion, baseParamVersion)
	if err != nil {
		return nil, err
	}
	return c.fetchV3TaskDevice(ctx, cardKey, machineHash, baseParamVersion, taskInfo, identity, fingerprints)
}

func (c *Client) fetchV3TaskDevice(ctx context.Context, cardKey, machineHash string, baseParamVersion int64, taskInfo json.RawMessage, identity *DeviceIdentity, fingerprints []HardwareFingerprint) (*v3ParamDownload, error) {
	r, used, err := c.call(ctx, "verify-task", taskInfo, func() (auth, error) {
		return c.newDeviceAuth("verify-task", cardKey, machineHash, identity, fingerprints, taskInfo, nil)
	})
	if err != nil {
		return nil, err
	}
	if !r.OK {
		return nil, &CodedError{Code: r.Code, Message: r.Message}
	}
	if r.ConfigTrack == "" {
		return nil, ErrV3ServerUpgrade
	}
	if r.ConfigTrack != V3ConfigTrack {
		return nil, fmt.Errorf("%w: config_track 须为 v3", ErrV3Config)
	}
	if r.ContractVersion != V3ContractVersion {
		return nil, fmt.Errorf("%w: 不支持的 contract_version %d", ErrV3Config, r.ContractVersion)
	}
	if r.ParamVersion < 1 {
		return nil, fmt.Errorf("%w: param_version 须为正整数", ErrV3Config)
	}
	if r.ParamPack == nil {
		if baseParamVersion > 0 && r.ParamVersion == baseParamVersion {
			return &v3ParamDownload{Unchanged: true, Nonce: used.Nonce, Ref: V3ConfigRef{
				Track: V3ConfigTrack, ParamVersion: r.ParamVersion, ContractVersion: r.ContractVersion,
			}}, nil
		}
		return nil, fmt.Errorf("%w: 服务端未回传参数包", ErrV3Config)
	}
	if r.ParamPack.V != v3ParamPackVersion {
		return nil, fmt.Errorf("%w: 参数包版本须为 3", ErrV3Config)
	}
	return &v3ParamDownload{
		Pack:  r.ParamPack,
		Nonce: used.Nonce,
		Ref: V3ConfigRef{
			Track:           V3ConfigTrack,
			ParamVersion:    r.ParamVersion,
			ContractVersion: r.ContractVersion,
		},
	}, nil
}

func unpackV3Payload(paramKey []byte, pack *ParamPack, cardKey, taskNonce string, paramVersion int64) ([]byte, error) {
	if pack == nil || pack.V != v3ParamPackVersion || paramVersion < 1 {
		return nil, fmt.Errorf("%w: 参数包头非法", ErrV3Config)
	}
	iv, err := base64.StdEncoding.DecodeString(pack.IV)
	if err != nil || len(iv) != 12 {
		return nil, fmt.Errorf("%w: 参数包 IV 非法", ErrV3Config)
	}
	ct, err := base64.StdEncoding.DecodeString(pack.CT)
	if err != nil {
		return nil, fmt.Errorf("%w: 参数包密文非法", ErrV3Config)
	}
	tag, err := base64.StdEncoding.DecodeString(pack.Tag)
	if err != nil || len(tag) != 16 {
		return nil, fmt.Errorf("%w: 参数包 tag 非法", ErrV3Config)
	}
	block, err := aes.NewCipher(paramKey)
	if err != nil {
		return nil, fmt.Errorf("%w: 参数密钥非法", ErrV3Config)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: 参数包算法非法", ErrV3Config)
	}
	plaintext, err := gcm.Open(nil, iv, append(ct, tag...), []byte(V3ParamAAD(cardKey, taskNonce, paramVersion)))
	if err != nil {
		return nil, fmt.Errorf("%w: 参数包认证失败", ErrV3Config)
	}
	return plaintext, nil
}

func unpackV3Config(paramKey []byte, pack *ParamPack, cardKey, taskNonce string, paramVersion int64) (*V3Config, error) {
	plaintext, err := unpackV3Payload(paramKey, pack, cardKey, taskNonce, paramVersion)
	if err != nil {
		return nil, err
	}
	return decodeV3Config(plaintext)
}

func decodeV3Config(plaintext []byte) (*V3Config, error) {
	decoder := json.NewDecoder(bytes.NewReader(plaintext))
	decoder.DisallowUnknownFields()
	var wire v3ConfigWire
	if err := decoder.Decode(&wire); err != nil {
		return nil, fmt.Errorf("%w: client-only schema 非法", ErrV3Config)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: 参数包只能包含一个 JSON 对象", ErrV3Config)
	}
	if wire.ContractVersion == nil || *wire.ContractVersion != V3ContractVersion {
		return nil, fmt.Errorf("%w: 配置 contract_version 须为 %d", ErrV3Config, V3ContractVersion)
	}
	if wire.Client == nil || wire.Client.UI == nil {
		return nil, fmt.Errorf("%w: client.ui 缺失", ErrV3Config)
	}
	if wire.Client.UI.PromptPlaceholder == nil || len(*wire.Client.UI.PromptPlaceholder) > v3MaxPromptBytes {
		return nil, fmt.Errorf("%w: prompt_placeholder 缺失或超长", ErrV3Config)
	}
	if wire.Client.UI.AutoDownload == nil {
		return nil, fmt.Errorf("%w: auto_download 缺失或类型非法", ErrV3Config)
	}
	if wire.Templates == nil {
		return nil, fmt.Errorf("%w: templates 缺失或类型非法", ErrV3Config)
	}
	templates := append(make([]string, 0, len(*wire.Templates)), (*wire.Templates)...)
	if err := validateV3TemplateIDsForClient(templates); err != nil {
		return nil, err
	}
	if wire.Resolutions == nil {
		return nil, fmt.Errorf("%w: resolutions 缺失或类型非法", ErrV3Config)
	}
	resolutions := append([]string(nil), (*wire.Resolutions)...)
	if err := validateV3ResolutionsForClient(resolutions); err != nil {
		return nil, err
	}
	if wire.ResolutionCredits == nil || wire.DurationSeconds == nil || wire.DurationSeconds.Min == nil ||
		wire.DurationSeconds.Max == nil || wire.DurationSeconds.Default == nil || wire.AllowedRatios == nil ||
		wire.AllowedOutputResolutions == nil || wire.DefaultOutputResolution == nil {
		return nil, fmt.Errorf("%w: 生成配置字段缺失或类型非法", ErrV3Config)
	}
	credits := make(map[string]int, len(*wire.ResolutionCredits))
	for resolution, value := range *wire.ResolutionCredits {
		credits[resolution] = value
	}
	config := &V3Config{
		ContractVersion: *wire.ContractVersion,
		Client: V3ClientConfig{UI: V3UIConfig{
			PromptPlaceholder: *wire.Client.UI.PromptPlaceholder,
			AutoDownload:      *wire.Client.UI.AutoDownload,
		}},
		Templates:                templates,
		Resolutions:              resolutions,
		ResolutionCredits:        credits,
		DurationSeconds:          V3DurationConfig{Min: *wire.DurationSeconds.Min, Max: *wire.DurationSeconds.Max, Default: *wire.DurationSeconds.Default},
		AllowedRatios:            append([]string(nil), (*wire.AllowedRatios)...),
		AllowedOutputResolutions: append([]string(nil), (*wire.AllowedOutputResolutions)...),
		DefaultOutputResolution:  *wire.DefaultOutputResolution,
	}
	if err := validateV3GenerationConfigForClient(config); err != nil {
		return nil, err
	}
	return config, nil
}

func (g *Guard) FetchV3(ctx context.Context, clientVersion string) (*V3Config, *V3ConfigRef, error) {
	return g.fetchV3(ctx, clientVersion, 0)
}

func (g *Guard) fetchV3(ctx context.Context, clientVersion string, baseParamVersion int64) (*V3Config, *V3ConfigRef, error) {
	if _, err := V3TaskInfoAt(clientVersion, baseParamVersion); err != nil {
		return nil, nil, err
	}
	if err := g.checkServer(); err != nil {
		return nil, nil, err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, nil, err
	}
	identity, fingerprints, err := g.prepareDevice(ctx, kf)
	if err != nil {
		return nil, nil, err
	}
	paramKey, err := kf.ParamKey()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: param_key DPAPI 解密失败", ErrCredentialInvalid)
	}
	defer zeroBytes(paramKey)
	download, err := g.client().fetchV3ParamsDevice(ctx, kf.CardKey, kf.MachineHash, clientVersion, baseParamVersion, identity, fingerprints)
	if err != nil {
		return nil, nil, err
	}
	if download.Unchanged {
		return nil, &download.Ref, nil
	}
	config, err := unpackV3Config(paramKey, download.Pack, kf.CardKey, download.Nonce, download.Ref.ParamVersion)
	if err != nil {
		return nil, nil, err
	}
	return config, &download.Ref, nil
}

func (g *Guard) fetchV3TemplatePayload(ctx context.Context, clientVersion string, expected *V3ConfigRef, query, templateID string, baseParamVersion int64) ([]byte, *V3ConfigRef, error) {
	taskInfo, err := V3TemplateTaskInfo(clientVersion, query, templateID, baseParamVersion)
	if err != nil {
		return nil, nil, err
	}
	if err := g.checkServer(); err != nil {
		return nil, nil, err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, nil, err
	}
	identity, fingerprints, err := g.prepareDevice(ctx, kf)
	if err != nil {
		return nil, nil, err
	}
	paramKey, err := kf.ParamKey()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: param_key DPAPI 解密失败", ErrCredentialInvalid)
	}
	defer zeroBytes(paramKey)
	download, err := g.client().fetchV3TaskDevice(ctx, kf.CardKey, kf.MachineHash, baseParamVersion, taskInfo, identity, fingerprints)
	if err != nil {
		return nil, nil, err
	}
	if expected != nil && download.Ref != *expected {
		return nil, nil, fmt.Errorf("%w: 模板查询配置版本已变化", ErrV3Config)
	}
	if download.Unchanged {
		return nil, &download.Ref, nil
	}
	plaintext, err := unpackV3Payload(paramKey, download.Pack, kf.CardKey, download.Nonce, download.Ref.ParamVersion)
	if err != nil {
		return nil, nil, err
	}
	return plaintext, &download.Ref, nil
}

func decodeV3TemplateSummaries(plaintext []byte) ([]V3TemplateSummary, error) {
	decoder := json.NewDecoder(bytes.NewReader(plaintext))
	decoder.DisallowUnknownFields()
	var wire struct {
		ContractVersion *int                 `json:"contract_version"`
		Templates       *[]V3TemplateSummary `json:"templates"`
	}
	if err := decoder.Decode(&wire); err != nil {
		return nil, fmt.Errorf("%w: 模板摘要 schema 非法", ErrV3Config)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: 模板摘要只能包含一个 JSON 对象", ErrV3Config)
	}
	if wire.ContractVersion == nil || *wire.ContractVersion != V3ContractVersion || wire.Templates == nil {
		return nil, fmt.Errorf("%w: 模板摘要字段缺失", ErrV3Config)
	}
	summaries := append(make([]V3TemplateSummary, 0, len(*wire.Templates)), (*wire.Templates)...)
	seen := make(map[string]struct{}, len(summaries))
	for _, summary := range summaries {
		if !v3TemplateIDPattern.MatchString(summary.ID) || summary.Version < 1 || summary.Version > 1<<31-1 ||
			!utf8.ValidString(summary.Name) || strings.TrimSpace(summary.Name) == "" || utf8.RuneCountInString(summary.Name) > 256 {
			return nil, fmt.Errorf("%w: 模板摘要内容非法", ErrV3Config)
		}
		if _, exists := seen[summary.ID]; exists {
			return nil, fmt.Errorf("%w: 模板摘要 ID 重复", ErrV3Config)
		}
		seen[summary.ID] = struct{}{}
	}
	return summaries, nil
}

func decodeV3TemplateDetail(plaintext []byte) (*V3TextTemplate, error) {
	decoder := json.NewDecoder(bytes.NewReader(plaintext))
	decoder.DisallowUnknownFields()
	var wire struct {
		ContractVersion *int            `json:"contract_version"`
		Template        *V3TextTemplate `json:"template"`
	}
	if err := decoder.Decode(&wire); err != nil {
		return nil, fmt.Errorf("%w: 模板详情 schema 非法", ErrV3Config)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: 模板详情只能包含一个 JSON 对象", ErrV3Config)
	}
	if wire.ContractVersion == nil || *wire.ContractVersion != V3ContractVersion || wire.Template == nil {
		return nil, fmt.Errorf("%w: 模板详情字段缺失", ErrV3Config)
	}
	if err := validateV3TemplatesForClient([]V3TextTemplate{*wire.Template}); err != nil {
		return nil, err
	}
	return wire.Template, nil
}

// GenerationEnvelope creates a new, locally signed verify-task envelope for
// generation_auth. It does not call public verify-task and therefore cannot burn
// a FetchV3 nonce. Every invocation creates a fresh nonce and signature.
func (g *Guard) GenerationEnvelope(ctx context.Context, clientVersion string, ref *V3ConfigRef) (json.RawMessage, error) {
	taskInfo, err := V3TaskInfo(clientVersion)
	if err != nil {
		return nil, err
	}
	if ref == nil || ref.Track != V3ConfigTrack || ref.ParamVersion < 1 || ref.ContractVersion != V3ContractVersion {
		return nil, fmt.Errorf("%w: generation ConfigRef 非法", ErrV3Config)
	}
	if err := g.checkServer(); err != nil {
		return nil, err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, err
	}
	identity, fingerprints, err := g.prepareDevice(ctx, kf)
	if err != nil {
		return nil, err
	}
	a, err := g.client().newDeviceAuth("verify-task", kf.CardKey, kf.MachineHash, identity, fingerprints, taskInfo, nil)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(envelope{Action: "verify-task", TaskInfo: taskInfo, Auth: a})
	if err != nil {
		return nil, fmt.Errorf("generation 授权信封序列化失败: %w", err)
	}
	return json.RawMessage(raw), nil
}

// HighlightEnvelope signs the traditional task_info for the independent
// synchronous highlight authorizer. It never invokes public verify-task or
// embeds a V3 generation ConfigRef.
func (g *Guard) HighlightEnvelope(ctx context.Context, taskInfo json.RawMessage) (json.RawMessage, error) {
	var object map[string]any
	if err := json.Unmarshal(taskInfo, &object); err != nil || object == nil {
		return nil, fmt.Errorf("高光授权 task_info 非法")
	}
	if err := g.checkServer(); err != nil {
		return nil, err
	}
	kf, err := LoadKeyFile(g.ExeDir)
	if err != nil {
		return nil, err
	}
	identity, fingerprints, err := g.prepareDevice(ctx, kf)
	if err != nil {
		return nil, err
	}
	a, err := g.client().newDeviceAuth("verify-task", kf.CardKey, kf.MachineHash, identity, fingerprints, taskInfo, nil)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(envelope{Action: "verify-task", TaskInfo: taskInfo, Auth: a})
	if err != nil {
		return nil, fmt.Errorf("高光授权信封序列化失败: %w", err)
	}
	return json.RawMessage(raw), nil
}

// ProtectV3Secret and UnprotectV3Secret keep V3 bearer credentials behind the
// same current-user DPAPI boundary as the existing authorization credential.
func ProtectV3Secret(plaintext []byte) ([]byte, error)    { return protect(plaintext) }
func UnprotectV3Secret(ciphertext []byte) ([]byte, error) { return unprotect(ciphertext) }
