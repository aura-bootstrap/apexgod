package core

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync/atomic"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// 审计条目(dynamo_fengshen_cardkey_audit,sk=ts#uuid,只增)。
// 去 project 重构后 pk 直接取 CardKey:业务审计=裸授权码(或 "*"/"__params__"),
// 账号管理审计=adminAuditPrefix#username("__admin__#<user>");二者由 CardKey 承载完整 pk。
type auditEntry struct {
	Actor   string `json:"actor" dynamodbav:"actor"`
	Action  string `json:"action" dynamodbav:"action"` // generate/ban/unban/unbind/params_update/activate
	CardKey string `json:"card_key" dynamodbav:"card_key"`
	Reason  string `json:"reason,omitempty" dynamodbav:"reason,omitempty"`
	Detail  string `json:"detail,omitempty" dynamodbav:"detail,omitempty"`
}

// 同秒内的插入序靠进程内单调序号保证(秒级 ts 在快速连续操作下会撞,
// 纯随机后缀会把审计链打乱);随机尾防多实例同秒同序号撞键。
var auditSeq atomic.Int64

func auditSK(ts int64) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%013d#%010d#%s", ts, auditSeq.Add(1), hex.EncodeToString(b))
}

// auditTx 把审计写嵌入既有事务(与状态迁移同生共死)。item 参数仅为复用签名,忽略。
func (s *Server) auditTx(_ types.TransactWriteItem, e auditEntry, ts int64) types.TransactWriteItem {
	item := map[string]types.AttributeValue{
		"pk":     &types.AttributeValueMemberS{Value: e.CardKey},
		"sk":     &types.AttributeValueMemberS{Value: auditSK(ts)},
		"actor":  &types.AttributeValueMemberS{Value: e.Actor},
		"action": &types.AttributeValueMemberS{Value: e.Action},
	}
	if e.Reason != "" {
		item["reason"] = &types.AttributeValueMemberS{Value: e.Reason}
	}
	if e.Detail != "" {
		item["detail"] = &types.AttributeValueMemberS{Value: e.Detail}
	}
	return types.TransactWriteItem{Put: &types.Put{
		TableName: aws.String(s.TableAudit), Item: item,
		ConditionExpression: aws.String("attribute_not_exists(pk)"), // 只增:同键永不覆盖
	}}
}

// Record 独立审计追加(参数更新等无伴随事务的场景)。
func (s *Server) Record(ctx context.Context, e auditEntry) error {
	tx := s.auditTx(types.TransactWriteItem{}, e, s.Now().Unix())
	_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{tx}})
	return err
}

// AuditList 按 pk 时间序返回审计链(需求 4.2)。pk 即完整分区键:业务审计传裸授权码,
// 账号审计传 adminAuditPrefix#username。循环翻页:单次 Query 1MB 截断会丢尾部。
func (s *Server) AuditList(ctx context.Context, pk string) ([]map[string]any, error) {
	out := make([]map[string]any, 0, 64)
	var start map[string]types.AttributeValue
	for pages := 0; pages < 100; pages++ { // 单授权码审计量级小;100 页上限防失控
		res, err := s.DB.Query(ctx, &dynamodb.QueryInput{
			TableName:              aws.String(s.TableAudit),
			KeyConditionExpression: aws.String("pk = :p"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":p": &types.AttributeValueMemberS{Value: pk},
			},
			ScanIndexForward:  aws.Bool(true),
			ExclusiveStartKey: start,
		})
		if err != nil {
			return nil, err
		}
		for _, it := range res.Items {
			m := map[string]any{}
			for k, v := range it {
				if sv, ok := v.(*types.AttributeValueMemberS); ok {
					m[k] = sv.Value
				}
			}
			out = append(out, m)
		}
		if len(res.LastEvaluatedKey) == 0 {
			break
		}
		start = res.LastEvaluatedKey
	}
	return out, nil
}

// 游标 = LastEvaluatedKey 的 JSON→base64url 无填充(属性带类型标签,N/S 不可混,
// 否则 ExclusiveStartKey 回传时类型不匹配被 DynamoDB 拒)。
// 无填充编码:带 '=' 的旧填充编码经管理端 URL 编码(%3D)+ 服务端原始 query 解析后会失配
// (审计发现 #7,>50 卡项目翻页全坏);decode 侧兼容旧游标。
func encodeCursor(key map[string]types.AttributeValue) (string, error) {
	flat := map[string]map[string]string{}
	for k, v := range key {
		switch t := v.(type) {
		case *types.AttributeValueMemberS:
			flat[k] = map[string]string{"S": t.Value}
		case *types.AttributeValueMemberN:
			flat[k] = map[string]string{"N": t.Value}
		default:
			return "", fmt.Errorf("游标含不支持的属性类型 %T", v)
		}
	}
	b, err := json.Marshal(flat)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func decodeCursor(s string) (map[string]types.AttributeValue, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		// 兼容旧格式(带 '=' 填充;客户端 URL 编码后服务端 parseQuery 已解码回 '=')
		b, err = base64.URLEncoding.DecodeString(s)
		if err != nil {
			return nil, err
		}
	}
	flat := map[string]map[string]string{}
	if err := json.Unmarshal(b, &flat); err != nil {
		return nil, err
	}
	key := map[string]types.AttributeValue{}
	for k, v := range flat {
		if sv, ok := v["S"]; ok {
			key[k] = &types.AttributeValueMemberS{Value: sv}
		} else if nv, ok := v["N"]; ok {
			key[k] = &types.AttributeValueMemberN{Value: nv}
		} else {
			return nil, fmt.Errorf("游标字段 %s 类型非法", k)
		}
	}
	return key, nil
}
