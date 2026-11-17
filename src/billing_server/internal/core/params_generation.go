package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// generation 域并入统一 params payload：V3 截图模板生成配置(contract_version/client.ui/server
// 用户键)作为新顶层域与 V2 八域共用一个 JSON、一条历史与一把乐观锁。秘密材料(provider/deepseek/
// minimax 三键与上游 Key)永不进入本域,仍走 params:v3:system:current 与 provider-secret 独立键。
// 旧 params:v3:* 版本化键只读保留,作迁移基线与存量 ConfigRef/版本锁别名,永不改写。
const generationDomainKey = "generation"

// generationDomainOf 取出 payload 的 generation 域；缺失返回 false(迁移前的旧快照合法)。
func generationDomainOf(payload map[string]any) (map[string]any, bool, error) {
	raw, present := payload[generationDomainKey]
	if !present || raw == nil {
		return nil, false, nil
	}
	domain, ok := raw.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("generation 须为 JSON 对象")
	}
	return domain, true, nil
}

// legacyGenerationDomain 读旧 params:v3:current 的当前 V3 用户配置,剥离系统三键后组成等价
// generation 域。旧键不存在返回 false(首次统一保存由内置默认表子树补全)。
func (s *Server) legacyGenerationDomain(ctx context.Context) (map[string]any, bool, error) {
	row, found, err := s.store.getParamsV3Legacy(ctx)
	if err != nil || !found {
		return nil, false, err
	}
	root, err := decodeDynamicObject(row.Payload)
	if err != nil {
		return nil, false, cerr(CodeBadRequest, "V3 迁移基线 payload 无效")
	}
	stripV3SystemConfig(root)
	return root, true, nil
}

// seedGenerationDomain 一次性迁移：已存 payload 还没有 generation 域时,把旧 params:v3:current
// 的当前档位当作补全基线,使首次统一保存沿用线上 V3 配置而不是内置默认值。旧键此后只读不写。
// 旧键缺失时原样返回,由 completeParamsPayload 的 fillMissing(内置默认表 generation 子树)补全。
func (s *Server) seedGenerationDomain(ctx context.Context, previous json.RawMessage) (json.RawMessage, error) {
	prev, err := decodeParamsObject(previous)
	if err != nil {
		return nil, err
	}
	if _, present, err := generationDomainOf(prev); err != nil || present {
		return previous, err
	}
	domain, found, err := s.legacyGenerationDomain(ctx)
	if err != nil || !found {
		return previous, err
	}
	if prev == nil {
		prev = map[string]any{}
	}
	prev[generationDomainKey] = domain
	return json.Marshal(prev)
}

// withGenerationDomain 给尚未迁移的当前 payload 只读投影 generation 域：优先旧 params:v3:current
// 的线上档位,旧键缺失则投影内置默认表子树,使管理端 V3 视图与客户端在首次统一保存前即可用。
func (s *Server) withGenerationDomain(ctx context.Context, row *ParamsRow) (*ParamsRow, error) {
	root, err := decodeParamsObject(row.Payload)
	if err != nil {
		return nil, cerr(CodeBadRequest, "参数 payload 无效")
	}
	if _, present, err := generationDomainOf(root); err != nil || present {
		if err != nil {
			return nil, cerr(CodeBadRequest, err.Error())
		}
		return row, nil
	}
	domain, found, err := s.legacyGenerationDomain(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		def, derr := loadParamsDefaults()
		if derr != nil {
			return nil, derr
		}
		domain, _ = def[generationDomainKey].(map[string]any)
		if domain == nil {
			return row, nil
		}
	}
	root[generationDomainKey] = domain
	payload, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	return &ParamsRow{Version: row.Version, Payload: payload}, nil
}

// completeGenerationDomain 校验补全后的 generation 域。域由 fillMissing(默认表/已存域)或 V3 视图
// 保存(completeV3ParamsPayload)构造,此处只做写边界域校验。统一 payload 经 decodeParamsObject
// 保留 json.Number,而 V3 校验器按 float64 判数,故先重编码经 decodeDynamicObject 归一再校验。
// 域缺失合法(迁移前旧快照),不强制补全。系统三键防御性剥离,秘密键拒绝。
func completeGenerationDomain(payload map[string]any) error {
	domain, present, err := generationDomainOf(payload)
	if err != nil || !present {
		return err
	}
	stripV3SystemConfig(domain)
	raw, err := json.Marshal(domain)
	if err != nil {
		return err
	}
	root, err := decodeDynamicObject(raw)
	if err != nil {
		return err
	}
	if err := rejectSecretKeys(root); err != nil {
		return err
	}
	return validateV3UserPayload(root)
}

// generationDomainPayload 从统一 payload 提取 generation 域并编码为独立 V3 形状 JSON
// (contract_version/client/server)。域缺失返回 (nil, false, nil)。
func generationDomainPayload(payload json.RawMessage) (json.RawMessage, bool, error) {
	root, err := decodeParamsObject(payload)
	if err != nil {
		return nil, false, err
	}
	domain, present, err := generationDomainOf(root)
	if err != nil || !present {
		return nil, false, err
	}
	raw, err := json.Marshal(domain)
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

// projectV3View 把统一 payload 投影成管理端 V3 视图形状：取 generation 域 → 原 V3 形状
// (contract_version/client/server,模板投影为 ID)。域缺失(迁移前旧快照)返回 NO_PARAMS。
func projectV3View(payload json.RawMessage) (json.RawMessage, error) {
	gen, present, err := generationDomainPayload(payload)
	if err != nil {
		return nil, err
	}
	if !present {
		return nil, &codedError{code: CodeNoParams, msg: "该版本尚无 V3 生成配置域", track: ConfigTrackV3}
	}
	return projectV3UserPayload(gen)
}

// v3GenerationRoot 取当前 generation 域的 V3 形状 map(float64 数值),供模板 CRUD 与 V3 视图保存
// 作补全基线。统一 current 经 GetParams 已投影 generation(旧键/默认表);参数库完全未配置时
// 回落内置 V3 默认表。
func (s *Server) v3GenerationRoot(ctx context.Context) (map[string]any, error) {
	row, err := s.GetParams(ctx, ConfigTrackV3)
	if err != nil {
		var coded *codedError
		if errors.As(err, &coded) && coded.code == CodeNoParams {
			return decodeDynamicObject(paramsDefaultsV3JSON)
		}
		return nil, err
	}
	gen, present, err := generationDomainPayload(row.Payload)
	if err != nil {
		return nil, err
	}
	if !present {
		return decodeDynamicObject(paramsDefaultsV3JSON)
	}
	return decodeDynamicObject(gen)
}

// saveV3Shape 把 V3 形状 root 嵌回统一 current 的 generation 域(保留 V2 八域),走统一 putParams
// 消耗共享版本号。参数库未配置时统一 payload 仅含 generation 域,V2 八域由补全默认值填入。
func (s *Server) saveV3Shape(ctx context.Context, v3Root map[string]any, actor string, baseVersion int64, action, detailExtra string) (int64, error) {
	cur, found, err := s.store.getParams(ctx, ConfigTrackV2)
	if err != nil {
		return 0, err
	}
	unified := map[string]any{}
	if found {
		unified, err = decodeParamsObject(cur.Payload)
		if err != nil {
			return 0, err
		}
	}
	unified[generationDomainKey] = v3Root
	payload, err := json.Marshal(unified)
	if err != nil {
		return 0, err
	}
	return s.putParams(ctx, payload, actor, baseVersion, action, detailExtra, ConfigTrackV3)
}

// putParamsV3View 接收管理端 V3 形状提交,以当前 generation 域为基线补全/校验后嵌回统一库。
func (s *Server) putParamsV3View(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64) (int64, error) {
	prevRoot, err := s.v3GenerationRoot(ctx)
	if err != nil {
		return 0, err
	}
	prevGen, err := json.Marshal(prevRoot)
	if err != nil {
		return 0, err
	}
	completed, err := completeV3ParamsPayload(payload, prevGen)
	if err != nil {
		return 0, cerr(CodeBadRequest, "参数补全/校验失败: "+err.Error())
	}
	root, err := decodeDynamicObject(completed)
	if err != nil {
		return 0, err
	}
	return s.saveV3Shape(ctx, root, actor, baseVersion, "params_update", "")
}

// v3RowForVersion 按版本号解析 V3 形状行,供 generation_auth 执行快照。返回 payload 恒为 V3 形状
// (contract_version/client/server)。解析顺序:
//  1. 版本==统一 current → GetParams 只读投影(迁移窗口 current 存储字节可能尚无 generation 域,
//     但 verify-task 已按投影下发,执行快照须同源);
//  2. 统一历史直址且含 generation 域(后迁移快照);
//  3. 旧 params:v3:hist 只读别名(存量已签发 V3 ConfigRef,版本号落在旧 V3 号段)。
//
// 统一线从合并时 V2 current 版本 N 续号(N≥旧 V3 current M),后迁移 V3 ref 版本≥N 与旧号段不撞;
// 旧 V3 ref 版本≤M 在统一历史里命中 V2 时代快照(无 generation 域)→ 回落旧别名取真实 V3 配置。
func (s *Server) v3RowForVersion(ctx context.Context, version int64) (*ParamsRow, error) {
	cur, found, err := s.store.getParams(ctx, ConfigTrackV2)
	if err != nil {
		return nil, err
	}
	if found && cur.Version == version {
		row, rerr := s.GetParams(ctx, ConfigTrackV3)
		if rerr != nil {
			return nil, rerr
		}
		gen, present, gerr := generationDomainPayload(row.Payload)
		if gerr != nil {
			return nil, gerr
		}
		if present {
			return &ParamsRow{Version: version, Payload: gen}, nil
		}
	}
	detail, derr := s.GetParamsHistoryDetail(ctx, version, ConfigTrackV3)
	if derr == nil {
		gen, present, gerr := generationDomainPayload(detail.Payload)
		if gerr != nil {
			return nil, gerr
		}
		if present {
			return &ParamsRow{Version: detail.Version, Payload: gen}, nil
		}
	}
	legacy, lfound, lerr := s.store.getParamsHistV3Detail(ctx, version)
	if lerr != nil {
		return nil, lerr
	}
	if lfound {
		return &ParamsRow{Version: legacy.Version, Payload: legacy.Payload}, nil
	}
	if derr != nil {
		return nil, derr
	}
	return nil, cerr(CodeBadRequest, "历史版本 "+itoa(version)+" 无 V3 生成配置域")
}
