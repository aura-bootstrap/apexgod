package core

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// machine.go 绑定关系与 gen fencing:activate / verify / ban / unban / unbind。
// gen 仅服务端内部使用——activate/unbind 在事务里 ADD 并条件断言旧值,
// 防并发双击/并发激活漂移;verify 只读比对 machine_hash,不携带 gen(design 安全协议)。

// Activate 激活:状态机 + 事务条件写 + 每次重签 param_key(含同机幂等)。
// 返回新签发的 param_key(明文,经 HTTPS 回传一次)与到期时间。
func (s *Server) Activate(ctx context.Context, project string, a Auth, actor string) (paramKey []byte, expiresAt int64, err error) {
	c, err := s.getCard(ctx, project, a.CardKey)
	if err != nil {
		return nil, 0, err
	}
	if c == nil {
		return nil, 0, cerr(CodeCardNotFound, "卡密不存在,请核对后重试")
	}
	now := s.Now().Unix()

	switch c.Status {
	case StatusBanned:
		return nil, 0, cerr(CodeCardBanned, "该卡密已被停用,请联系客服")
	case StatusBound:
		if c.MachineHash != a.MachineHash {
			return nil, 0, cerr(CodeCardBoundOther, "该卡密已绑定其他电脑,请先在管理端解绑")
		}
		if c.ExpiresAt > 0 && c.ExpiresAt <= now {
			return nil, 0, cerr(CodeCardExpired, "卡密已到期,请联系续期")
		}
		// 同机幂等:仍重签 param_key(旧副本即刻作废)并条件断言 gen 未漂移
		pk, enc, err := s.reissueParamKey()
		if err != nil {
			return nil, 0, err
		}
		if err := s.txActivate(ctx, c, a, enc, now, c.ExpiresAt, actor, "activate-idempotent"); err != nil {
			return nil, 0, err
		}
		return pk, c.ExpiresAt, nil
	default: // inactive
		pk, enc, err := s.reissueParamKey()
		if err != nil {
			return nil, 0, err
		}
		expires := now + c.ValidDays*86400
		if err := s.txActivate(ctx, c, a, enc, now, expires, actor, "activate"); err != nil {
			return nil, 0, err
		}
		return pk, expires, nil
	}
}

func (s *Server) reissueParamKey() (plain []byte, enc string, err error) {
	plain, err = IssueParamKey()
	if err != nil {
		return nil, "", err
	}
	enc, err = SealWithMaster(s.MasterKey, plain)
	if err != nil {
		return nil, "", err
	}
	return plain, enc, nil
}

// txActivate 事务:条件断言旧 gen(并发双击仅一胜)+ 审计同事务。
func (s *Server) txActivate(ctx context.Context, c *Card, a Auth, paramKeyEnc string, now, expiresAt int64, actor, action string) error {
	upd := types.TransactWriteItem{Update: &types.Update{
		TableName: aws.String(s.TableCards),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: c.PK},
		},
		UpdateExpression: aws.String(
			"SET #st = :bound, machine_hash = :mh, gen = :newgen, activated_at = :t, expires_at = :e, " +
				"param_key_enc = :enc, gsi1pk = :g1"),
		ConditionExpression:      aws.String("gen = :oldgen"),
		ExpressionAttributeNames: map[string]string{"#st": "status"},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":bound":  &types.AttributeValueMemberS{Value: StatusBound},
			":mh":     &types.AttributeValueMemberS{Value: a.MachineHash},
			":newgen": &types.AttributeValueMemberN{Value: itoa(c.Gen + 1)},
			":oldgen": &types.AttributeValueMemberN{Value: itoa(c.Gen)},
			":t":      &types.AttributeValueMemberN{Value: itoa(now)},
			":e":      &types.AttributeValueMemberN{Value: itoa(expiresAt)},
			":enc":    &types.AttributeValueMemberS{Value: paramKeyEnc},
			":g1":     &types.AttributeValueMemberS{Value: projectOf(c.PK) + "#" + StatusBound},
		},
	}}
	aud := s.auditTx(types.TransactWriteItem{}, auditEntry{
		Actor: actor, Action: action, Project: projectOf(c.PK), CardKey: keyOf(c.PK),
		Detail: "machine=" + MaskMachine(a.MachineHash),
	}, now)
	_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{upd, aud}})
	if err != nil {
		var tce *types.TransactionCanceledException
		var ccf *types.ConditionalCheckFailedException
		if errors.As(err, &tce) || errors.As(err, &ccf) {
			// gen 漂移:并发激活另一台机器已胜
			return cerr(CodeCardBoundOther, "该卡密已绑定其他电脑,请先在管理端解绑")
		}
		return err
	}
	return nil
}

// Verify 轻量校验(轻量 Check 端点同路径):状态 + 机器 + 惰性过期;
// 更新 verify_count/last_verify_at(首验记 first_verify_at)。
func (s *Server) Verify(ctx context.Context, project string, a Auth) (*Card, error) {
	c, err := s.getCard(ctx, project, a.CardKey)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, cerr(CodeCardNotFound, "卡密不存在,请核对后重试")
	}
	if c.Status == StatusBanned {
		return nil, cerr(CodeCardBanned, "该卡密已被停用,请联系客服")
	}
	if c.Status != StatusBound {
		return nil, cerr(CodeCardNotFound, "卡密未激活,请先激活")
	}
	if c.MachineHash != a.MachineHash {
		return nil, cerr(CodeCardBoundOther, "该卡密已绑定其他电脑,请先在管理端解绑")
	}
	if c.Expired(s.Now()) {
		return nil, cerr(CodeCardExpired, "卡密已到期,请联系续期")
	}
	now := s.Now().Unix()
	_, err = s.DB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(s.TableCards),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: c.PK},
		},
		UpdateExpression: aws.String(
			"ADD verify_count :one SET last_verify_at = :t, first_verify_at = if_not_exists(first_verify_at, :t)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":one": &types.AttributeValueMemberN{Value: "1"},
			":t":   &types.AttributeValueMemberN{Value: itoa(now)},
		},
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Ban 封卡:任意状态可封;保留 machine_hash 供解封重算(需求 3.2)。
func (s *Server) Ban(ctx context.Context, project, key, reason, actor string) error {
	return s.cardOp(ctx, project, key, reason, actor, "ban",
		"#st <> :banned", // 幂等:已封再封拒绝
		"SET #st = :banned, gsi1pk = :g1",
		map[string]types.AttributeValue{
			":banned": &types.AttributeValueMemberS{Value: StatusBanned},
			":g1":     &types.AttributeValueMemberS{Value: project + "#" + StatusBanned},
		})
}

// Unban 解封:按当前字段重算状态(有绑定→bound,无绑定→inactive;过期惰性判定不动字段)。
func (s *Server) Unban(ctx context.Context, project, key, reason, actor string) error {
	c, err := s.GetCard(ctx, project, key)
	if err != nil {
		return err
	}
	if c.Status != StatusBanned {
		return cerr(CodeBadRequest, "卡密未处于封禁状态")
	}
	next := StatusInactive
	if c.MachineHash != "" {
		next = StatusBound
	}
	return s.cardOp(ctx, project, key, reason, actor, "unban",
		"#st = :banned",
		"SET #st = :next, gsi1pk = :g1",
		map[string]types.AttributeValue{
			":banned": &types.AttributeValueMemberS{Value: StatusBanned},
			":next":   &types.AttributeValueMemberS{Value: next},
			":g1":     &types.AttributeValueMemberS{Value: project + "#" + next},
		})
}

// Unbind 解绑:清 machine_hash + gen ADD 1 + unbind_count+1,回未激活(需求 3.3)。
// 下次激活走 inactive 分支重签 param_key,旧机 key 作废。
func (s *Server) Unbind(ctx context.Context, project, key, reason, actor string) error {
	return s.cardOp(ctx, project, key, reason, actor, "unbind",
		"#st = :bound",
		"SET #st = :inactive, gsi1pk = :g1 ADD gen :one, unbind_count :one REMOVE machine_hash, expires_at, activated_at, param_key_enc",
		map[string]types.AttributeValue{
			":bound":    &types.AttributeValueMemberS{Value: StatusBound},
			":inactive": &types.AttributeValueMemberS{Value: StatusInactive},
			":g1":       &types.AttributeValueMemberS{Value: project + "#" + StatusInactive},
			":one":      &types.AttributeValueMemberN{Value: "1"},
		})
}

// cardOp ban/unban/unbind 共用骨架:原因必填 + 条件写(防并发双击)+ 审计同事务。
func (s *Server) cardOp(ctx context.Context, project, key, reason, actor, action, cond, update string, vals map[string]types.AttributeValue) error {
	if reason == "" {
		return cerr(CodeBadRequest, "必须填写原因 reason")
	}
	pk := cardPK(project, key)
	aud := s.auditTx(types.TransactWriteItem{}, auditEntry{
		Actor: actor, Action: action, Project: project, CardKey: key, Reason: reason,
	}, s.Now().Unix())
	upd := types.TransactWriteItem{Update: &types.Update{
		TableName:                 aws.String(s.TableCards),
		Key:                       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: pk}},
		UpdateExpression:          aws.String(update),
		ConditionExpression:       aws.String(cond),
		ExpressionAttributeNames:  map[string]string{"#st": "status"},
		ExpressionAttributeValues: vals,
	}}
	_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{upd, aud}})
	if err != nil {
		var tce *types.TransactionCanceledException
		var ccf *types.ConditionalCheckFailedException
		if errors.As(err, &tce) || errors.As(err, &ccf) {
			return cerr(CodeBadRequest, "卡密当前状态不允许该操作(可能已被并发变更)")
		}
		return err
	}
	return nil
}

func itoa(v int64) string {
	av, _ := attributevalue.Marshal(v)
	return av.(*types.AttributeValueMemberN).Value
}

func projectOf(pk string) string {
	for i, r := range pk {
		if r == '#' {
			return pk[:i]
		}
	}
	return pk
}

func keyOf(pk string) string {
	for i, r := range pk {
		if r == '#' {
			return pk[i+1:]
		}
	}
	return pk
}
