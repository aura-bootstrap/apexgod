package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
)

// params.go 参数库:params:current 单例(String),version 自增 + payload 明文 JSON(仅服务端可见)。
// 历史:每次成功写入落一条 params:hist:<version>(String + meta,TTL 180 天),
// 供管理端「版本管理」列表与回滚(回滚=取历史 payload 走正常乐观锁写,产生新版本+审计)。

// ParamsRow 参数库行。
type ParamsRow struct {
	Version int64           `json:"version"`
	Payload json.RawMessage `json:"payload"`
}

// ParamsHistoryEntry 参数历史索引条目(不含 payload,列表下发用)。
type ParamsHistoryEntry struct {
	Version int64  `json:"version"`
	SavedAt int64  `json:"saved_at"`
	Actor   string `json:"actor"`
}

const paramsHistTTLSeconds = int64(180 * 86400) // 历史行 180 天后由 TTL 回收

// GetParams 读参数库;未配置返回 CodeNoParams(提示管理员先配参数,任务 4.4)。
func (s *Server) GetParams(ctx context.Context) (*ParamsRow, error) {
	row, found, err := s.store.getParams(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, cerr(CodeNoParams, "系统尚未配置核心参数,请联系管理员")
	}
	return row, nil
}

// PutParams 全量替换 + 版本自增 + 审计。
// 乐观锁:行已存在时 baseVersion 必须等于当前版本,否则 CONFLICT(不写,提示刷新后重试);
// 首建行(baseVersion=0 且行不存在)走整值 CAS(oldExists=false)。
// base_version=0 无豁免——管理端加载失败路径曾经以 0 静默覆盖既有参数库(审计发现 #6)。
func (s *Server) PutParams(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64) (int64, error) {
	return s.putParams(ctx, payload, actor, baseVersion, "params_update", "")
}

func (s *Server) putParams(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64, action, detailExtra string) (int64, error) {
	trimmed := bytes.TrimSpace(payload)
	if !json.Valid(trimmed) || len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, cerr(CodeBadRequest, "payload 须为合法 JSON 对象")
	}
	if err := validateParamsSchema(trimmed); err != nil {
		return 0, cerr(CodeBadRequest, "payload 不符合当前配置 Schema: "+err.Error())
	}
	payload = append(json.RawMessage(nil), trimmed...)
	cur, found, err := s.store.getParams(ctx)
	if err != nil {
		return 0, err
	}
	version := int64(1)
	if found {
		if baseVersion != cur.Version {
			return 0, cerr(CodeConflict, "参数已被他人修改(当前版本 "+itoa(cur.Version)+"),请刷新后重试")
		}
		version = cur.Version + 1
	}
	now := s.Now().Unix()
	ok, err := s.store.casParams(ctx, cur, version, payload, !found)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, cerr(CodeServerBusy, "参数库被并发更新,请重试")
	}
	// 历史与审计随后落(D1=A:当前态 CAS 已成,附件失败仅记日志)
	if err := s.store.putParamsHist(ctx, version, payload, actor, now); err != nil {
		log.Printf("cardkey: 参数历史写入失败 version=%d: %v", version, err)
	}
	s.appendAuditLog(ctx, "__params__", auditEntry{
		Actor: actor, Action: action, CardKey: "__params__",
		Detail: "version=" + itoa(version) + detailExtra,
	})
	return version, nil
}

// ParamsHistory 历史版本列表(新→旧;不含 payload)。
func (s *Server) ParamsHistory(ctx context.Context) ([]ParamsHistoryEntry, error) {
	return s.store.paramsHistory(ctx)
}

// ParamsHistoryDetail 单个历史版本详情(含 payload,管理端版本对比/回滚用)。
type ParamsHistoryDetail struct {
	ParamsHistoryEntry
	Payload json.RawMessage `json:"payload"`
}

// GetParamsHistoryDetail 按版本只读取一条历史(无副作用);不存在或已过 180 天返回 CodeBadRequest。
func (s *Server) GetParamsHistoryDetail(ctx context.Context, version int64) (*ParamsHistoryDetail, error) {
	if version < 1 {
		return nil, cerr(CodeBadRequest, "版本号 version 须 ≥1")
	}
	d, found, err := s.store.getParamsHistDetail(ctx, version)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, cerr(CodeBadRequest, "历史版本 "+itoa(version)+" 不存在(或已过 180 天清理)")
	}
	return d, nil
}

// RollbackParams 回滚到历史版本:取历史 payload 走正常乐观锁写(基线=当前版本),
// 产生新版本 + 新历史行 + 审计 params_rollback(from_version=N)。历史不存在即拒。
func (s *Server) RollbackParams(ctx context.Context, version int64, actor string) (int64, error) {
	d, err := s.GetParamsHistoryDetail(ctx, version)
	if err != nil {
		return 0, err
	}
	cur, err := s.GetParams(ctx)
	if err != nil {
		return 0, err
	}
	return s.putParams(ctx, d.Payload, actor, cur.Version, "params_rollback", " from_version="+itoa(version))
}

var paramsDomains = map[string]struct{}{
	"master": {}, "clip": {}, "dedup": {}, "overlay": {},
	"encoding": {}, "spec": {}, "concurrency": {},
}

var paramsRangeShape = map[string]any{"min": nil, "max": nil}
var paramsShape = map[string]any{
	"master": map[string]any{"assembly": map[string]any{"target_duration_sec": nil, "minimum_overlap_sec": nil}, "overlap_detection": map[string]any{"window_sec": nil, "sample_fps": nil, "hash_size": nil, "max_hamming_distance": nil}},
	"clip":   map[string]any{"cropping": map[string]any{"mode": nil, "window_duration_sec": paramsRangeShape, "max_head_trim_sec": nil, "shuffle_segment_count": paramsRangeShape}},
	"dedup": map[string]any{
		"geometry_transform":  map[string]any{"pixel_shift_px": paramsRangeShape, "scale_jitter_ratio": nil, "rotation_max_degrees": nil, "rotation_probability": nil},
		"temporal_processing": map[string]any{"frame_rate_candidates_fps": nil, "interpolation_probability": nil, "interpolation_mode": nil},
		"color_adjustment":    map[string]any{"eq_jitter_ratio": nil, "hue_max_degrees": nil, "hue_probability": nil, "temperature_probability": nil, "temperature_kelvin": paramsRangeShape, "temperature_mix_ratio": paramsRangeShape},
		"noise_disturbance":   map[string]any{"probability": nil, "strength": paramsRangeShape, "temporal_bucket_frames": paramsRangeShape, "low_frequency_share": paramsRangeShape, "hot_pixel_density": paramsRangeShape},
		"audio_adjustment":    map[string]any{"tempo_jitter_ratio": nil, "gain_db": paramsRangeShape}, "encoding_variation": map[string]any{"crf_candidates": nil},
		"curves_and_vibrance": map[string]any{"shadows_y": paramsRangeShape, "midtones_y": paramsRangeShape, "highlights_y": paramsRangeShape, "vibrance": paramsRangeShape},
		"color_balance":       map[string]any{"strength": paramsRangeShape}, "container_duration": map[string]any{"declared_duration_sec": paramsRangeShape},
	},
	"overlay": map[string]any{
		"top_band": map[string]any{"enabled": nil, "automatic_height": nil, "height_px": paramsRangeShape, "opacity": paramsRangeShape, "colors": nil}, "bottom_band": map[string]any{"enabled": nil, "automatic_height": nil, "height_px": paramsRangeShape, "opacity": paramsRangeShape, "colors": nil},
		"title":          map[string]any{"top_enabled": nil, "bottom_enabled": nil, "font_size_px": paramsRangeShape, "font_file": nil, "font_bold": nil, "font_stroke_px": paramsRangeShape, "font_colors": nil, "scroll_speed_px_per_sec": paramsRangeShape, "texts": nil},
		"scrolling_text": map[string]any{"top_enabled": nil, "bottom_enabled": nil, "font_size_px": paramsRangeShape, "font_file": nil, "font_bold": nil, "font_stroke_px": paramsRangeShape, "font_colors": nil, "speed_px_per_sec": paramsRangeShape, "texts": nil},
	},
	"encoding":    map[string]any{"automatic_encoding": map[string]any{"enabled": nil}, "encoder": map[string]any{"codec": nil, "preset": nil, "timeout_sec": nil}, "gpu_color_pipeline": map[string]any{"enabled": nil}},
	"spec":        map[string]any{"output_spec": map[string]any{"video_target_bitrate": nil, "video_max_bitrate": nil, "video_buffer_size": nil, "audio_bitrate": nil, "audio_sample_rate_hz": nil, "minimum_file_size_mb": nil}},
	"concurrency": map[string]any{"automatic_concurrency": map[string]any{"enabled": nil}, "task_scheduling": map[string]any{"worker_count": nil, "versions_per_task": nil}, "ffmpeg_threads": map[string]any{"decoder_threads": nil, "filter_threads": nil, "complex_filter_threads": nil, "encoder_threads": nil}},
}

func validateParamsShape(raw json.RawMessage, shape map[string]any, path string) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return fmt.Errorf("%s 须为对象", path)
	}
	if len(object) != len(shape) {
		return fmt.Errorf("%s 字段不完整或包含旧字段", path)
	}
	for key, child := range shape {
		value, ok := object[key]
		if !ok {
			return fmt.Errorf("缺少配置字段 %s.%s", path, key)
		}
		if childShape, ok := child.(map[string]any); ok {
			if err := validateParamsShape(value, childShape, path+"."+key); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateParamsSchema(payload json.RawMessage) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(payload, &doc); err != nil {
		return err
	}
	if len(doc) != len(paramsDomains) {
		return fmt.Errorf("顶层必须且只能包含 master/clip/dedup/overlay/encoding/spec/concurrency")
	}
	for key, shape := range paramsShape {
		raw, ok := doc[key]
		if !ok {
			return fmt.Errorf("缺少配置域 %s", key)
		}
		if err := validateParamsShape(raw, shape.(map[string]any), key); err != nil {
			return err
		}
	}
	return nil
}
