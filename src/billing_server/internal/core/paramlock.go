package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
)

// paramlock.go 配置版本锁定:把当前参数 payload 冻结成「锁定线」,按客户端上报版本路由下发。
//
// 背景:配置 schema 演进会删旧键(色带拆双侧删掉 bar_alpha/bar_height/bar_width),而 params 节
// 在客户端是服务端托管、整体接管且无零值兜底 → 老客户端读到零值,色带静默消失。锁定线让老客户端
// 继续拿它发布时那套 schema,新客户端拿最新线,两边互不干扰。
//
// 路由(闭区间上界):客户端版本 V 命中 max_client_version >= V 中阈值最小的锁定线;
// 一条都不命中 → 当前线(未锁定即最新)。不上报版本的老客户端一律按 0.0.0 → 命中最早的锁定线。
//
// 锁定线是只读快照:可看、可拷贝,不能改、不能回滚——改它等于把新 schema 写回给老客户端,
// 正是本机制要防的事。要变更就删掉重锁一条。

// ParamLockEntry 锁定线索引条目(不含 payload,列表与路由用)。
type ParamLockEntry struct {
	ID               int64  `json:"id"`
	MaxClientVersion string `json:"max_client_version"` // 闭区间上界:客户端版本 <= 此值命中本线
	Version          int64  `json:"version"`            // 快照来源的参数版本号
	CreatedAt        int64  `json:"created_at"`
	Actor            string `json:"actor"`
}

// ParamLockDetail 单条锁定线详情(含 payload;管理端只读查看/拷贝用)。
type ParamLockDetail struct {
	ParamLockEntry
	Payload json.RawMessage `json:"payload"`
}

// unknownClientVersion 客户端未上报版本时的统一取值:比任何真实版本都小 → 命中最早的锁定线。
const unknownClientVersion = "0.0.0"

// compareVersion 比较点分版本号:逐段按整数比,段数不等以 0 补齐(缺段与空段都算 0);
// 某段两侧不都是纯数字时退回字符串比较(容忍 "2.12.16-beta" 这类尾缀)。返回 -1/0/1。
func compareVersion(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	seg := func(parts []string, i int) (int, bool) {
		if i >= len(parts) || parts[i] == "" {
			return 0, true // 缺段/空段按 0,使 "1.2" == "1.2.0"
		}
		v, err := strconv.Atoi(parts[i])
		return v, err == nil
	}
	for i := 0; i < n; i++ {
		ai, aNum := seg(as, i)
		bi, bNum := seg(bs, i)
		if aNum && bNum {
			switch {
			case ai < bi:
				return -1
			case ai > bi:
				return 1
			}
			continue
		}
		var av, bv string
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if c := strings.Compare(av, bv); c != 0 {
			return c
		}
	}
	return 0
}

// clientVersionFrom 取 task_info.ver;缺失/空/非字符串一律按 0.0.0(存量老客户端不上报版本)。
func clientVersionFrom(ti map[string]any) string {
	if v, ok := ti["ver"].(string); ok {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return unknownClientVersion
}

// normalizeClientVersion 校验并规范化管理员填写的阈值:点分非负整数,最多 4 段。
// 规范化去掉前导零与空白("2.012.3 " → "2.12.3"),保证同阈值不因写法不同而绕过唯一性检查。
func normalizeClientVersion(v string) (string, error) {
	s := strings.TrimSpace(v)
	if s == "" {
		return "", fmt.Errorf("客户端版本阈值必填")
	}
	segs := strings.Split(s, ".")
	if len(segs) > 4 {
		return "", fmt.Errorf("客户端版本阈值最多 4 段")
	}
	out := make([]string, 0, len(segs))
	for _, seg := range segs {
		n, err := strconv.Atoi(seg)
		if err != nil || n < 0 {
			return "", fmt.Errorf("客户端版本阈值须为点分非负整数(如 2.12.16)")
		}
		out = append(out, strconv.Itoa(n))
	}
	return strings.Join(out, "."), nil
}

// pickLock 路由决策:在阈值 >= clientVer 的锁定线里取阈值最小的一条。纯函数,便于单测。
func pickLock(locks []ParamLockEntry, clientVer string) (int64, bool) {
	var (
		bestID  int64
		bestVer string
		found   bool
	)
	for _, l := range locks {
		if compareVersion(l.MaxClientVersion, clientVer) < 0 {
			continue // 阈值低于客户端版本:该线服务更老的客户端
		}
		if !found || compareVersion(l.MaxClientVersion, bestVer) < 0 {
			bestID, bestVer, found = l.ID, l.MaxClientVersion, true
		}
	}
	return bestID, found
}

// GetParamsForClient 按客户端版本锁取配置。统一锁索引优先;V3 未命中再查旧 params:v3:locks
// 只读别名(存量 V3 版本锁继续生效,快照包成 generation 域统一形状)。V2 缺 detail 回退 current;
// V3 缺 detail fail-closed,绝不回退 current 或 V2。
func (s *Server) GetParamsForClient(ctx context.Context, clientVer string, track ConfigTrack) (*ParamsRow, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	locks, err := s.store.paramLocks(ctx, track)
	if err != nil {
		return nil, err
	}
	if id, ok := pickLock(locks, clientVer); ok {
		d, found, err := s.store.paramLock(ctx, id, track)
		if err != nil {
			return nil, err
		}
		if found {
			return &ParamsRow{Version: d.Version, Payload: d.Payload}, nil
		}
		if track == ConfigTrackV3 {
			return nil, &codedError{code: CodeNoParams, msg: "V3 锁定配置快照不可用,请重建锁定线", track: track}
		}
		log.Printf("cardkey: V2 锁定配置 %d 索引存在但 payload 缺失,回退本轨 current client=%s", id, clientVer)
		return s.GetParams(ctx, track)
	}
	if track == ConfigTrackV3 {
		legacyLocks, err := s.store.paramLocksV3Legacy(ctx)
		if err != nil {
			return nil, err
		}
		if id, ok := pickLock(legacyLocks, clientVer); ok {
			d, found, err := s.store.paramLockV3Legacy(ctx, id)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, &codedError{code: CodeNoParams, msg: "V3 锁定配置快照不可用,请重建锁定线", track: track}
			}
			wrapped, err := json.Marshal(map[string]any{generationDomainKey: json.RawMessage(d.Payload)})
			if err != nil {
				return nil, err
			}
			return &ParamsRow{Version: d.Version, Payload: wrapped}, nil
		}
	}
	return s.GetParams(ctx, track)
}

// ParamLocks 本轨锁定线列表(按阈值升序;不含 payload)。
func (s *Server) ParamLocks(ctx context.Context, track ConfigTrack) ([]ParamLockEntry, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	return s.store.paramLocks(ctx, track)
}

// GetParamLock 本轨单条锁定线详情(含 payload);不存在返回 CodeBadRequest。
func (s *Server) GetParamLock(ctx context.Context, id int64, track ConfigTrack) (*ParamLockDetail, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	d, found, err := s.store.paramLock(ctx, id, track)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, cerr(CodeBadRequest, "锁定配置 "+itoa(id)+" 不存在")
	}
	return d, nil
}

// CreateParamLock 把统一历史版本快照为锁定线；来源版本与阈值唯一性是全局约束,
// 同时核对统一索引与旧 params:v3:locks 只读别名,避免存量 V3 锁定线被新线绕过。
func (s *Server) CreateParamLock(ctx context.Context, sourceVersion int64, maxClientVersion, actor string, track ConfigTrack) (*ParamLockEntry, error) {
	err := validateConfigTrack(track)
	if err != nil {
		return nil, err
	}
	if sourceVersion < 1 {
		return nil, cerr(CodeBadRequest, "须指定要锁定的参数版本")
	}
	threshold, err := normalizeClientVersion(maxClientVersion)
	if err != nil {
		return nil, cerr(CodeBadRequest, err.Error())
	}
	src, err := s.GetParamsHistoryDetail(ctx, sourceVersion, track)
	if err != nil {
		return nil, err
	}
	locks, err := s.store.paramLocks(ctx, track)
	if err != nil {
		return nil, err
	}
	legacyLocks, err := s.store.paramLocksV3Legacy(ctx)
	if err != nil {
		return nil, err
	}
	all := make([]ParamLockEntry, 0, len(locks)+len(legacyLocks))
	all = append(all, locks...)
	all = append(all, legacyLocks...)
	for _, l := range all {
		if l.Version >= sourceVersion {
			return nil, cerr(CodeBadRequest,
				"不得小于等于已锁定的版本:已有锁定线取自 v"+itoa(l.Version))
		}
		if l.MaxClientVersion == threshold {
			return nil, cerr(CodeConflict,
				"已有锁定配置服务客户端 ≤ "+threshold+",请先删除它或改用其他阈值")
		}
	}
	entry := ParamLockEntry{
		ID:               nextParamLockID(all),
		MaxClientVersion: threshold,
		Version:          sourceVersion,
		CreatedAt:        s.Now().Unix(),
		Actor:            actor,
	}
	if err := s.store.putParamLock(ctx, entry, src.Payload, track); err != nil {
		return nil, err
	}
	auditPK, err := paramsAuditKey(track)
	if err != nil {
		return nil, err
	}
	detail := "lock_id=" + itoa(entry.ID) + " max_client_version=" + threshold +
		" snapshot_version=" + itoa(sourceVersion)
	s.appendAuditLog(ctx, auditPK, auditEntry{
		Actor: actor, Action: "params_lock", CardKey: auditPK,
		Detail: detail,
	})
	return &entry, nil
}

// DeleteParamLock 先摘本轨索引再删本轨 payload；另一轨 ID 和快照不受影响。
func (s *Server) DeleteParamLock(ctx context.Context, id int64, actor string, track ConfigTrack) error {
	err := validateConfigTrack(track)
	if err != nil {
		return err
	}
	locks, err := s.store.paramLocks(ctx, track)
	if err != nil {
		return err
	}
	var target *ParamLockEntry
	for i := range locks {
		if locks[i].ID == id {
			target = &locks[i]
			break
		}
	}
	if target == nil {
		return cerr(CodeBadRequest, "锁定配置 "+itoa(id)+" 不存在")
	}
	if err := s.store.deleteParamLock(ctx, id, track); err != nil {
		return err
	}
	auditPK, err := paramsAuditKey(track)
	if err != nil {
		return err
	}
	s.appendAuditLog(ctx, auditPK, auditEntry{
		Actor: actor, Action: "params_unlock", CardKey: auditPK,
		Detail: "lock_id=" + itoa(id) + " max_client_version=" + target.MaxClientVersion,
	})
	return nil
}

// nextParamLockID 取既有最大 ID + 1(从 1 起;锁定线数量极少,线性扫足够)。
func nextParamLockID(locks []ParamLockEntry) int64 {
	var max int64
	for _, l := range locks {
		if l.ID > max {
			max = l.ID
		}
	}
	return max + 1
}
