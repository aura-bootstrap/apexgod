package core

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
)

// params.go 双轨参数库。V2 保持 params:current/params:hist 与原补全/CAS 语义；
// V3 使用 params:v3:* 独立 current/history，所有操作都显式携带 track。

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

const paramsHistTTLSeconds = int64(180 * 86400)

// GetParams 按 track 读参数；未配置只返回本轨 NO_PARAMS/version=0，不跨轨回退。
func (s *Server) GetParams(ctx context.Context, track ConfigTrack) (*ParamsRow, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	row, found, err := s.store.getParams(ctx, track)
	if err != nil {
		return nil, err
	}
	if !found {
		msg := "系统尚未配置核心参数,请联系管理员"
		if track == ConfigTrackV3 {
			msg = "本配置轨道尚未配置参数,请先保存"
		}
		return nil, &codedError{code: CodeNoParams, msg: msg, track: track}
	}
	row, err = s.withHighlightDomain(ctx, row)
	if err != nil {
		return nil, err
	}
	return s.withGenerationDomain(ctx, row)
}

// GetV3SystemConfig 读取无版本系统配置；首次读取从旧用户 current 提取模型字段。
func (s *Server) GetV3SystemConfig(ctx context.Context) (json.RawMessage, error) {
	payload, found, err := s.store.getV3SystemConfig(ctx)
	if err != nil {
		return nil, err
	}
	if found {
		return payload, nil
	}
	current, currentFound, err := s.store.getParamsV3Legacy(ctx)
	if err != nil {
		return nil, err
	}
	var seed json.RawMessage
	if currentFound {
		root, err := decodeDynamicObject(current.Payload)
		if err != nil {
			return nil, err
		}
		systemServer := make(map[string]any, len(v3SystemConfigKeys))
		if server, ok := root["server"].(map[string]any); ok {
			for _, key := range v3SystemConfigKeys {
				if value, exists := server[key]; exists {
					systemServer[key] = value
				}
			}
		}
		seed, err = json.Marshal(map[string]any{
			"contract_version": root["contract_version"],
			"server":           systemServer,
		})
		if err != nil {
			return nil, err
		}
	}
	if len(seed) == 0 {
		seed = json.RawMessage(`{}`)
	}
	return completeV3SystemPayload(seed, nil)
}

// PutV3SystemConfig 全量覆盖系统配置，不消耗用户版本号，也不写用户历史。
func (s *Server) PutV3SystemConfig(ctx context.Context, payload json.RawMessage, actor string) error {
	trimmed := bytes.TrimSpace(payload)
	if !json.Valid(trimmed) || len(trimmed) == 0 || trimmed[0] != '{' {
		return cerr(CodeBadRequest, "payload 须为合法 JSON 对象")
	}
	current, err := s.GetV3SystemConfig(ctx)
	if err != nil {
		return err
	}
	completed, err := completeV3SystemPayload(trimmed, current)
	if err != nil {
		return cerr(CodeBadRequest, "系统配置补全/校验失败: "+err.Error())
	}
	if err := s.store.putV3SystemConfig(ctx, completed); err != nil {
		return err
	}
	auditPK, err := paramsAuditKey(ConfigTrackV3)
	if err != nil {
		return err
	}
	s.appendAuditLog(ctx, auditPK, auditEntry{
		Actor: actor, Action: "system_params_update", CardKey: auditPK,
		Detail: "scope=system",
	})
	return nil
}

func (s *Server) v3RowWithSystem(ctx context.Context, row *ParamsRow) (*ParamsRow, error) {
	systemPayload, err := s.GetV3SystemConfig(ctx)
	if err != nil {
		return nil, err
	}
	payload, err := overlayV3SystemConfig(row.Payload, systemPayload)
	if err != nil {
		return nil, err
	}
	return &ParamsRow{Version: row.Version, Payload: payload}, nil
}

// PutParams 补全、全量替换、版本自增、历史跟写与审计；baseVersion 比较统一 current。
// track 是视图选择器：V2 收统一形状,V3 收原 V3 形状并映射到 generation 域,共用一条历史。
func (s *Server) PutParams(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64, track ConfigTrack) (int64, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return 0, err
	}
	if track == ConfigTrackV3 {
		return s.putParamsV3View(ctx, payload, actor, baseVersion)
	}
	return s.putParams(ctx, payload, actor, baseVersion, "params_update", "", track)
}

func (s *Server) putParams(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64, action, detailExtra string, track ConfigTrack) (int64, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return 0, err
	}
	trimmed := bytes.TrimSpace(payload)
	if !json.Valid(trimmed) || len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, cerr(CodeBadRequest, "payload 须为合法 JSON 对象")
	}
	payload = append(json.RawMessage(nil), trimmed...)
	cur, found, err := s.store.getParams(ctx, track)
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
	var prev json.RawMessage
	if found {
		prev = cur.Payload
	}
	prev, err = s.seedHighlightDomain(ctx, prev)
	if err != nil {
		return 0, err
	}
	prev, err = s.seedGenerationDomain(ctx, prev)
	if err != nil {
		return 0, err
	}
	payload, err = completeParamsPayload(payload, prev)
	if err != nil {
		msg := "参数补全失败: "
		if track == ConfigTrackV3 {
			msg = "参数补全/校验失败: "
		}
		return 0, cerr(CodeBadRequest, msg+err.Error())
	}
	now := s.Now().Unix()
	ok, err := s.store.casParams(ctx, cur, version, payload, !found, track)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, cerr(CodeServerBusy, "参数库被并发更新,请重试")
	}
	if err := s.store.putParamsHist(ctx, version, payload, actor, now, track); err != nil {
		log.Printf("cardkey: 参数历史写入失败 track=%s version=%d: %v", track, version, err)
	}
	auditPK, err := paramsAuditKey(track)
	if err != nil {
		return 0, err
	}
	detail := "version=" + itoa(version) + detailExtra
	s.appendAuditLog(ctx, auditPK, auditEntry{
		Actor: actor, Action: action, CardKey: auditPK,
		Detail: detail,
	})
	return version, nil
}

// ParamsHistory 按本轨 current 直接 BatchGET 1..N，缺失历史跳过；无 current 返回空列表。
func (s *Server) ParamsHistory(ctx context.Context, track ConfigTrack) ([]ParamsHistoryEntry, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	return s.store.paramsHistory(ctx, track)
}

// ParamsHistoryDetail 单个历史版本详情(含 payload,管理端版本对比/回滚用)。
type ParamsHistoryDetail struct {
	ParamsHistoryEntry
	Payload json.RawMessage `json:"payload"`
}

// GetParamsHistoryDetail 读本轨历史；仅本轨 current 历史断口可由本轨 current 补记。
func (s *Server) GetParamsHistoryDetail(ctx context.Context, version int64, track ConfigTrack) (*ParamsHistoryDetail, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	if version < 1 {
		return nil, cerr(CodeBadRequest, "版本号 version 须 ≥1")
	}
	d, found, err := s.store.getParamsHistDetail(ctx, version, track)
	if err != nil {
		return nil, err
	}
	if !found {
		cur, cfound, gerr := s.store.getParams(ctx, track)
		if gerr != nil {
			return nil, gerr
		}
		if cfound && cur.Version == version {
			e := s.store.ensureCurrentParamsHist(ctx, cur, track)
			return &ParamsHistoryDetail{ParamsHistoryEntry: e, Payload: cur.Payload}, nil
		}
		return nil, cerr(CodeBadRequest, "历史版本 "+itoa(version)+" 不存在(或已过 180 天清理)")
	}
	return d, nil
}

// RollbackParams 只读本轨历史，并在本轨 current 上执行 CAS 产生新版本。
func (s *Server) RollbackParams(ctx context.Context, version int64, actor string, track ConfigTrack) (int64, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return 0, err
	}
	d, err := s.GetParamsHistoryDetail(ctx, version, track)
	if err != nil {
		return 0, err
	}
	// 断代前的旧快照带模型直连字段(device/scoring),显式提交会被白名单拒绝;
	// 回滚属隐式回填,先摘掉再提交,由 fillMissing 从当前线补回合法值。
	stored, err := decodeParamsObject(d.Payload)
	if err != nil {
		return 0, cerr(CodeBadRequest, "历史快照解析失败: "+err.Error())
	}
	pruneLegacyModelFields(stored)
	payload, err := json.Marshal(stored)
	if err != nil {
		return 0, err
	}
	cur, err := s.GetParams(ctx, track)
	if err != nil {
		return 0, err
	}
	return s.putParams(ctx, payload, actor, cur.Version, "params_rollback", " from_version="+itoa(version), track)
}
