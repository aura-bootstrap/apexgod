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

// Card dynamo_fengshen_cardkey 授权码行(pk=project#card_key)。
type Card struct {
	PK            string `dynamodbav:"pk" json:"pk"`
	Status        string `dynamodbav:"status" json:"status"`
	MachineHash   string `dynamodbav:"machine_hash,omitempty" json:"machine_hash,omitempty"`
	Gen           int64  `dynamodbav:"gen" json:"gen"`
	ValidDays     int64  `dynamodbav:"valid_days" json:"valid_days"`
	ActivatedAt   int64  `dynamodbav:"activated_at,omitempty" json:"activated_at,omitempty"`
	ExpiresAt     int64  `dynamodbav:"expires_at,omitempty" json:"expires_at,omitempty"`
	Batch         string `dynamodbav:"batch" json:"batch"`
	Note          string `dynamodbav:"note,omitempty" json:"note,omitempty"`
	CreatedAt     int64  `dynamodbav:"created_at" json:"created_at"`
	Degraded      bool   `dynamodbav:"degraded,omitempty" json:"degraded,omitempty"`     // 激活时机器码降级采集
	VMHint        bool   `dynamodbav:"vm_hint,omitempty" json:"vm_hint,omitempty"`       // 激活时客户端自检疑似虚拟环境
	ParamKeyEnc   string `dynamodbav:"param_key_enc,omitempty" json:"-"`                 // 密文不下发管理端
	VerifyCount   int64  `dynamodbav:"verify_count" json:"verify_count"`
	FirstVerifyAt int64  `dynamodbav:"first_verify_at,omitempty" json:"first_verify_at,omitempty"`
	LastVerifyAt  int64  `dynamodbav:"last_verify_at,omitempty" json:"last_verify_at,omitempty"`
	UnbindCount   int64  `dynamodbav:"unbind_count" json:"unbind_count"`
	GSI1PK        string `dynamodbav:"gsi1pk" json:"-"` // 索引内键不外泄
	GSI1SK        int64  `dynamodbav:"gsi1sk" json:"-"`
	GSI2PK        string `dynamodbav:"gsi2pk" json:"-"`
}

func cardPK(project, key string) string { return project + "#" + key }

// Expired 惰性过期判定(仅已绑定卡有意义)。
func (c *Card) Expired(now time.Time) bool {
	return c.Status == StatusBound && c.ExpiresAt > 0 && c.ExpiresAt <= now.Unix()
}

// GenerateSpec 生成请求(管理端)。
type GenerateSpec struct {
	Project   string `json:"project"`
	Count     int    `json:"count"`
	Batch     string `json:"batch"`
	ValidDays int64  `json:"valid_days"`
	Note      string `json:"note"`
	Actor     string `json:"-"`
}

// GenCardKey 授权码生成注入点(测试碰撞重试用),默认 GenerateCardKey。
var GenCardKey = GenerateCardKey

const genBatchSize = 99 // TransactWriteItems 单事务上限 100 项;首批带 1 条审计 = 99 卡+1 审计

// GenerateCards 批量生成:TransactWriteItems 分批(每批带 pk 不存在条件,
// 审计项随第一批同事务);碰撞(ConditionalCheckFailed)整批换钥重试至多 3 次。
func (s *Server) GenerateCards(ctx context.Context, spec GenerateSpec) ([]string, error) {
	if spec.Project == "" {
		return nil, cerr(CodeBadRequest, "缺少项目号 project")
	}
	if spec.Count < 1 || spec.Count > 1000 {
		return nil, cerr(CodeBadRequest, "数量须 1..1000")
	}
	if spec.ValidDays < 1 {
		return nil, cerr(CodeBadRequest, "有效天数 valid_days 须 ≥1")
	}
	if spec.Batch == "" {
		return nil, cerr(CodeBadRequest, "缺少批次 batch")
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
				PK: cardPK(spec.Project, k), Status: StatusInactive, Gen: 0,
				ValidDays: spec.ValidDays, Batch: spec.Batch, Note: spec.Note,
				CreatedAt: now,
				GSI1PK:    spec.Project + "#" + StatusInactive, GSI1SK: now,
				GSI2PK: spec.Project + "#" + spec.Batch,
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
				Actor: spec.Actor, Action: "generate", Project: spec.Project,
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
	Project   string
	Status    string // 可选
	Batch     string // 可选
	KeyPrefix string // 可选(Scan+filter)
	Machine   string // 可选(绑定机器码精确)
	From, To  int64  // created_at 范围,0=不限
	Limit     int
	Cursor    string // 上一页游标
}

// CardList 一页结果。
type CardList struct {
	Cards      []Card `json:"cards"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// ListCards 有 status/batch 走 GSI,其余组合 Scan+filter(授权码量级小,design 已注明)。
func (s *Server) ListCards(ctx context.Context, f CardFilter) (*CardList, error) {
	if f.Project == "" {
		return nil, cerr(CodeBadRequest, "缺少项目号 project")
	}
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
	part := f.Project + "#" + f.Status
	if index == "gsi2" {
		part = f.Project + "#" + f.Batch
	}
	in := &dynamodb.QueryInput{
		TableName: aws.String(s.TableCards), IndexName: aws.String(index),
		KeyConditionExpression: aws.String(cond),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":p": &types.AttributeValueMemberS{Value: part},
		},
		ScanIndexForward: aws.Bool(false), // 新→旧
		Limit:            aws.Int32(int32(f.Limit)),
	}
	if err := s.setCursor(in, f.Cursor); err != nil {
		return nil, err
	}
	res, err := s.DB.Query(ctx, in)
	if err != nil {
		return nil, err
	}
	return s.pageOut(res.Items, res.LastEvaluatedKey, f)
}

func (s *Server) listScan(ctx context.Context, f CardFilter) (*CardList, error) {
	in := &dynamodb.ScanInput{
		TableName: aws.String(s.TableCards),
		// 卡行之外同表还有 nonce/params/rl(限频)行:全部排除;项目号在路由层已校验注册表。
		FilterExpression: aws.String("begins_with(pk, :p) AND NOT contains(pk, :nonce) AND NOT contains(pk, :params) AND NOT begins_with(pk, :rl)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":p":      &types.AttributeValueMemberS{Value: f.Project + "#"},
			":nonce":  &types.AttributeValueMemberS{Value: "#nonce#"},
			":params": &types.AttributeValueMemberS{Value: "#__params__"},
			":rl":     &types.AttributeValueMemberS{Value: "rl#"},
		},
		Limit: aws.Int32(int32(f.Limit)),
	}
	if err := s.setCursor(in, f.Cursor); err != nil {
		return nil, err
	}
	res, err := s.DB.Scan(ctx, in)
	if err != nil {
		return nil, err
	}
	return s.pageOut(res.Items, res.LastEvaluatedKey, f)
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

func (s *Server) pageOut(items []map[string]types.AttributeValue, last map[string]types.AttributeValue, f CardFilter) (*CardList, error) {
	out := &CardList{}
	for _, av := range items {
		var c Card
		if err := attributevalue.UnmarshalMap(av, &c); err != nil {
			return nil, err
		}
		if f.KeyPrefix != "" && !strings.HasPrefix(strings.TrimPrefix(c.PK, f.Project+"#"), f.KeyPrefix) {
			continue
		}
		if f.Machine != "" && c.MachineHash != f.Machine {
			continue
		}
		if f.From > 0 && c.CreatedAt < f.From {
			continue
		}
		if f.To > 0 && c.CreatedAt > f.To {
			continue
		}
		out.Cards = append(out.Cards, c)
	}
	if len(last) > 0 {
		cur, err := encodeCursor(last)
		if err != nil {
			return nil, err
		}
		out.NextCursor = cur
	}
	return out, nil
}

// GetCard 单授权码详情(管理端;机器码原样返回,展示层脱敏)。一致性读:操作后立刻刷新不见旧态。
func (s *Server) GetCard(ctx context.Context, project, key string) (*Card, error) {
	c, err := s.getCard(ctx, project, key, true)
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
func (s *Server) getCard(ctx context.Context, project, key string, consistent bool) (*Card, error) {
	res, err := s.DB.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.TableCards),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: cardPK(project, key)},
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
