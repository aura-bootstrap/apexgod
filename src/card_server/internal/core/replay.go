package core

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// replay.go 防重放:ts 偏差 ±300s + nonce 条件写入(pk 带 project 前缀,TTL 10min)。
// 所有带 auth 的请求(activate/verify/verify-task)都过此道。
//
// 不变量:nonceTTLSec ≥ 2×tsSkewSec(600 = 2×300)。ts 在窗内的请求其 nonce 行
// 必须活过整个可接受时间窗,否则旧 nonce 行过期后同 (ts,nonce) 可二次通过。

const (
	tsSkewSec   = 300
	nonceTTLSec = 600 // 不许小于 2×tsSkewSec
)

// CheckTS ts 窗判定(无状态,不落库)。HandleRequest 在任何 DDB 写之前先过这道。
func (s *Server) CheckTS(a Auth) error {
	now := s.Now().Unix()
	if a.TS < now-tsSkewSec || a.TS > now+tsSkewSec {
		return cerr(CodeTSSkew, "请求时间偏差过大,请校准系统时间后重试")
	}
	return nil
}

// CheckNonce nonce 条件写烧写:已存在即 REPLAY。须在限频之后、业务副作用之前调用。
func (s *Server) CheckNonce(ctx context.Context, project string, a Auth) error {
	if a.Nonce == "" || len(a.Nonce) > 64 {
		return cerr(CodeBadRequest, "nonce 缺失或非法")
	}
	now := s.Now().Unix()
	_, err := s.DB.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(s.TableCards),
		Item: map[string]types.AttributeValue{
			"pk":  &types.AttributeValueMemberS{Value: project + "#nonce#" + a.Nonce},
			"ttl": &types.AttributeValueMemberN{Value: itoa(now + nonceTTLSec)},
		},
		ConditionExpression: aws.String("attribute_not_exists(pk)"),
	})
	if err != nil {
		var ccf *types.ConditionalCheckFailedException
		if errors.As(err, &ccf) {
			return cerr(CodeReplay, "请求已使用(疑似重放),请重新发起")
		}
		return err
	}
	return nil
}

// CheckReplay ts 与 nonce 双重判定;通过则 nonce 落库(条件写,已存在即 REPLAY)。
func (s *Server) CheckReplay(ctx context.Context, project string, a Auth) error {
	if err := s.CheckTS(a); err != nil {
		return err
	}
	return s.CheckNonce(ctx, project, a)
}
