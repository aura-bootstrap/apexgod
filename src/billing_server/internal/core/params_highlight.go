package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// highlight 域并入传统轨道(v2) params payload：高光配置与导出时长策略和其余参数共用
// 一个 JSON、一条历史与一把乐观锁，版本管理由既有 params 路由统一承担。客户端
// CoreProfile.Highlight 早已声明同构的 analysis/scoring 子域。秘密材料仍只走
// highlight-secret，永不进入 payload。
const highlightDomainKey = "highlight"

// highlightScoringFields 归 scoring 子域；链标识挂域根；其余公开字段归 analysis。
var highlightScoringFields = map[string]bool{
	"provider": true, "base_url": true, "model": true,
	"timeout_sec": true, "vision_enabled": true,
}

var highlightRootFields = map[string]bool{
	"analysis_chain": true, "audio_feature_schema": true,
}

func highlightDomainValue(raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// HighlightParamsDomain 把扁平公开配置拆成 analysis/scoring 子域，是 highlight 域的唯一构造入口。
func HighlightParamsDomain(cfg HighlightConfig, policy HighlightExportPolicy) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var flat map[string]json.RawMessage
	if err := json.Unmarshal(raw, &flat); err != nil {
		return nil, err
	}
	domain := map[string]any{}
	analysis := map[string]any{}
	scoring := map[string]any{}
	for name, field := range flat {
		value, err := highlightDomainValue(field)
		if err != nil {
			return nil, err
		}
		switch {
		case highlightRootFields[name]:
			domain[name] = value
		case highlightScoringFields[name]:
			scoring[name] = value
		default:
			analysis[name] = value
		}
	}
	exportRaw, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	export, err := highlightDomainValue(exportRaw)
	if err != nil {
		return nil, err
	}
	domain["analysis"] = analysis
	domain["scoring"] = scoring
	domain["export"] = export
	return domain, nil
}

// highlightDomainOf 取出 payload 的 highlight 域；缺失返回 false(迁移前的旧快照合法)。
func highlightDomainOf(payload map[string]any) (map[string]any, bool, error) {
	raw, present := payload[highlightDomainKey]
	if !present || raw == nil {
		return nil, false, nil
	}
	domain, ok := raw.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("highlight 须为 JSON 对象")
	}
	return domain, true, nil
}

// highlightConfigFromDomain 还原扁平公开配置并严格解码校验；export 与本机 local 不参与。
func highlightConfigFromDomain(domain map[string]any) (HighlightConfig, error) {
	flat := map[string]any{}
	for _, name := range []string{"analysis", "scoring"} {
		raw, present := domain[name]
		if !present || raw == nil {
			continue
		}
		fields, ok := raw.(map[string]any)
		if !ok {
			return HighlightConfig{}, fmt.Errorf("highlight.%s 须为 JSON 对象", name)
		}
		for key, value := range fields {
			if _, dup := flat[key]; dup {
				return HighlightConfig{}, fmt.Errorf("highlight 域字段重复: %s", key)
			}
			flat[key] = value
		}
	}
	for name := range highlightRootFields {
		if value, present := domain[name]; present {
			flat[name] = value
		}
	}
	raw, err := json.Marshal(flat)
	if err != nil {
		return HighlightConfig{}, err
	}
	return DecodeHighlightConfig(raw)
}

// highlightExportFromDomain 读取域内导出时长策略。
func highlightExportFromDomain(domain map[string]any) (HighlightExportPolicy, bool, error) {
	raw, present := domain["export"]
	if !present || raw == nil {
		return HighlightExportPolicy{}, false, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return HighlightExportPolicy{}, false, err
	}
	policy, err := decodeHighlightExportPolicy(encoded)
	if err != nil {
		return HighlightExportPolicy{}, false, err
	}
	return policy, true, nil
}

// highlightBaseURL 取 scoring 子域的服务地址；缺键返回 false(null 视为未填)。
func highlightBaseURL(domain map[string]any) (string, bool) {
	scoring, ok := domain["scoring"].(map[string]any)
	if !ok {
		return "", false
	}
	raw, present := scoring["base_url"]
	if !present || raw == nil {
		return "", false
	}
	text, _ := raw.(string)
	return text, true
}

// highlightEndpointBaseline 是补全前的服务地址基线。fillMissing 按引用下钻改写子域，
// 补全后再读就会把默认表补出的地址误判成显式提交值，故必须在补全前取快照。
type highlightEndpointBaseline struct {
	submitted string
	edited    bool
	stored    string
}

func newHighlightEndpointBaseline(cur, prev map[string]any) (highlightEndpointBaseline, error) {
	submittedDomain, _, err := highlightDomainOf(cur)
	if err != nil {
		return highlightEndpointBaseline{}, err
	}
	previousDomain, _, err := highlightDomainOf(prev)
	if err != nil {
		return highlightEndpointBaseline{}, err
	}
	text, present := highlightBaseURL(submittedDomain)
	stored, _ := highlightBaseURL(previousDomain)
	return highlightEndpointBaseline{submitted: text, edited: present, stored: stored}, nil
}

// normalizeHighlightIdentity 把分析链身份收敛到内置原生流式档：界面不再提供链选择，
// 已存批处理档在保存时统一改写。legacy 与空串保持原样，仍由 DecodeHighlightConfig 拒绝，
// 迫使旧 Contact Sheet 配置走显式修订而不是被静默迁移。
func normalizeHighlightIdentity(payload, domain map[string]any) map[string]any {
	chain, _ := domain["analysis_chain"].(string)
	if chain == "" || chain == HighlightAnalysisChainLegacyContactSheetV1 {
		return domain
	}
	schema, _ := domain["audio_feature_schema"].(string)
	if chain == HighlightAnalysisChainAudioTextStreamV1 && schema == HighlightAudioFeatureSchemaV1 {
		return domain
	}
	// 域可能是默认表/已存 payload 的引用副本,写回前先复制,避免污染只读源。
	next := make(map[string]any, len(domain)+2)
	for key, value := range domain {
		next[key] = value
	}
	next["analysis_chain"] = HighlightAnalysisChainAudioTextStreamV1
	next["audio_feature_schema"] = HighlightAudioFeatureSchemaV1
	payload[highlightDomainKey] = next
	return next
}

// completeHighlightDomain 校验补全后的 highlight 域，并冻结 Provider 服务地址：
// 显式提交只允许沿用已存地址(无已存值时为 Provider 规范地址)，缺省则补规范地址。
func completeHighlightDomain(payload map[string]any, baseline highlightEndpointBaseline) error {
	domain, present, err := highlightDomainOf(payload)
	if err != nil || !present {
		return err
	}
	// 域根只允许身份字段与三个子域：未知键(尤其 api_key 一类秘密材料)不得随 params 透传入库。
	for name := range domain {
		if !highlightRootFields[name] && name != "analysis" && name != "scoring" && name != "export" {
			return fmt.Errorf("highlight 域含未知字段: %s", name)
		}
	}
	domain = normalizeHighlightIdentity(payload, domain)
	cfg, err := highlightConfigFromDomain(domain)
	if err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if _, present, err := highlightExportFromDomain(domain); err != nil {
		return err
	} else if !present {
		return fmt.Errorf("highlight.export 必填:导出时长策略须显式给出")
	}
	endpoint := highlightProviderBaseURL(cfg.Provider)
	if baseline.stored != "" {
		endpoint = baseline.stored
	}
	if baseline.edited && baseline.submitted != endpoint {
		return fmt.Errorf("base_url 当前版本仅保留历史地址或新配置的 Provider 规范地址，不允许编辑")
	}
	scoring, _ := domain["scoring"].(map[string]any)
	if text, _ := scoring["base_url"].(string); text == endpoint {
		return nil
	}
	// 域与子域可能是默认表/已存 payload 的引用副本,写回前先复制,避免污染只读源。
	nextScoring := make(map[string]any, len(scoring)+1)
	for key, value := range scoring {
		nextScoring[key] = value
	}
	nextScoring["base_url"] = endpoint
	nextDomain := make(map[string]any, len(domain)+1)
	for key, value := range domain {
		nextDomain[key] = value
	}
	nextDomain["scoring"] = nextScoring
	payload[highlightDomainKey] = nextDomain
	return nil
}

// highlightParamsSnapshot 是传统轨道某个版本里的高光域。
type highlightParamsSnapshot struct {
	domain  map[string]any
	version int64
	savedAt int64
	actor   string
}

// highlightParamsSnapshot 取 version 对应 payload 的 highlight 域；version=0 表示当前。
// 返回 nil 表示该版本还没有 highlight 域(参数库未配置或尚未迁移)，调用方回落旧独立键。
func (s *Server) highlightParamsSnapshot(ctx context.Context, version int64) (*highlightParamsSnapshot, error) {
	var payload json.RawMessage
	snapshot := highlightParamsSnapshot{}
	if version == 0 {
		row, found, err := s.store.getParams(ctx, ConfigTrackV2)
		if err != nil || !found {
			return nil, err
		}
		payload, snapshot.version = row.Payload, row.Version
	} else {
		detail, err := s.GetParamsHistoryDetail(ctx, version, ConfigTrackV2)
		if err != nil {
			var coded *codedError
			if errors.As(err, &coded) && coded.code == CodeBadRequest {
				return nil, nil
			}
			return nil, err
		}
		payload = detail.Payload
		snapshot.version, snapshot.savedAt, snapshot.actor = detail.Version, detail.SavedAt, detail.Actor
	}
	root, err := decodeParamsObject(payload)
	if err != nil {
		return nil, cerr(HighlightConfigChanged, "传统参数 payload 无效")
	}
	domain, present, err := highlightDomainOf(root)
	if err != nil {
		return nil, cerr(HighlightConfigChanged, err.Error())
	}
	if !present {
		return nil, nil
	}
	snapshot.domain = domain
	return &snapshot, nil
}

// withHighlightDomain 给尚未迁移的当前 payload 只读投影旧独立键的高光配置与导出策略，
// 使管理端与客户端在首次统一保存前就看到线上实际档位，而不是内置默认值。
func (s *Server) withHighlightDomain(ctx context.Context, row *ParamsRow) (*ParamsRow, error) {
	root, err := decodeParamsObject(row.Payload)
	if err != nil {
		return nil, cerr(CodeBadRequest, "参数 payload 无效")
	}
	if _, present, err := highlightDomainOf(root); err != nil || present {
		if err != nil {
			return nil, cerr(CodeBadRequest, err.Error())
		}
		return row, nil
	}
	domain, found, err := s.legacyHighlightDomain(ctx)
	if err != nil || !found {
		return nil, err
	}
	root[highlightDomainKey] = domain
	payload, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	return &ParamsRow{Version: row.Version, Payload: payload}, nil
}

// legacyHighlightDomain 读旧独立键的当前高光配置与导出策略，组成等价 highlight 域。
func (s *Server) legacyHighlightDomain(ctx context.Context) (map[string]any, bool, error) {
	current, found, err := s.store.getHighlightCurrent(ctx)
	if err != nil || !found {
		return nil, false, err
	}
	stored, found, err := s.store.getHighlightVersion(ctx, current.Version)
	if err != nil || !found {
		return nil, false, err
	}
	cfg, err := decodeStoredHighlightConfig(stored.Config, stored.SHA256)
	if err != nil {
		return nil, false, cerr(HighlightConfigChanged, "高光配置内容无效")
	}
	policy := DraftHighlightExportPolicy()
	version, err := s.legacyHighlightExportPolicy(ctx, 0)
	if err != nil {
		var coded *codedError
		if !errors.As(err, &coded) || coded.code != HighlightExportPolicyMissing {
			return nil, false, err
		}
	} else {
		policy = version.Policy
	}
	domain, err := HighlightParamsDomain(cfg, policy)
	if err != nil {
		return nil, false, err
	}
	return domain, true, nil
}

// seedHighlightDomain 一次性迁移：已存 payload 还没有 highlight 域时，把旧独立键的当前档位
// 当作补全基线，使首次统一保存沿用线上高光配置而不是内置默认值。旧键此后只读不写。
func (s *Server) seedHighlightDomain(ctx context.Context, previous json.RawMessage) (json.RawMessage, error) {
	prev, err := decodeParamsObject(previous)
	if err != nil {
		return nil, err
	}
	if _, present, err := highlightDomainOf(prev); err != nil || present {
		return previous, err
	}
	domain, found, err := s.legacyHighlightDomain(ctx)
	if err != nil || !found {
		return previous, err
	}
	if prev == nil {
		prev = map[string]any{}
	}
	prev[highlightDomainKey] = domain
	return json.Marshal(prev)
}