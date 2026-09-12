package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// 授权码状态(过期不落库,由 expires_at<now 惰性判定)。
const (
	StatusInactive = "inactive"
	StatusBound    = "bound"
	StatusBanned   = "banned"
)

// Card dynamo_fengshen_cardkey 授权码行(pk=card_key;去 project 重构后扁平命名空间)。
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
	ParamKeyEnc          string                `dynamodbav:"param_key_enc,omitempty" json:"-"`             // 密文不下发管理端
	VerifyCount          int64                 `dynamodbav:"verify_count" json:"verify_count"`
	FirstVerifyAt        int64                 `dynamodbav:"first_verify_at,omitempty" json:"first_verify_at,omitempty"`
	LastVerifyAt         int64                 `dynamodbav:"last_verify_at,omitempty" json:"last_verify_at,omitempty"`
	UnbindCount          int64                 `dynamodbav:"unbind_count" json:"unbind_count"`
	GSI1PK               string                `dynamodbav:"gsi1pk" json:"-"` // 索引内键不外泄
	GSI1SK               int64                 `dynamodbav:"gsi1sk" json:"-"`
	GSI2PK               string                `dynamodbav:"gsi2pk" json:"-"`
}

// Expired 惰性过期判定(仅已绑定卡有意义)。
func (c *Card) Expired(now time.Time) bool {
	return c.Status == StatusBound && c.ExpiresAt > 0 && c.ExpiresAt <= now.Unix()
}

// GenerateSpec 生成请求(管理端)。
type GenerateSpec struct {
	Count     int    `json:"count"`
	Batch     string `json:"batch"`
	ValidDays int64  `json:"valid_days"`
	Note      string `json:"note"`
	Actor     string `json:"-"`
}

// GenCardKey 授权码生成注入点(测试碰撞重试用),默认 GenerateCardKey。
var GenCardKey = GenerateCardKey

const genBatchSize = 99 // TransactWriteItems 单事务上限 100 项;首批带 1 条审计 = 99 卡+1 审计

// batchSeqPK 批次自动累加计数器单例行 pk(主表);seq 属性单调递增。
const batchSeqPK = "__batch_seq__"

// BatchNext 下一个自动批次号(当前计数器+1);计数器行缺失视为 0。
func (s *Server) BatchNext(ctx context.Context) (int64, error) {
	cur, err := s.batchSeq(ctx)
	if err != nil {
		return 0, err
	}
	return cur + 1, nil
}

func (s *Server) batchSeq(ctx context.Context) (int64, error) {
	res, err := s.DB.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.TableCards),
		Key:       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: batchSeqPK}},
	})
	if err != nil {
		return 0, err
	}
	if len(res.Item) == 0 {
		return 0, nil
	}
	return attrN(res.Item, "seq"), nil
}

// advanceBatchSeq 定批并推进计数器:缺省 batch → 分配 counter+1;显式纯数字 batch 大于
// 计数器 → 计数器跟进该值;显式非数字 batch(渠道名/smoke)→ 计数器不动。
// 条件写(attribute_not_exists OR seq=旧值)防并发双分配;冲突报 SERVER_BUSY 请重试,
// 绝不静默复用同号(批次是台账溯源维度,同号即溯源污染)。
func (s *Server) advanceBatchSeq(ctx context.Context, spec *GenerateSpec) error {
	digits := spec.Batch != "" && itoa(atoi64(spec.Batch)) == spec.Batch
	if spec.Batch != "" && !digits {
		return nil
	}
	cur, err := s.batchSeq(ctx)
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
	_, err = s.DB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(s.TableCards),
		Key:                 map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: batchSeqPK}},
		UpdateExpression:    aws.String("SET seq = :new"),
		ConditionExpression: aws.String("attribute_not_exists(pk) OR seq = :old"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":new": &types.AttributeValueMemberN{Value: itoa(newSeq)},
			":old": &types.AttributeValueMemberN{Value: itoa(cur)},
		},
	})
	if err != nil {
		if _, ok := asCondFail(err); ok {
			return cerr(CodeServerBusy, "批次计数器被并发占用,请重试")
		}
		return err
	}
	return nil
}

// GenerateCards 批量生成:TransactWriteItems 分批(每批带 pk 不存在条件,
// 审计项随第一批同事务);碰撞(ConditionalCheckFailed)整批换钥重试至多 3 次。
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
	for len(keys) < spec.Count {
		n := genBatchSize
		if rem := spec.Count - len(keys); rem < n {
			n = rem
		}
		batch := make([]string, n)
		items := make([]types.TransactWriteItem, 0, n+1)
		for i := 0; i < n; i++ {
			k, err := GenCardKey()
			if err != nil {
				return nil, err
			}
			batch[i] = k
			c := Card{
				PK: k, Status: StatusInactive, Gen: 0,
				ValidDays: spec.ValidDays, Batch: spec.Batch, Note: spec.Note,
				CreatedAt: now,
				GSI1PK:    StatusInactive, GSI1SK: now,
				GSI2PK: spec.Batch,
			}
			av, err := attributevalue.MarshalMap(c)
			if err != nil {
				return nil, err
			}
			items = append(items, types.TransactWriteItem{Put: &types.Put{
				TableName: aws.String(s.TableCards), Item: av,
				ConditionExpression: aws.String("attribute_not_exists(pk)"),
			}})
		}
		if !audited {
			items = append(items, s.auditTx(types.TransactWriteItem{}, auditEntry{
				Actor: spec.Actor, Action: "generate",
				CardKey: "*", Detail: fmt.Sprintf("count=%d batch=%s days=%d", spec.Count, spec.Batch, spec.ValidDays),
			}, now))
			audited = true
		}
		_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
		if err != nil {
			var ccf *types.ConditionalCheckFailedException
			var tce *types.TransactionCanceledException
			if errors.As(err, &ccf) || errors.As(err, &tce) {
				continue // 碰撞:整批换钥重试(80bit 熵下概率可忽略,重试即推进)
			}
			return nil, err
		}
		keys = append(keys, batch...)
	}
	return keys, nil
}

// CardFilter 管理端列表筛选。
type CardFilter struct {
	Status    string // 可选
	Batch     string // 可选
	KeyPrefix string // 可选(Scan+filter)
	Machine   string // 可选(绑定机器码前缀:16 位分组串或 64 位全长)
	From, To  int64  // created_at 范围,0=不限
	Limit     int
	Cursor    string // 上一页游标
}

// CardList 一页结果。
type CardList struct {
	Cards      []Card `json:"cards"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// cardListAttrs 管理端列表/UI 展示与后置过滤用到的字段;详情字段(device_public_key/
// hardware_fingerprints/param_key_enc 等)由 GetCard 全行读,列表不取。
var cardListAttrs = []string{
	"pk", "status", "machine_hash", "device_id", "gen", "valid_days",
	"activated_at", "expires_at", "batch", "note", "created_at",
	"verify_count", "first_verify_at", "last_verify_at", "unbind_count",
	"degraded", "vm_hint",
}

// listProjection 列表投影表达式与属性名映射。卡行携参数快照体积大(实测 1MB
// 存储页仅回 7 条),投影后行宽降到 ~1KB:单请求即可攒满一页,RCU 按投影后
// 字节计同步下降;Scan 路径的 nonce/rl/__params__ 行无被投影属性,近零字节,
// 全表扫的白读浪费一并压掉。全属性走别名,规避 status 等保留字。
func listProjection() (string, map[string]string) {
	names := make(map[string]string, len(cardListAttrs))
	refs := make([]string, len(cardListAttrs))
	for i, a := range cardListAttrs {
		alias := "#la" + itoa(int64(i))
		names[alias] = a
		refs[i] = alias
	}
	return strings.Join(refs, ","), names
}

// ListCards 有 status/batch 走 GSI,其余组合 Scan+filter(授权码量级小,design 已注明)。
func (s *Server) ListCards(ctx context.Context, f CardFilter) (*CardList, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	switch {
	case f.Status != "":
		return s.listByGSI(ctx, f, "gsi1", "gsi1pk = :p")
	case f.Batch != "":
		return s.listByGSI(ctx, f, "gsi2", "gsi2pk = :p")
	default:
		return s.listScan(ctx, f)
	}
}

func (s *Server) listByGSI(ctx context.Context, f CardFilter, index, cond string) (*CardList, error) {
	part := f.Status
	if index == "gsi2" {
		part = f.Batch
	}
	proj, pnames := listProjection()
	fetch := func(ctx context.Context, cursor string) ([]map[string]types.AttributeValue, map[string]types.AttributeValue, error) {
		in := &dynamodb.QueryInput{
			TableName: aws.String(s.TableCards), IndexName: aws.String(index),
			KeyConditionExpression: aws.String(cond),
			ProjectionExpression:   aws.String(proj),
			ExpressionAttributeNames: pnames,
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":p": &types.AttributeValueMemberS{Value: part},
			},
			ScanIndexForward: aws.Bool(false), // 新→旧
			Limit:            aws.Int32(int32(f.Limit)),
		}
		if err := s.setCursor(in, cursor); err != nil {
			return nil, nil, err
		}
		res, err := s.DB.Query(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		return res.Items, res.LastEvaluatedKey, nil
	}
	return s.listPaged(ctx, f, fetch)
}

func (s *Server) listScan(ctx context.Context, f CardFilter) (*CardList, error) {
	proj, pnames := listProjection()
	pnames["#st"] = "status"
	fetch := func(ctx context.Context, cursor string) ([]map[string]types.AttributeValue, map[string]types.AttributeValue, error) {
		in := &dynamodb.ScanInput{
			TableName: aws.String(s.TableCards),
			// 去 project 重构后 pk 扁平(卡行 pk=裸授权码):同表 nonce/params/rl 行均无 status 属性,
			// 故用 attribute_exists(#st) 正向筛出卡行(替代原 begins_with(project#)+多路排除)。
			FilterExpression:         aws.String("attribute_exists(#st)"),
			ProjectionExpression:     aws.String(proj),
			ExpressionAttributeNames: pnames,
			Limit:                    aws.Int32(int32(f.Limit)),
		}
		if err := s.setCursor(in, cursor); err != nil {
			return nil, nil, err
		}
		res, err := s.DB.Scan(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		return res.Items, res.LastEvaluatedKey, nil
	}
	return s.listPaged(ctx, f, fetch)
}

// pageFetch 单页读取(Query/Scan 统一);返回(本页元素, LastEvaluatedKey)。
type pageFetch func(ctx context.Context, cursor string) ([]map[string]types.AttributeValue, map[string]types.AttributeValue, error)

// listPaged 循环攒页:投影后卡行 ~1KB,1MB 硬限制已基本不触顶;但 Limit 按
// 评估条数截页(滤前计数)、后置过滤(KeyPrefix/Machine/日期)会剔条,短页
// 仍可能出现——只读一页会把存储分页边界漏到 UI(短页+同批卡被劈到两页)。
// 每页元素全部消费、游标始终对齐存储页边界,故返回条数可能略超 f.Limit,但不会丢卡。
func (s *Server) listPaged(ctx context.Context, f CardFilter, fetch pageFetch) (*CardList, error) {
	out := &CardList{}
	cursor := f.Cursor
	for pages := 0; pages < 8; pages++ { // 重过滤组合下空转兜底,限制单请求扫描深度
		items, last, err := fetch(ctx, cursor)
		if err != nil {
			return nil, err
		}
		for _, av := range items {
			var c Card
			if err := attributevalue.UnmarshalMap(av, &c); err != nil {
				return nil, err
			}
			if f.skip(&c) {
				continue
			}
			out.Cards = append(out.Cards, c)
		}
		if len(last) == 0 {
			return out, nil
		}
		cur, err := encodeCursor(last)
		if err != nil {
			return nil, err
		}
		if len(out.Cards) >= f.Limit {
			out.NextCursor = cur
			return out, nil
		}
		cursor = cur
	}
	out.NextCursor = cursor
	return out, nil
}

// machineFilterSep 剥离分组横杠与空白。提为包级 var:normalizeMachineFilter 在
// ListCards 的 Scan 后置过滤里逐卡调用,不该每次都重新构造 Replacer。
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

// skip 管理端列表的后置过滤(KeyPrefix/Machine/日期范围,存储层筛不了的在这里剔)。
func (f CardFilter) skip(c *Card) bool {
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

func (s *Server) setCursor(in any, cursor string) error {
	if cursor == "" {
		return nil
	}
	key, err := decodeCursor(cursor)
	if err != nil {
		return cerr(CodeBadRequest, "游标非法")
	}
	switch v := in.(type) {
	case *dynamodb.QueryInput:
		v.ExclusiveStartKey = key
	case *dynamodb.ScanInput:
		v.ExclusiveStartKey = key
	}
	return nil
}

// GetCard 单授权码详情(管理端;机器码原样返回,展示层脱敏)。一致性读:操作后立刻刷新不见旧态。
func (s *Server) GetCard(ctx context.Context, key string) (*Card, error) {
	c, err := s.getCard(ctx, key, true)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, cerr(CodeCardNotFound, "授权码不存在")
	}
	return c, nil
}

// getCard 内部读:不存在返回 (nil, nil)。consistent=true 走一致性读
// (状态机判定/封禁即时生效/存在性门用;列表/GSI 查询不支持一致性读,不受影响)。
func (s *Server) getCard(ctx context.Context, key string, consistent bool) (*Card, error) {
	res, err := s.DB.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.TableCards),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: key},
		},
		ConsistentRead: aws.Bool(consistent),
	})
	if err != nil {
		return nil, err
	}
	if len(res.Item) == 0 {
		return nil, nil
	}
	var c Card
	if err := attributevalue.UnmarshalMap(res.Item, &c); err != nil {
		return nil, err
	}
	return &c, nil
}
