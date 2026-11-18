package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// highlight 域并入传统 params payload：高光配置与导出时长策略和其余参数共用
// 一个 JSON、一条历史与一把乐观锁，版本管理由既有 params 路由统一承担。客户端
// CoreProfile.Highlight 早已声明同构的 analysis/scoring 子域。秘密材料永不进入 payload。
const highlightDomainKey = "highlight"

// highlightLegacyWireFields 是只读历史 wire 字段。HighlightConfig 仍保留它们,因为
// 历史快照解码走 DisallowUnknownFields、且 canonical SHA256 就是 json.Marshal(cfg);
// 删字段会让迁移前签发的执行引用全部失配。新配置一律不下发,构造域时显式跳过,
// 否则它们会落进 analysis。历史域的 scoring 读取分支保留在 highlightConfigFromDomain。
var highlightLegacyWireFields = map[string]bool{
	"provider": true, "base_url": true, "model": true,
	"timeout_sec": true, "vision_enabled": true,
}

var highlightRootFields = map[string]bool{
	"analysis_chain": true, "audio_feature_schema": true,
}

// highlightGroups 是存储域四个分组,与管理版高光页卡片一一对应(导出时长策略
// 独立为 export 子域,身份字段挂域根)。下发wire/哈希仍走扁平投影,见
// flattenHighlightForClient 与 HighlightConfig.MarshalJSON。
var highlightGroups = []string{"quality", "window", "stream", "local_audio"}

// highlightGroupOf 是键→分组唯一数据源,镜像管理版 _groupFieldKeys。
// 候选三元组 UI 不展示但协议保留(旧链/本地覆盖层仍读),归 window,
// 与 export.schema/default 同款「JSON 有、UI 无」。
var highlightGroupOf = map[string]string{
	"min_highlight_score": "quality", "min_completeness_score": "quality",
	"min_highlights_per_episode": "quality", "max_highlights_per_episode": "quality",
	"max_candidates_per_episode": "quality", "candidate_workers": "quality",
	"scoring_selection_disabled": "quality",
	"candidate_min_sec":          "window", "candidate_target_sec": "window", "candidate_max_sec": "window",
	"long_shot_step_sec": "window", "min_candidate_start_gap_sec": "window",
	"statement_pause_sec": "window", "max_context_expansion_sec": "window",
	"max_event_duration_sec": "window", "max_lead_sec": "window", "max_trail_sec": "window",
	"min_mean_word_probability": "window", "min_boundary_word_probability": "window",
	"duplicate_overlap_ratio": "window",
	"stream_window_sec":       "stream", "stream_step_sec": "stream", "stream_stable_rounds": "stream",
	"stream_timestamp_tolerance_sec": "stream", "stream_finalize_delay_sec": "stream",
	"vad_noise_floor_percentile": "local_audio", "vad_enter_offset_db": "local_audio",
	"vad_exit_offset_db": "local_audio", "vad_absolute_enter_dbfs": "local_audio",
	"vad_absolute_exit_dbfs": "local_audio", "vad_enter_frames": "local_audio",
	"vad_exit_frames": "local_audio", "vad_min_speech_duration_sec": "local_audio",
	"vad_merge_speech_gap_sec": "local_audio", "vad_pause_threshold_sec": "local_audio",
	"pitch_min_hz": "local_audio", "pitch_max_hz": "local_audio", "pitch_min_rms": "local_audio",
	"pitch_min_confidence": "local_audio", "pitch_max_zero_crossing_rate": "local_audio",
	"overlap_min_consecutive_frames": "local_audio", "overlap_min_confidence": "local_audio",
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

// HighlightParamsDomain 把扁平公开配置按管理版 UI 分组拆成嵌套子域，是 highlight
// 域的唯一构造入口。分组与 UI 卡片同构；下发侧再由 flattenHighlightForClient
// 反投影回扁平 analysis，引擎 wire 不变。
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
	groups := map[string]map[string]any{}
	for name, field := range flat {
		value, err := highlightDomainValue(field)
		if err != nil {
			return nil, err
		}
		switch {
		case highlightRootFields[name]:
			domain[name] = value
		case highlightLegacyWireFields[name]:
			continue
		default:
			group, ok := highlightGroupOf[name]
			if !ok {
				return nil, fmt.Errorf("highlight 公开字段无存储分组: %s", name)
			}
			if groups[group] == nil {
				groups[group] = map[string]any{}
			}
			groups[group][name] = value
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
	for _, group := range highlightGroups {
		if fields := groups[group]; fields != nil {
			domain[group] = fields
		}
	}
	domain["export"] = export
	return domain, nil
}

// flattenHighlightForClient 把嵌套存储域反投影成客户端 CoreProfile 认识的扁平
// analysis 子域（参数包动态透传，引擎按 highlight.analysis 整取）。已是扁平形态
// （锁定线冻结快照/历史 payload）原样透传，逐字节不变。
func flattenHighlightForClient(out map[string]any) {
	domain := objectAt(out, highlightDomainKey)
	if domain == nil {
		return
	}
	if _, flat := domain["analysis"]; flat {
		return
	}
	analysis := map[string]any{}
	for _, group := range highlightGroups {
		fields := objectAt(domain, group)
		if fields == nil {
			continue
		}
		for name, value := range fields {
			analysis[name] = value
		}
		delete(domain, group)
	}
	if len(analysis) > 0 {
		domain["analysis"] = analysis
	}
}

// normalizeHighlightStructure 把旧扁平 analysis 子域就地升级为嵌套分组，供保存
// 补全前对已存当前线与显式提交（回滚/旧 UI）统一形态，升级后 fillMissing 才能按
// 键级合并、显式提交恒胜已存值。入参须为本次新解出的 map，不得是共享只读源。
func normalizeHighlightStructure(domain map[string]any) error {
	raw, present := domain["analysis"]
	if !present || raw == nil {
		return nil
	}
	fields, ok := raw.(map[string]any)
	if !ok {
		return fmt.Errorf("highlight.analysis 须为 JSON 对象")
	}
	for name, value := range fields {
		if highlightLegacyWireFields[name] {
			return fmt.Errorf("highlight.analysis 含已下线的模型直连字段: %s", name)
		}
		group, ok := highlightGroupOf[name]
		if !ok {
			return fmt.Errorf("highlight.analysis 含未知字段: %s", name)
		}
		if existing, has := domain[group]; has {
			if _, isMap := existing.(map[string]any); !isMap {
				return fmt.Errorf("highlight.%s 须为 JSON 对象", group)
			}
		}
		groupFields, _ := domain[group].(map[string]any)
		if groupFields == nil {
			groupFields = map[string]any{}
			domain[group] = groupFields
		}
		if _, dup := groupFields[name]; dup {
			return fmt.Errorf("highlight 域字段重复: %s", name)
		}
		groupFields[name] = value
	}
	delete(domain, "analysis")
	return nil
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
// 嵌套分组（当前存储形态）与扁平 analysis/scoring（历史版本）双形态可读。
func highlightConfigFromDomain(domain map[string]any) (HighlightConfig, error) {
	flat := map[string]any{}
	sources := append([]string{"analysis", "scoring"}, highlightGroups...)
	for _, name := range sources {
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

// completeHighlightDomain 校验补全后的 highlight 域。模型直连字段已不下发:域根出现
// scoring 即拒,analysis 里夹带五个历史 wire 字段名同样拒(否则会绕过域根白名单)。
// 历史快照只经 highlightConfigFromDomain 读,不走本函数。
func completeHighlightDomain(payload map[string]any) error {
	domain, present, err := highlightDomainOf(payload)
	if err != nil || !present {
		return err
	}
	// 域根只允许身份字段、四个分组子域与 export：未知键(尤其 api_key 一类秘密材料)
	// 不得随 params 透传入库。扁平 analysis 须先经 normalizeHighlightStructure 升级。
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
	for _, group := range highlightGroups {
		if fields, ok := domain[group].(map[string]any); ok {
			for name := range fields {
				if highlightLegacyWireFields[name] {
					return fmt.Errorf("highlight.%s 含已下线的模型直连字段: %s", group, name)
				}
			}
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
		if analysis, ok := domain["analysis"].(map[string]any); ok {
			for name := range highlightLegacyWireFields {
				delete(analysis, name)
			}
		}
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
