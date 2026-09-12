package core

import (
	"bytes"
	"context"
	"encoding/json"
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
	// 每次生成新版本前剔除已下线配置键:历史版本里的残留不得借回滚/客户端回显永续透传
	payload = pruneRetiredParamKeys(payload)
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

// retiredParamKeys 已下线配置键(点路径):每次写新版本前从 payload 剔除。
// 删配置字段时在此登记(b0d6403 下线曲线调色/色彩平衡两开关)。
var retiredParamKeys = [][]string{
	{"params", "curves_enable"},
	{"params", "colorbalance_enable"},
}

// pruneRetiredParamKeys 剔除已下线键;无残留时原样返回(保持字节不变),解析失败也
// 原样返回(合法性由调用方 json.Valid 把关)。
func pruneRetiredParamKeys(payload json.RawMessage) json.RawMessage {
	var doc map[string]any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return payload
	}
	pruned := false
	for _, path := range retiredParamKeys {
		m := doc
		for _, k := range path[:len(path)-1] {
			next, ok := m[k].(map[string]any)
			if !ok {
				m = nil
				break
			}
			m = next
		}
		if m == nil {
			continue
		}
		if _, ok := m[path[len(path)-1]]; ok {
			delete(m, path[len(path)-1])
			pruned = true
		}
	}
	if !pruned {
		return payload
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return payload
	}
	return out
}
