package core

import (
	"context"
	"errors"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// ratelimit.go 固定窗口限频:rl#<scope>#<id> 行,窗口计数 + TTL 自然过期;
// 连续失败锁(激活按 IP、/admin/* 按 IP,需求 5.6 + 防口令爆破)。

// Hit 固定窗口计数:windowSec 内第 n 次返回当前计数;超限由调用方判定。
// 行带 TTL(2 倍窗口)自然清理。
func (s *Server) Hit(ctx context.Context, scope, id string, windowSec int64) (int64, error) {
	now := s.Now().Unix()
	win := now / windowSec
	pk := "rl#" + scope + "#" + id
	res, err := s.DB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.TableCards),
		Key:       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pk}},
		// 新窗口重置计数:count 属于别的窗口则从 1 起
		UpdateExpression:    aws.String("SET win = :w, #ttl = :ttl ADD cnt :one"),
		ConditionExpression: aws.String("attribute_not_exists(pk) OR win = :w OR attribute_not_exists(win)"),
		ExpressionAttributeNames: map[string]string{
			"#ttl": "ttl", // ttl 是 DynamoDB 保留字
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":w":   &types.AttributeValueMemberN{Value: itoa(win)},
			":ttl": &types.AttributeValueMemberN{Value: itoa(now + windowSec*2)},
			":one": &types.AttributeValueMemberN{Value: "1"},
		},
		ReturnValues: types.ReturnValueAllNew,
	})
	if err != nil {
		// 窗口翻转(条件不满足):删除旧窗行后重试一次
		if _, ok := asCondFail(err); ok {
			if _, derr := s.DB.DeleteItem(ctx, &dynamodb.DeleteItemInput{
				TableName:           aws.String(s.TableCards),
				Key:                 map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pk}},
				ConditionExpression: aws.String("win <> :w"),
				ExpressionAttributeValues: map[string]types.AttributeValue{
					":w": &types.AttributeValueMemberN{Value: itoa(win)},
				},
			}); derr == nil {
				return s.Hit(ctx, scope, id, windowSec)
			}
			return 1, nil // 并发翻转竞态:按本窗口首次计
		}
		return 0, err
	}
	return attrN(res.Attributes, "cnt"), nil
}

// FailLock 连续失败锁:记录一次失败,达到 limit 返回锁定剩余秒(>0);
// 未达返回 0。成功路径调 ResetFail 清零。
func (s *Server) FailLock(ctx context.Context, scope, id string, limit, lockSec int64) (lockedFor int64, err error) {
	now := s.Now().Unix()
	pk := "rl#fail#" + scope + "#" + id
	res, err := s.DB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.TableCards),
		Key:       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pk}},
		UpdateExpression: aws.String(
			"SET locked_until = if_not_exists(locked_until, :zero), #ttl = :ttl ADD fails :one"),
		ExpressionAttributeNames: map[string]string{"#ttl": "ttl"},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":zero": &types.AttributeValueMemberN{Value: "0"},
			":ttl":  &types.AttributeValueMemberN{Value: itoa(now + lockSec*2)},
			":one":  &types.AttributeValueMemberN{Value: "1"},
		},
		ReturnValues: types.ReturnValueAllNew,
	})
	if err != nil {
		return 0, err
	}
	fails := attrN(res.Attributes, "fails")
	if fails >= limit {
		until := now + lockSec
		_, err = s.DB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName:                aws.String(s.TableCards),
			Key:                      map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pk}},
			UpdateExpression:         aws.String("SET locked_until = :u, fails = :zero, #ttl = :ttl"),
			ExpressionAttributeNames: map[string]string{"#ttl": "ttl"},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":u":    &types.AttributeValueMemberN{Value: itoa(until)},
				":zero": &types.AttributeValueMemberN{Value: "0"},
				":ttl":  &types.AttributeValueMemberN{Value: itoa(until + lockSec)},
			},
		})
		if err != nil {
			return 0, err
		}
		return lockSec, nil
	}
	return 0, nil
}

// LockedFor 查询锁定剩余秒(0=未锁)。
func (s *Server) LockedFor(ctx context.Context, scope, id string) (int64, error) {
	pk := "rl#fail#" + scope + "#" + id
	res, err := s.DB.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.TableCards),
		Key:       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pk}},
	})
	if err != nil || len(res.Item) == 0 {
		return 0, err
	}
	until := attrN(res.Item, "locked_until")
	if rem := until - s.Now().Unix(); rem > 0 {
		return rem, nil
	}
	return 0, nil
}

// ResetFail 成功路径清零失败计数。
func (s *Server) ResetFail(ctx context.Context, scope, id string) error {
	pk := "rl#fail#" + scope + "#" + id
	_, err := s.DB.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName: aws.String(s.TableCards),
		Key:       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pk}},
	})
	return err
}

func attrN(attrs map[string]types.AttributeValue, k string) int64 {
	if v, ok := attrs[k].(*types.AttributeValueMemberN); ok {
		n, _ := strconv.ParseInt(v.Value, 10, 64)
		return n
	}
	return 0
}

func asCondFail(err error) (types.AttributeValue, bool) {
	var tce *types.TransactionCanceledException
	if errors.As(err, &tce) {
		return nil, true
	}
	var ccf *types.ConditionalCheckFailedException
	if errors.As(err, &ccf) {
		return nil, true
	}
	return nil, false
}
