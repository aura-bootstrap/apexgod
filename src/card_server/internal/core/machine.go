package core

import (
	"context"
	"crypto/hmac"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// machine.go 绑定关系与 gen fencing:activate / verify / ban / unban / unbind。
// gen 仅服务端内部使用——activate/unbind/ban/unban 在事务里推进并条件断言旧值,
// 防并发双击/并发激活漂移/封禁竞态;verify 只读比对 machine_hash,不携带 gen(design 安全协议)。

// ActivateResult 激活出参。ParamKey 为本次签发的 param_key(base64):
// Wrapped=false 明文(新激活,经 HTTPS 回传一次);
// Wrapped=true 用旧 param_key 封装的密文(同机幂等重激活,客户端本地解封)。
type ActivateResult struct {
	ParamKey  string
	Wrapped   bool
	ExpiresAt int64
}

// Activate 激活:状态机 + 事务条件写 + 每次重签 param_key。
// 同机幂等重激活必须持有当前 param_key 出证明(Proof):无证明/证明不符一律 CARD_BOUND_OTHER
// 且不轮换(防 DoS)——仅凭授权码+机器码既夺不了号也换不掉别人的 key;
// 本地授权文件丢失的恢复路径 = 管理端解绑后按新授权码激活。
func (s *Server) Activate(ctx context.Context, project string, a Auth, actor string) (*ActivateResult, error) {
	c, err := s.getCard(ctx, project, a.CardKey, true)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, cerr(CodeCardNotFound, "授权码不存在,请核对后重试")
	}
	now := s.Now().Unix()

	switch c.Status {
	case StatusBanned:
		return nil, cerr(CodeCardBanned, "该授权码已被停用,请联系客服")
	case StatusBound:
		if c.MachineHash != a.MachineHash {
			return nil, cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
		}
		if c.ExpiresAt > 0 && c.ExpiresAt <= now {
			return nil, cerr(CodeCardExpired, "授权码已到期,请联系续期")
		}
		// 同机幂等:校验持有证明(对当前 param_key 的 HMAC),通过才重签;
		// 新 key 用旧 key 封装回传,链路与落库均无明文(除首次激活)。
		cur, err := OpenWithMaster(s.MasterKey, c.ParamKeyEnc)
		if err != nil {
			return nil, err
		}
		defer ZeroizeBytes(cur)
		want := ReactivateProof(cur, project, a.CardKey, a.MachineHash, a.TS, a.Nonce)
		if a.Proof == "" || !hmac.Equal([]byte(a.Proof), []byte(want)) {
			return nil, cerr(CodeCardBoundOther, "授权凭据校验失败;若本机授权数据已丢失,请联系发行方解绑后重新激活")
		}
		pk, enc, err := s.reissueParamKey()
		if err != nil {
			return nil, err
		}
		wrapped, err := WrapParamKey(cur, pk, WrapAAD(a.CardKey, a.Nonce))
		ZeroizeBytes(pk)
		if err != nil {
			return nil, err
		}
		if err := s.txActivate(ctx, c, a, enc, now, c.ExpiresAt, actor, "activate-idempotent", StatusBound); err != nil {
			return nil, err
		}
		return &ActivateResult{ParamKey: wrapped, Wrapped: true, ExpiresAt: c.ExpiresAt}, nil
	default: // inactive
		pk, enc, err := s.reissueParamKey()
		if err != nil {
			return nil, err
		}
		expires := now + c.ValidDays*86400
		if err := s.txActivate(ctx, c, a, enc, now, expires, actor, "activate", StatusInactive); err != nil {
			ZeroizeBytes(pk)
			return nil, err
		}
		res := &ActivateResult{ParamKey: b64(pk), Wrapped: false, ExpiresAt: expires}
		ZeroizeBytes(pk)
		return res, nil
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

// txActivate 事务:条件断言旧 gen + 旧状态(并发双击仅一胜,封禁竞态不漂移)+ 审计同事务。
// expectStatus 为进入分支时读到的状态(bound=幂等 / inactive=新激活),落库前被并发变更即拒。
func (s *Server) txActivate(ctx context.Context, c *Card, a Auth, paramKeyEnc string, now, expiresAt int64, actor, action, expectStatus string) error {
	detail := "machine=" + MaskMachine(a.MachineHash)
	if a.Degraded {
		detail += " degraded=true"
	}
	if a.VMHint {
		detail += " vm_hint=true"
	}
	upd := types.TransactWriteItem{Update: &types.Update{
		TableName: aws.String(s.TableCards),
		Key: map[string]types.AttributeValue{
			"pk": &types.AttributeValueMemberS{Value: c.PK},
		},
		UpdateExpression: aws.String(
			"SET #st = :bound, machine_hash = :mh, gen = :newgen, activated_at = :t, expires_at = :e, " +
				"param_key_enc = :enc, gsi1pk = :g1, degraded = :deg, vm_hint = :vmh"),
		ConditionExpression:      aws.String("gen = :oldgen AND #st = :expect"),
		ExpressionAttributeNames: map[string]string{"#st": "status"},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":bound":  &types.AttributeValueMemberS{Value: StatusBound},
			":expect": &types.AttributeValueMemberS{Value: expectStatus},
			":mh":     &types.AttributeValueMemberS{Value: a.MachineHash},
			":newgen": &types.AttributeValueMemberN{Value: itoa(c.Gen + 1)},
			":oldgen": &types.AttributeValueMemberN{Value: itoa(c.Gen)},
			":t":      &types.AttributeValueMemberN{Value: itoa(now)},
			":e":      &types.AttributeValueMemberN{Value: itoa(expiresAt)},
			":enc":    &types.AttributeValueMemberS{Value: paramKeyEnc},
			":g1":     &types.AttributeValueMemberS{Value: projectOf(c.PK) + "#" + StatusBound},
			":deg":    &types.AttributeValueMemberBOOL{Value: a.Degraded},
			":vmh":    &types.AttributeValueMemberBOOL{Value: a.VMHint},
		},
	}}
	aud := s.auditTx(types.TransactWriteItem{}, auditEntry{
		Actor: actor, Action: action, Project: projectOf(c.PK), CardKey: keyOf(c.PK),
		Detail: detail,
	}, now)
	_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{upd, aud}})
	if err != nil {
		var tce *types.TransactionCanceledException
		var ccf *types.ConditionalCheckFailedException
		if errors.As(err, &tce) || errors.As(err, &ccf) {
			// gen 漂移:并发激活另一台机器已胜
			return cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
		}
		return err
	}
	return nil
}

// Verify 轻量校验(轻量 Check 端点同路径):状态 + 机器 + 惰性过期;
// 更新 verify_count/last_verify_at(首验记 first_verify_at)。
// 一致性读:封禁/解绑即时生效,不接受最终一致读下的秒级窗口。
func (s *Server) Verify(ctx context.Context, project string, a Auth) (*Card, error) {
	c, err := s.getCard(ctx, project, a.CardKey, true)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, cerr(CodeCardNotFound, "授权码不存在,请核对后重试")
	}
	if c.Status == StatusBanned {
		return nil, cerr(CodeCardBanned, "该授权码已被停用,请联系客服")
	}
	if c.Status != StatusBound {
		return nil, cerr(CodeCardNotFound, "授权码未激活,请先激活")
	}
	if c.MachineHash != a.MachineHash {
		return nil, cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
	}
	if c.Expired(s.Now()) {
		return nil, cerr(CodeCardExpired, "授权码已到期,请联系续期")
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

// Ban 封禁:任意状态可封;保留 machine_hash 供解封重算(需求 3.2)。
// 推进 gen:封禁后并发的 activate 事务(基于旧 gen 读出)必然条件失败,不得静默写回 bound。
func (s *Server) Ban(ctx context.Context, project, key, reason, actor string) error {
	return s.cardOp(ctx, project, key, reason, actor, "ban",
		"#st <> :banned", // 幂等:已封再封拒绝
		"SET #st = :banned, gsi1pk = :g1 ADD gen :one",
		map[string]types.AttributeValue{
			":banned": &types.AttributeValueMemberS{Value: StatusBanned},
			":g1":     &types.AttributeValueMemberS{Value: project + "#" + StatusBanned},
			":one":    &types.AttributeValueMemberN{Value: "1"},
		})
}

// Unban 解封:按当前字段重算状态(有绑定→bound,无绑定→inactive;过期惰性判定不动字段)。
// 同样推进 gen(gen 不复用,读旧值的并发写永远失败)。
func (s *Server) Unban(ctx context.Context, project, key, reason, actor string) error {
	c, err := s.GetCard(ctx, project, key)
	if err != nil {
		return err
	}
	if c.Status != StatusBanned {
		return cerr(CodeBadRequest, "授权码未处于封禁状态")
	}
	next := StatusInactive
	if c.MachineHash != "" {
		next = StatusBound
	}
	return s.cardOp(ctx, project, key, reason, actor, "unban",
		"#st = :banned",
		"SET #st = :next, gsi1pk = :g1 ADD gen :one",
		map[string]types.AttributeValue{
			":banned": &types.AttributeValueMemberS{Value: StatusBanned},
			":next":   &types.AttributeValueMemberS{Value: next},
			":g1":     &types.AttributeValueMemberS{Value: project + "#" + next},
			":one":    &types.AttributeValueMemberN{Value: "1"},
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
// 统一断言 attribute_exists(pk):Update 对不存在的键会凭空建行,先拒为敬。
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
		ConditionExpression:       aws.String("attribute_exists(pk) AND (" + cond + ")"),
		ExpressionAttributeNames:  map[string]string{"#st": "status"},
		ExpressionAttributeValues: vals,
	}}
	_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{upd, aud}})
	if err != nil {
		if _, ok := asCondFail(err); ok {
			return cerr(CodeBadRequest, "授权码不存在或当前状态不允许该操作(可能已被并发变更)")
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
