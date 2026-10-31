package core

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"
)

// 授权码状态(过期不落库,由 expires_at<now 惰性判定)。
const (
	StatusInactive = "inactive"
	StatusBound    = "bound"
	StatusBanned   = "banned"
)

// Card 授权码逻辑行(单表 redimo:card:<KEY> 整卡 JSON;dynamodbav 标签仅留给迁移工具读旧表)。
type Card struct {
	PK                   string                `dynamodbav:"pk" json:"pk"`
	Status               string                `dynamodbav:"status" json:"status"`
	MachineHash          string                `dynamodbav:"machine_hash,omitempty" json:"machine_hash,omitempty"`
	DeviceID             string                `dynamodbav:"device_id,omitempty" json:"device_id,omitempty"`
	DevicePublicKey      string                `dynamodbav:"device_public_key,omitempty" json:"device_public_key,omitempty"`
	DeviceVersion        int                   `dynamodbav:"device_version,omitempty" json:"device_version,omitempty"`
	HardwareFingerprints []HardwareFingerprint `dynamodbav:"hardware_fingerprints,omitempty" json:"hardware_fingerprints,omitempty"`
	HardwareUpdatedAt    int64                 `dynamodbav:"hardware_updated_at,omitempty" json:"hardware_updated_at,omitempty"`
	DeviceMigratedAt     int64                 `dynamodbav:"device_migrated_at,omitempty" json:"device_migrated_at,omitempty"`
	Gen                  int64                 `dynamodbav:"gen" json:"gen"`
	ValidDays            int64                 `dynamodbav:"valid_days" json:"valid_days"`
	ActivatedAt          int64                 `dynamodbav:"activated_at,omitempty" json:"activated_at,omitempty"`
	ExpiresAt            int64                 `dynamodbav:"expires_at,omitempty" json:"expires_at,omitempty"`
	Batch                string                `dynamodbav:"batch" json:"batch"`
	Note                 string                `dynamodbav:"note,omitempty" json:"note,omitempty"`
	CreatedAt            int64                 `dynamodbav:"created_at" json:"created_at"`
	Degraded             bool                  `dynamodbav:"degraded,omitempty" json:"degraded,omitempty"` // 激活时机器码降级采集
	VMHint               bool                  `dynamodbav:"vm_hint,omitempty" json:"vm_hint,omitempty"`   // 激活时客户端自检疑似虚拟环境
	GenerationDev        bool                  `dynamodbav:"generation_dev,omitempty" json:"generation_dev,omitempty"`
	ParamKeyEnc          string                `dynamodbav:"param_key_enc,omitempty" json:"-"` // 密文不下发管理端
	VerifyCount          int64                 `dynamodbav:"verify_count" json:"verify_count"`
	FirstVerifyAt        int64                 `dynamodbav:"first_verify_at,omitempty" json:"first_verify_at,omitempty"`
	LastVerifyAt         int64                 `dynamodbav:"last_verify_at,omitempty" json:"last_verify_at,omitempty"`
	UnbindCount          int64                 `dynamodbav:"unbind_count" json:"unbind_count"`
}

// Expired 惰性过期判定(仅已绑定卡有意义)。
func (c *Card) Expired(now time.Time) bool {
	return c.Status == StatusBound && c.ExpiresAt > 0 && c.ExpiresAt <= now.Unix()
}

// GenerateSpec 生成请求(管理端)。
type GenerateSpec struct {
	Count         int    `json:"count"`
	Batch         string `json:"batch"`
	ValidDays     int64  `json:"valid_days"`
	Note          string `json:"note"`
	GenerationDev bool   `json:"generation_dev"`
	Actor         string `json:"-"`
}

// GenCardKey 授权码生成注入点(测试碰撞重试用),默认 GenerateCardKey。
var GenCardKey = GenerateCardKey

// BatchNext 下一个自动批次号(当前计数器+1);计数器缺失视为 0。
func (s *Server) BatchNext(ctx context.Context) (int64, error) {
	cur, _, err := s.store.batchSeq(ctx)
	if err != nil {
		return 0, err
	}
	return cur + 1, nil
}

// advanceBatchSeq 定批并推进计数器:缺省 batch → 分配 counter+1;显式纯数字 batch 大于
// 计数器 → 计数器跟进该值;显式非数字 batch(渠道名/smoke)→ 计数器不动。
// 整值 CAS 防并发双分配;冲突报 SERVER_BUSY 请重试,
// 绝不静默复用同号(批次是台账溯源维度,同号即溯源污染)。
func (s *Server) advanceBatchSeq(ctx context.Context, spec *GenerateSpec) error {
	digits := spec.Batch != "" && itoa(atoi64(spec.Batch)) == spec.Batch
	if spec.Batch != "" && !digits {
		return nil
	}
	cur, exists, err := s.store.batchSeq(ctx)
	if err != nil {
		return err
	}
	newSeq := cur + 1
	if digits {
		if n := atoi64(spec.Batch); n > cur {
			newSeq = n
		} else {
			return nil // 显式数字已被计数器覆盖,无需写
		}
	}
	spec.Batch = itoa(newSeq)
	ok, err := s.store.advanceBatchSeq(ctx, cur, newSeq, exists)
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeServerBusy, "批次计数器被并发占用,请重试")
	}
	return nil
}

// GenerateCards 批量生成:逐键 createCard(CreateTypeIfAbsent 存在性闸)碰撞换钥重试,
// 上限 3×Count 次尝试兜底;审计在首张落库后追加(单表无跨键事务,D1=A:业务态先成,审计随记)。
func (s *Server) GenerateCards(ctx context.Context, spec GenerateSpec) ([]string, error) {
	if spec.Count < 1 || spec.Count > 1000 {
		return nil, cerr(CodeBadRequest, "数量须 1..1000")
	}
	if spec.ValidDays < 1 {
		return nil, cerr(CodeBadRequest, "有效天数 valid_days 须 ≥1")
	}
	if err := s.advanceBatchSeq(ctx, &spec); err != nil {
		return nil, err
	}

	now := s.Now().Unix()
	keys := make([]string, 0, spec.Count)
	audited := false
	attempts := 0
	for len(keys) < spec.Count {
		attempts++
		if attempts > 3*spec.Count {
			return nil, cerr(CodeServerBusy, "授权码生成碰撞过多,请重试")
		}
		k, err := GenCardKey()
		if err != nil {
			return nil, err
		}
		created, err := s.store.createCard(ctx, &Card{
			PK: k, Status: StatusInactive, Gen: 0,
			ValidDays: spec.ValidDays, Batch: spec.Batch, Note: spec.Note, GenerationDev: spec.GenerationDev,
			CreatedAt: now,
		})
		if err != nil {
			return nil, err
		}
		if !created {
			continue // 碰撞:换钥重试(80bit 熵下概率可忽略,重试即推进)
		}
		keys = append(keys, k)
		if !audited {
			audited = true
			detail := fmt.Sprintf("count=%d batch=%s days=%d", spec.Count, spec.Batch, spec.ValidDays)
			if spec.GenerationDev {
				detail += " generation_dev=true"
			}
			if err := s.store.appendAudit(ctx, "*", auditEntry{
				Actor: spec.Actor, Action: "generate",
				CardKey: "*", Detail: detail,
			}); err != nil {
				log.Printf("cardkey: 生成审计追加失败 batch=%s: %v", spec.Batch, err)
			}
		}
	}
	return keys, nil
}

// CardFilter 管理端列表筛选。
type CardFilter struct {
	Status    string // 可选
	Batch     string // 可选
	KeyPrefix string // 可选(后置过滤)
	Machine   string // 可选(绑定机器码前缀:16 位分组串或 64 位全长)
	From, To  int64  // created_at 范围,0=不限
	Limit     int
	Cursor    string // 上一页游标
}

func validateCardFilter(f CardFilter) error {
	switch f.Status {
	case "", StatusInactive, StatusBound, StatusBanned:
	default:
		return cerr(CodeBadRequest, "授权码状态筛选值非法")
	}
	keyPrefix := strings.TrimSpace(f.KeyPrefix)
	if keyPrefix != "" && len(keyPrefix) < 4 {
		return cerr(CodeBadRequest, "授权码前缀至少输入 4 位")
	}
	machine := normalizeMachineFilter(f.Machine)
	if strings.TrimSpace(f.Machine) != "" && len(machine) < 4 {
		return cerr(CodeBadRequest, "机器码前缀至少输入 4 位")
	}
	hasDate := f.From > 0 || f.To > 0
	hasLocator := keyPrefix != "" || machine != "" || strings.TrimSpace(f.Batch) != ""
	if f.Status != "" && hasDate && !hasLocator {
		return cerr(CodeBadRequest, "状态与时间不可单独组合查询，请添加授权码前缀、机器码前缀或批次")
	}
	return nil
}

// CardList 一页结果。
type CardList struct {
	Cards      []Card `json:"cards"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// ListCards 从物化索引 Query 候选主键，读取当前主卡后完成组合条件交集与稳定分页。
func (s *Server) ListCards(ctx context.Context, f CardFilter) (*CardList, error) {
	if err := validateCardFilter(f); err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	ready, err := s.store.cardIndexReady(ctx)
	if err != nil {
		return nil, err
	}
	if !ready {
		return nil, cerr(CodeServerBusy, "授权码查询索引尚未就绪")
	}
	query, valid := planCardIndexQuery(f)
	if !valid {
		return &CardList{Cards: []Card{}}, nil
	}
	cursor, err := decodeCardListCursor(f.Cursor, query, f)
	if err != nil {
		return nil, cerr(CodeBadRequest, "游标非法")
	}
	keys, err := s.store.queryCardIndex(ctx, query)
	if err != nil {
		return nil, err
	}
	cards, err := s.store.cardsByIndexKeys(ctx, keys)
	if err != nil {
		return nil, err
	}
	matched := cards[:0]
	for i := range cards {
		if !f.skip(&cards[i]) {
			matched = append(matched, cards[i])
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].CreatedAt != matched[j].CreatedAt {
			return matched[i].CreatedAt > matched[j].CreatedAt
		}
		return matched[i].PK < matched[j].PK
	})
	start := 0
	if cursor != nil {
		start = sort.Search(len(matched), func(i int) bool {
			return matched[i].CreatedAt < cursor.CreatedAt ||
				(matched[i].CreatedAt == cursor.CreatedAt && matched[i].PK > cursor.CardKey)
		})
	}
	end := start + f.Limit
	if end > len(matched) {
		end = len(matched)
	}
	out := &CardList{Cards: append([]Card(nil), matched[start:end]...)}
	for i := range out.Cards {
		out.Cards[i].DevicePublicKey = ""
		out.Cards[i].HardwareFingerprints = nil
	}
	if end < len(matched) {
		out.NextCursor = encodeCardListCursor(query, f, matched[end-1])
	}
	return out, nil
}

// machineFilterSep 剥离分组横杠与空白。提为包级 var:normalizeMachineFilter 在
// ListCards 的后置过滤里逐卡调用,不该每次都重新构造 Replacer。
var machineFilterSep = strings.NewReplacer("-", "", " ", "", "\t", "", "\r", "", "\n", "")

// normalizeMachineFilter 归一化管理端机器码筛选值:去空白与分组横杠、转大写。
// 界面展示的是 XXXX-XXXX-XXXX-XXXX 分组串,管理员直接复制粘贴是主路径。
func normalizeMachineFilter(v string) string {
	return strings.ToUpper(machineFilterSep.Replace(v))
}

// machineHit 机器码筛选按前缀匹配:16 位分组串能筛出同机全部卡,64 位全长的前缀匹配
// 等价于精确匹配。device_id 与 machine_hash 任一命中即通过——展示优先 device_id、
// 回退 machine_hash,筛选必须同则,否则有 device_id 的卡永远筛不出来。
// 刻意不复用 NormalizeMachineHash:那道 64 位形态闸只服务信封入口,套到这里会把
// 合法的 16 位分组串判为 BAD_REQUEST。非法/非 hex 输入自然匹配不到任何行,不报错。
func machineHit(c *Card, filter string) bool {
	f := normalizeMachineFilter(filter)
	if f == "" {
		return true
	}
	return strings.HasPrefix(strings.ToUpper(c.DeviceID), f) ||
		strings.HasPrefix(strings.ToUpper(c.MachineHash), f)
}

// skip 管理端列表的后置过滤(status/batch/KeyPrefix/Machine/日期范围全部在此剔)。
func (f CardFilter) skip(c *Card) bool {
	if f.Status != "" && c.Status != f.Status {
		return true
	}
	if f.Batch != "" && c.Batch != f.Batch {
		return true
	}
	if f.KeyPrefix != "" && !strings.HasPrefix(c.PK, f.KeyPrefix) {
		return true
	}
	if f.Machine != "" && !machineHit(c, f.Machine) {
		return true
	}
	if f.From > 0 && c.CreatedAt < f.From {
		return true
	}
	if f.To > 0 && c.CreatedAt > f.To {
		return true
	}
	return false
}

// GetCard 单授权码详情(管理端;机器码原样返回,展示层脱敏)。store 强一致读:操作后立刻刷新不见旧态。
func (s *Server) GetCard(ctx context.Context, key string) (*Card, error) {
	c, err := s.store.getCard(ctx, key)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, cerr(CodeCardNotFound, "授权码不存在")
	}
	return c, nil
}
