package core

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// params.go 项目参数库:pk=project#__params__,version 自增 + payload 明文 JSON(仅服务端可见)。

// ParamsRow 参数库行。
type ParamsRow struct {
	Version int64           `json:"version"`
	Payload json.RawMessage `json:"payload"`
}

// GetParams 读参数库;未配置返回 CodeNoParams(提示管理员先配参数,任务 4.4)。
func (s *Server) GetParams(ctx context.Context, project string) (*ParamsRow, error) {
	res, err := s.DB.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.TableCards),
		Key:       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: project + "#__params__"}},
	})
	if err != nil {
		return nil, err
	}
	if len(res.Item) == 0 {
		return nil, cerr(CodeNoParams, "该项目尚未配置核心参数,请联系管理员")
	}
	row := &ParamsRow{}
	row.Version = attrN(res.Item, "version")
	if v, ok := res.Item["payload"].(*types.AttributeValueMemberS); ok {
		row.Payload = json.RawMessage(v.Value)
	}
	return row, nil
}

// PutParams 全量替换 + 版本自增(条件断言旧版本防并发覆盖)+ 审计。
func (s *Server) PutParams(ctx context.Context, project string, payload json.RawMessage, actor string) (int64, error) {
	trimmed := bytes.TrimSpace(payload)
	if !json.Valid(trimmed) || len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, cerr(CodeBadRequest, "payload 须为合法 JSON 对象")
	}
	cur, err := s.GetParams(ctx, project)
	version := int64(1)
	cond := "attribute_not_exists(pk)"
	vals := map[string]types.AttributeValue{}
	if err == nil && cur != nil {
		version = cur.Version + 1
		cond = "version = :oldv"
		vals[":oldv"] = &types.AttributeValueMemberN{Value: itoa(cur.Version)}
	} else if err != nil {
		if ce, ok := err.(*codedError); !ok || ce.code != CodeNoParams {
			return 0, err
		}
	}
	vals[":v"] = &types.AttributeValueMemberN{Value: itoa(version)}
	vals[":p"] = &types.AttributeValueMemberS{Value: string(payload)}

	upd := types.TransactWriteItem{Update: &types.Update{
		TableName:                 aws.String(s.TableCards),
		Key:                       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: project + "#__params__"}},
		UpdateExpression:          aws.String("SET version = :v, payload = :p"),
		ConditionExpression:       aws.String(cond),
		ExpressionAttributeValues: vals,
	}}
	aud := s.auditTx(types.TransactWriteItem{}, auditEntry{
		Actor: actor, Action: "params_update", Project: project, CardKey: "__params__",
		Detail: "version=" + itoa(version),
	}, s.Now().Unix())
	_, err = s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{upd, aud}})
	if err != nil {
		if _, ok := asCondFail(err); ok {
			return 0, cerr(CodeServerBusy, "参数库被并发更新,请重试")
		}
		return 0, err
	}
	return version, nil
}
