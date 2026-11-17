package core

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
)

// params.go 统一参数库。track 是视图选择器(generation/V3 下线后仅 v2),所有操作都显式携带 track。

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
		return nil, &codedError{code: CodeNoParams, msg: "系统尚未配置核心参数,请联系管理员", track: track}
	}
	return row, nil
}

// PutParams 补全、全量替换、版本自增、历史跟写与审计；baseVersion 比较统一 current。
func (s *Server) PutParams(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64, track ConfigTrack) (int64, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return 0, err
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
	payload, err = completeParamsPayload(payload, prev)
	if err != nil {
		return 0, cerr(CodeBadRequest, "参数补全失败: "+err.Error())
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
