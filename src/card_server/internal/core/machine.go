package core

import (
	"context"
	"crypto/hmac"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// machine.go 绑定关系与 gen fencing:activate / verify / ban / unban / unbind。
// gen 仅服务端内部使用——activate/unbind/ban/unban 在事务里推进并条件断言旧值,
// 防并发双击/并发激活漂移/封禁竞态;verify 按协议校验旧 machine_hash 或设备身份。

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
func (s *Server) Activate(ctx context.Context, a Auth, actor string) (*ActivateResult, error) {
	c, err := s.getCard(ctx, a.CardKey, true)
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
		if c.ExpiresAt > 0 && c.ExpiresAt <= now {
			return nil, cerr(CodeCardExpired, "授权码已到期,请联系续期")
		}
		if c.DeviceVersion == 1 {
			fps, err := verifyDeviceProof(a, "activate", nil, c.DevicePublicKey, false)
			if err != nil {
				return nil, err
			}
			if !strings.EqualFold(c.DeviceID, a.DeviceID) {
				return nil, cerr(CodeDeviceProofInvalid, "device_id 与已绑定设备不符")
			}
			if !hardwareIntersects(c.HardwareFingerprints, fps) {
				return nil, cerr(CodeHardwareMismatch, "当前硬件与已绑定设备不匹配")
			}
			a.HardwareFingerprints = fps
			a.DeviceID = c.DeviceID
			a.DevicePublicKey = c.DevicePublicKey
		} else {
			if !strings.EqualFold(c.MachineHash, a.MachineHash) {
				return nil, cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
			}
			if a.DeviceVersion == 1 {
				return nil, cerr(CodeDeviceMigrationConflict, "已绑定旧卡须通过 migrate-device 迁移设备身份")
			}
		}
		// 同机幂等仍使用冻结的 ReactivateProof；设备卡在此前额外校验签名和硬件。
		cur, err := OpenWithMaster(s.MasterKey, c.ParamKeyEnc)
		if err != nil {
			return nil, err
		}
		defer ZeroizeBytes(cur)
		want := ReactivateProof(cur, a.CardKey, a.MachineHash, a.TS, a.Nonce)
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
		if a.DeviceVersion == 1 {
			fps, err := verifyDeviceProof(a, "activate", nil, "", true)
			if err != nil {
				return nil, err
			}
			pub, _ := parseDevicePublicKey(a.DevicePublicKey)
			a.DevicePublicKey = b64(pub)
			a.DeviceID = DeviceIDForPublicKey(pub)
			a.HardwareFingerprints = fps
		}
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

// MigrateDevice 为已绑定旧卡原位补充稳定设备身份。该事务不修改现有 param_key、
// 到期时间、激活时间或 legacy machine_hash。
func (s *Server) MigrateDevice(ctx context.Context, a Auth, actor string) (*Card, error) {
	c, err := s.getCard(ctx, a.CardKey, true)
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
		return nil, cerr(CodeCardNotFound, "授权码未激活,无法迁移设备身份")
	}
	if c.Expired(s.Now()) {
		return nil, cerr(CodeCardExpired, "授权码已到期,请联系续期")
	}
	alreadyMigrated := c.DeviceID != "" || c.DeviceVersion == 1
	if alreadyMigrated {
		if c.DeviceVersion != 1 || !strings.EqualFold(c.DeviceID, a.DeviceID) {
			return nil, cerr(CodeDeviceMigrationConflict, "该授权码已绑定其他设备身份")
		}
		fps, err := verifyDeviceProof(a, "migrate-device", nil, c.DevicePublicKey, false)
		if err != nil {
			return nil, err
		}
		if !hardwareIntersects(c.HardwareFingerprints, fps) {
			return nil, cerr(CodeHardwareMismatch, "当前硬件与历史硬件无同类型匹配")
		}
		a.DevicePublicKey = c.DevicePublicKey
		a.DeviceID = c.DeviceID
		a.HardwareFingerprints = fps
	} else {
		if !strings.EqualFold(c.MachineHash, a.MachineHash) {
			return nil, cerr(CodeCardBoundOther, "该授权码已绑定其他电脑")
		}
		fps, err := verifyDeviceProof(a, "migrate-device", nil, "", true)
		if err != nil {
			return nil, err
		}
		pub, err := parseDevicePublicKey(a.DevicePublicKey)
		if err != nil {
			return nil, err
		}
		a.DevicePublicKey = b64(pub)
		a.DeviceID = DeviceIDForPublicKey(pub)
		a.HardwareFingerprints = fps
	}
	cur, err := OpenWithMaster(s.MasterKey, c.ParamKeyEnc)
	if err != nil {
		return nil, err
	}
	defer ZeroizeBytes(cur)
	transcript, err := DeviceMigrationTranscript(a.CardKey, a.MachineHash, a.DeviceID, a.HardwareFingerprints, a.TS, a.Nonce, a.DevicePublicKey)
	if err != nil {
		return nil, err
	}
	want := DeviceMigrationProof(cur, transcript)
	if a.MigrationProof == "" {
		return nil, cerr(CodeDeviceProofRequired, "设备迁移需要当前授权凭据证明")
	}
	proof, err := normalizeHexSHA256(a.MigrationProof)
	if err != nil || !hmac.Equal([]byte(proof), []byte(want)) {
		return nil, cerr(CodeDeviceProofInvalid, "设备迁移持有证明校验失败")
	}
	if alreadyMigrated {
		return c, nil
	}
	fingerprints, err := attributevalue.Marshal(a.HardwareFingerprints)
	if err != nil {
		return nil, err
	}
	now := s.Now().Unix()
	upd := types.TransactWriteItem{Update: &types.Update{
		TableName:                aws.String(s.TableCards),
		Key:                      map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: c.PK}},
		UpdateExpression:         aws.String("SET device_id = :did, device_public_key = :dpk, device_version = :dv, hardware_fingerprints = :hfp, hardware_updated_at = :now, device_migrated_at = :now"),
		ConditionExpression:      aws.String("gen = :gen AND #st = :bound AND machine_hash = :mh AND attribute_not_exists(device_id)"),
		ExpressionAttributeNames: map[string]string{"#st": "status"},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":did":   &types.AttributeValueMemberS{Value: a.DeviceID},
			":dpk":   &types.AttributeValueMemberS{Value: a.DevicePublicKey},
			":dv":    &types.AttributeValueMemberN{Value: "1"},
			":hfp":   fingerprints,
			":now":   &types.AttributeValueMemberN{Value: itoa(now)},
			":gen":   &types.AttributeValueMemberN{Value: itoa(c.Gen)},
			":bound": &types.AttributeValueMemberS{Value: StatusBound},
			":mh":    &types.AttributeValueMemberS{Value: c.MachineHash},
		},
	}}
	aud := s.auditTx(types.TransactWriteItem{}, auditEntry{
		Actor: actor, Action: "migrate-device", CardKey: c.PK,
		Detail: "machine=" + MaskMachine(c.MachineHash) + " device=" + MaskMachine(a.DeviceID),
	}, now)
	_, err = s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{upd, aud}})
	if err != nil {
		if _, ok := asCondFail(err); ok {
			return nil, cerr(CodeDeviceMigrationConflict, "设备迁移与其他状态变更冲突,请重试")
		}
		return nil, err
	}
	c.DeviceID = a.DeviceID
	c.DevicePublicKey = a.DevicePublicKey
	c.DeviceVersion = 1
	c.HardwareFingerprints = a.HardwareFingerprints
	c.HardwareUpdatedAt = now
	c.DeviceMigratedAt = now
	return c, nil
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
	update := "SET #st = :bound, machine_hash = :mh, gen = :newgen, activated_at = :t, expires_at = :e, " +
		"param_key_enc = :enc, gsi1pk = :g1, degraded = :deg, vm_hint = :vmh"
	condition := "gen = :oldgen AND #st = :expect"
	values := map[string]types.AttributeValue{
		":bound":  &types.AttributeValueMemberS{Value: StatusBound},
		":expect": &types.AttributeValueMemberS{Value: expectStatus},
		":mh":     &types.AttributeValueMemberS{Value: a.MachineHash},
		":newgen": &types.AttributeValueMemberN{Value: itoa(c.Gen + 1)},
		":oldgen": &types.AttributeValueMemberN{Value: itoa(c.Gen)},
		":t":      &types.AttributeValueMemberN{Value: itoa(now)},
		":e":      &types.AttributeValueMemberN{Value: itoa(expiresAt)},
		":enc":    &types.AttributeValueMemberS{Value: paramKeyEnc},
		":g1":     &types.AttributeValueMemberS{Value: StatusBound},
		":deg":    &types.AttributeValueMemberBOOL{Value: a.Degraded},
		":vmh":    &types.AttributeValueMemberBOOL{Value: a.VMHint},
	}
	if a.DeviceVersion == 1 {
		fingerprints, err := attributevalue.Marshal(a.HardwareFingerprints)
		if err != nil {
			return err
		}
		update += ", device_id = :did, device_public_key = :dpk, device_version = :dv, hardware_fingerprints = :hfp, hardware_updated_at = :t"
		values[":did"] = &types.AttributeValueMemberS{Value: a.DeviceID}
		values[":dpk"] = &types.AttributeValueMemberS{Value: a.DevicePublicKey}
		values[":dv"] = &types.AttributeValueMemberN{Value: "1"}
		values[":hfp"] = fingerprints
		detail += " device=" + MaskMachine(a.DeviceID)
		if expectStatus == StatusBound {
			condition += " AND device_id = :did"
		} else {
			condition += " AND attribute_not_exists(device_id)"
		}
	}
	upd := types.TransactWriteItem{Update: &types.Update{
		TableName:                 aws.String(s.TableCards),
		Key:                       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: c.PK}},
		UpdateExpression:          aws.String(update),
		ConditionExpression:       aws.String(condition),
		ExpressionAttributeNames:  map[string]string{"#st": "status"},
		ExpressionAttributeValues: values,
	}}
	aud := s.auditTx(types.TransactWriteItem{}, auditEntry{
		Actor: actor, Action: action, CardKey: c.PK, Detail: detail,
	}, now)
	_, err := s.DB.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{upd, aud}})
	if err != nil {
		var tce *types.TransactionCanceledException
		var ccf *types.ConditionalCheckFailedException
		if errors.As(err, &tce) || errors.As(err, &ccf) {
			return cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
		}
		return err
	}
	return nil
}

// Verify 保留公开的轻量 verify 入口；verify-task 通过 verifyAction 绑定其真实 action/task_info。
func (s *Server) Verify(ctx context.Context, a Auth) (*Card, error) {
	return s.verifyAction(ctx, a, "verify", nil)
}

func (s *Server) verifyAction(ctx context.Context, a Auth, action string, taskInfo []byte) (*Card, error) {
	c, err := s.getCard(ctx, a.CardKey, true)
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
	if c.Expired(s.Now()) {
		return nil, cerr(CodeCardExpired, "授权码已到期,请联系续期")
	}

	now := s.Now().Unix()
	update := "ADD verify_count :one SET last_verify_at = :t, first_verify_at = if_not_exists(first_verify_at, :t)"
	condition := "#st = :bound AND gen = :gen"
	values := map[string]types.AttributeValue{
		":one":   &types.AttributeValueMemberN{Value: "1"},
		":t":     &types.AttributeValueMemberN{Value: itoa(now)},
		":bound": &types.AttributeValueMemberS{Value: StatusBound},
		":gen":   &types.AttributeValueMemberN{Value: itoa(c.Gen)},
	}
	if c.DeviceVersion == 1 {
		fps, err := verifyDeviceProof(a, action, taskInfo, c.DevicePublicKey, false)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(c.DeviceID, a.DeviceID) {
			return nil, cerr(CodeDeviceProofInvalid, "device_id 与已绑定设备不符")
		}
		if !hardwareIntersects(c.HardwareFingerprints, fps) {
			return nil, cerr(CodeHardwareMismatch, "当前硬件与历史硬件无同类型匹配")
		}
		fingerprints, err := attributevalue.Marshal(fps)
		if err != nil {
			return nil, err
		}
		update += ", hardware_fingerprints = :hfp, hardware_updated_at = :t"
		condition += " AND device_id = :did"
		values[":did"] = &types.AttributeValueMemberS{Value: c.DeviceID}
		values[":hfp"] = fingerprints
	} else {
		if !strings.EqualFold(c.MachineHash, a.MachineHash) {
			return nil, cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
		}
		condition += " AND machine_hash = :mh"
		values[":mh"] = &types.AttributeValueMemberS{Value: c.MachineHash}
	}
	_, err = s.DB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(s.TableCards),
		Key:                       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: c.PK}},
		UpdateExpression:          aws.String(update),
		ConditionExpression:       aws.String(condition),
		ExpressionAttributeNames:  map[string]string{"#st": "status"},
		ExpressionAttributeValues: values,
	})
	if err != nil {
		if _, ok := asCondFail(err); ok {
			return nil, cerr(CodeDeviceMigrationConflict, "授权状态已被并发变更,请重试")
		}
		return nil, err
	}
	return c, nil
}

// Ban 封禁:任意状态可封;保留 machine_hash 供解封重算(需求 3.2)。
// 推进 gen:封禁后并发的 activate 事务(基于旧 gen 读出)必然条件失败,不得静默写回 bound。
func (s *Server) Ban(ctx context.Context, key, reason, actor string) error {
	return s.cardOp(ctx, key, reason, actor, "ban",
		"#st <> :banned", // 幂等:已封再封拒绝
		"SET #st = :banned, gsi1pk = :g1 ADD gen :one",
		map[string]types.AttributeValue{
			":banned": &types.AttributeValueMemberS{Value: StatusBanned},
			":g1":     &types.AttributeValueMemberS{Value: StatusBanned},
			":one":    &types.AttributeValueMemberN{Value: "1"},
		})
}

// Unban 解封:按当前字段重算状态(有绑定→bound,无绑定→inactive;过期惰性判定不动字段)。
// 同样推进 gen(gen 不复用,读旧值的并发写永远失败)。
func (s *Server) Unban(ctx context.Context, key, reason, actor string) error {
	c, err := s.GetCard(ctx, key)
	if err != nil {
		return err
	}
	if c.Status != StatusBanned {
		return cerr(CodeBadRequest, "授权码未处于封禁状态")
	}
	next := StatusInactive
	if c.MachineHash != "" || c.DeviceID != "" {
		next = StatusBound
	}
	return s.cardOp(ctx, key, reason, actor, "unban",
		"#st = :banned",
		"SET #st = :next, gsi1pk = :g1 ADD gen :one",
		map[string]types.AttributeValue{
			":banned": &types.AttributeValueMemberS{Value: StatusBanned},
			":next":   &types.AttributeValueMemberS{Value: next},
			":g1":     &types.AttributeValueMemberS{Value: next},
			":one":    &types.AttributeValueMemberN{Value: "1"},
		})
}

// Unbind 解绑:清 machine_hash + gen ADD 1 + unbind_count+1,回未激活(需求 3.3)。
// 下次激活走 inactive 分支重签 param_key,旧机 key 作废。
func (s *Server) Unbind(ctx context.Context, key, reason, actor string) error {
	return s.cardOp(ctx, key, reason, actor, "unbind",
		"#st = :bound",
		"SET #st = :inactive, gsi1pk = :g1 ADD gen :one, unbind_count :one REMOVE machine_hash, expires_at, activated_at, param_key_enc, device_id, device_public_key, device_version, hardware_fingerprints, hardware_updated_at, device_migrated_at",
		map[string]types.AttributeValue{
			":bound":    &types.AttributeValueMemberS{Value: StatusBound},
			":inactive": &types.AttributeValueMemberS{Value: StatusInactive},
			":g1":       &types.AttributeValueMemberS{Value: StatusInactive},
			":one":      &types.AttributeValueMemberN{Value: "1"},
		})
}

// cardOp ban/unban/unbind 共用骨架:原因必填 + 条件写(防并发双击)+ 审计同事务。
// 统一断言 attribute_exists(pk):Update 对不存在的键会凭空建行,先拒为敬。
func (s *Server) cardOp(ctx context.Context, key, reason, actor, action, cond, update string, vals map[string]types.AttributeValue) error {
	if reason == "" {
		return cerr(CodeBadRequest, "必须填写原因 reason")
	}
	aud := s.auditTx(types.TransactWriteItem{}, auditEntry{
		Actor: actor, Action: action, CardKey: key, Reason: reason,
	}, s.Now().Unix())
	upd := types.TransactWriteItem{Update: &types.Update{
		TableName:                 aws.String(s.TableCards),
		Key:                       map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: key}},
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
