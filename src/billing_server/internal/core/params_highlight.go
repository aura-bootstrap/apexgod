package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// highlight 域并入传统 params payload：高光配置与导出时长策略和其余参数共用
// 一个 JSON、一条历史与一把乐观锁，版本管理由既有 params 路由统一承担。
// 存储域、下发 wire、客户端本地 JSON 同构:quality/window/stream/local_audio
// 嵌套分组直读直写,不做扁平化投影。秘密材料永不进入 payload。
const highlightDomainKey = "highlight"

var highlightRootFields = map[string]bool{
	"analysis_chain": true, "audio_feature_schema": true,
}

// highlightGroups 是存储域四个分组,与管理版高光页卡片一一对应(导出时长策略
// 独立为 export 子域,身份字段挂域根)。
var highlightGroups = []string{"quality", "window", "stream", "local_audio"}

func highlightDomainValue(raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// HighlightParamsDomain 是 highlight 域的唯一构造入口:公开配置本身即嵌套分组,
// 序列化后补 export 子域即为存储域,与下发 wire 完全同形。
func HighlightParamsDomain(cfg HighlightConfig, policy HighlightExportPolicy) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	domain, err := highlightDomainValue(raw)
	if err != nil {
		return nil, err
	}
	exportRaw, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	export, err := highlightDomainValue(exportRaw)
	if err != nil {
		return nil, err
	}
	domain.(map[string]any)["export"] = export
	return domain.(map[string]any), nil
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

// highlightConfigFromDomain 从嵌套存储域严格解码公开配置；export 与本机 local 不参与。
func highlightConfigFromDomain(domain map[string]any) (HighlightConfig, error) {
	public := map[string]any{}
	for name, value := range domain {
		if name == "export" {
			continue
		}
		public[name] = value
	}
	raw, err := json.Marshal(public)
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

// normalizeHighlightIdentity 把分析链身份收敛到内置原生流式档：界面不再提供链选择，
// 已存批处理档在保存时统一改写。空串与未知链(含已下线的旧链名)保持原样，仍由
// DecodeHighlightConfig 拒绝，迫使旧配置走显式修订而不是被静默迁移。
func normalizeHighlightIdentity(payload, domain map[string]any) map[string]any {
	chain, _ := domain["analysis_chain"].(string)
	if chain != HighlightAnalysisChainAudioTextV1 && chain != HighlightAnalysisChainAudioTextStreamV1 {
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

// completeHighlightDomain 校验补全后的 highlight 域。域根白名单拒绝一切未知键
// (尤其 api_key 一类秘密材料),分组内未知字段由严格解码拒绝。
func completeHighlightDomain(payload map[string]any) error {
	domain, present, err := highlightDomainOf(payload)
	if err != nil || !present {
		return err
	}
	// 域根只允许身份字段、四个分组子域与 export。
	for name := range domain {
		if highlightRootFields[name] || name == "export" {
			continue
		}
		known := false
		for _, group := range highlightGroups {
			if name == group {
				known = true
				break
			}
		}
		if !known {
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
	return nil
}

// pruneLegacyModelFields 从已存 payload 摘掉模型直连字段。断代删除前的历史当前线仍带
// highlight.scoring 与 stem_separation.device,而 fillMissing 会把已存值补进每一次新提交,
// 不先摘掉就会让白名单拒绝所有写入。摘掉后补全结果里仍出现这些键,只可能来自显式提交,
// 由 completeHighlightDomain 与 rejectStemSeparationDevice 拒绝。
// 入参是 decodeParamsObject 新解出的 map,不是共享只读源,可就地改写。
func pruneLegacyModelFields(stored map[string]any) {
	if domain, ok := stored[highlightDomainKey].(map[string]any); ok {
		delete(domain, "scoring")
	}
	if stem := objectAt(objectAt(objectAt(stored, "dedup"), "audio_timbre"), "stem_separation"); stem != nil {
		delete(stem, "device")
	}
}

// rejectStemSeparationDevice 拒绝显式提交音色分离设备:设备改由中心 BindingView.Device 承载。
func rejectStemSeparationDevice(payload map[string]any) error {
	stem := objectAt(objectAt(objectAt(payload, "dedup"), "audio_timbre"), "stem_separation")
	if _, present := stem["device"]; present {
		return fmt.Errorf("dedup.audio_timbre.stem_separation.device 已下线:分离设备由模型中心绑定决定")
	}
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
// 返回 nil 表示该版本还没有 highlight 域(参数库未配置)，调用方失败关闭。
func (s *Server) highlightParamsSnapshot(ctx context.Context, version int64) (*highlightParamsSnapshot, error) {
	var payload json.RawMessage
	snapshot := highlightParamsSnapshot{}
	if version == 0 {
		row, found, err := s.store.getParams(ctx)
		if err != nil || !found {
			return nil, err
		}
		payload, snapshot.version = row.Payload, row.Version
	} else {
		detail, err := s.GetParamsHistoryDetail(ctx, version)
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
