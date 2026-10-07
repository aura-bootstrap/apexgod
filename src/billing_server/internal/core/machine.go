package core

import (
	"context"
	"crypto/hmac"
	"strings"
)

// machine.go 绑定关系与整值 CAS:activate / verify / ban / unban / unbind。
// 单表 redimo 后不再有事务与 gen 条件断言:所有状态迁移先读后写,
// 任何并发改动都会改变整值字节使 SETCAS 陈旧写失败(等价/强于原 gen 多属性条件),
// 前置条件(状态/机器码/device 匹配)在读后于应用侧校验;gen 仍随迁移推进,供观测与审计对照。

// ActivateResult 激活出参。ParamKey 为本次签发的 param_key(base64):
// Wrapped=false 明文(新激活,经 HTTPS 回传一次);
// Wrapped=true 用旧 param_key 封装的密文(同机幂等重激活,客户端本地解封)。
type ActivateResult struct {
	ParamKey  string
	Wrapped   bool
	ExpiresAt int64
}

// Activate 激活:状态机 + 整值 CAS + 每次重签 param_key。
// 同机幂等重激活必须持有当前 param_key 出证明(Proof):无证明/证明不符一律 CARD_BOUND_OTHER
// 且不轮换(防 DoS)——仅凭授权码+机器码既夺不了号也换不掉别人的 key;
// 本地授权文件丢失的恢复路径 = 管理端解绑后按新授权码激活。
func (s *Server) Activate(ctx context.Context, a Auth, actor string) (*ActivateResult, error) {
	c, err := s.store.getCard(ctx, a.CardKey)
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
		if err := s.casActivate(ctx, c, a, enc, now, c.ExpiresAt, actor, "activate-idempotent"); err != nil {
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
		// 时长从首次绑定起算:ExpiresAt>0 说明绑过又被解绑(换机),沿用原到期时间,
		// 不按 ValidDays 重算;已到期则拒绝,须续期。ExpiresAt==0 才是全新卡首激活。
		expires := now + c.ValidDays*86400
		if c.ExpiresAt > 0 {
			if c.ExpiresAt <= now {
				return nil, cerr(CodeCardExpired, "授权码已到期,请联系续期")
			}
			expires = c.ExpiresAt
		}
		pk, enc, err := s.reissueParamKey()
		if err != nil {
			return nil, err
		}
		if err := s.casActivate(ctx, c, a, enc, now, expires, actor, "activate"); err != nil {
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

// MigrateDevice 为已绑定旧卡原位补充稳定设备身份。不修改现有 param_key、
// 到期时间、激活时间或 legacy machine_hash。
func (s *Server) MigrateDevice(ctx context.Context, a Auth, actor string) (*Card, error) {
	c, err := s.store.getCard(ctx, a.CardKey)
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
		return nil, cerr(CodeCardNotActivated, "授权码未激活,无法迁移设备身份")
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
	now := s.Now().Unix()
	ok, err := s.store.casCard(ctx, c, func(n *Card) {
		n.DeviceID = a.DeviceID
		n.DevicePublicKey = a.DevicePublicKey
		n.DeviceVersion = 1
		n.HardwareFingerprints = a.HardwareFingerprints
		n.HardwareUpdatedAt = now
		n.DeviceMigratedAt = now
	})
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, cerr(CodeDeviceMigrationConflict, "设备迁移与其他状态变更冲突,请重试")
	}
	s.appendAuditLog(ctx, c.PK, auditEntry{
		Actor: actor, Action: "migrate-device", CardKey: c.PK,
		Detail: "machine=" + MachineLabel(c.MachineHash) + " device=" + MachineLabel(a.DeviceID),
	})
	c.DeviceID = a.DeviceID
	c.DevicePublicKey = a.DevicePublicKey
	c.DeviceVersion = 1
	c.HardwareFingerprints = a.HardwareFingerprints
	c.HardwareUpdatedAt = now
	c.DeviceMigratedAt = now
	return c, nil
}

// casActivate 激活写:整值 CAS(读到的 c 为基线,并发双击仅一胜,封禁竞态不漂移)+ 审计随后追加。
// 分支前置状态(bound=幂等 / inactive=新激活)由调用方在读后校验,落库前任何并发变更即 CAS 失败。
func (s *Server) casActivate(ctx context.Context, c *Card, a Auth, paramKeyEnc string, now, expiresAt int64, actor, action string) error {
	detail := "machine=" + MachineLabel(a.MachineHash)
	if a.Degraded {
		detail += " degraded=true"
	}
	if a.VMHint {
		detail += " vm_hint=true"
	}
	ok, err := s.store.casCard(ctx, c, func(n *Card) {
		n.Status = StatusBound
		n.MachineHash = a.MachineHash
		n.Gen++
		// 沿用原到期时间的重激活(换机)保留首次绑定时刻;全新激活才记 now。
		if !(c.ExpiresAt > 0 && expiresAt == c.ExpiresAt) {
			n.ActivatedAt = now
		}
		n.ExpiresAt = expiresAt
		n.ParamKeyEnc = paramKeyEnc
		n.Degraded = a.Degraded
		n.VMHint = a.VMHint
		if a.DeviceVersion == 1 {
			n.DeviceID = a.DeviceID
			n.DevicePublicKey = a.DevicePublicKey
			n.DeviceVersion = 1
			n.HardwareFingerprints = a.HardwareFingerprints
			n.HardwareUpdatedAt = now
		}
	})
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
	}
	if a.DeviceVersion == 1 {
		detail += " device=" + MachineLabel(a.DeviceID)
	}
	s.appendAuditLog(ctx, c.PK, auditEntry{
		Actor: actor, Action: action, CardKey: c.PK, Detail: detail,
	})
	return nil
}

// Verify 保留公开的轻量 verify 入口；verify-task 通过 verifyAction 绑定其真实 action/task_info。
func (s *Server) Verify(ctx context.Context, a Auth) (*Card, error) {
	return s.verifyAction(ctx, a, "verify", nil)
}

func (s *Server) verifyAction(ctx context.Context, a Auth, action string, taskInfo []byte) (*Card, error) {
	c, err := s.store.getCard(ctx, a.CardKey)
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
		return nil, cerr(CodeCardNotActivated, "授权码未激活,请先激活")
	}
	if c.Expired(s.Now()) {
		return nil, cerr(CodeCardExpired, "授权码已到期,请联系续期")
	}

	now := s.Now().Unix()
	var fps []HardwareFingerprint
	if c.DeviceVersion == 1 {
		var err error
		fps, err = verifyDeviceProof(a, action, taskInfo, c.DevicePublicKey, false)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(c.DeviceID, a.DeviceID) {
			return nil, cerr(CodeDeviceProofInvalid, "device_id 与已绑定设备不符")
		}
		if !hardwareIntersects(c.HardwareFingerprints, fps) {
			return nil, cerr(CodeHardwareMismatch, "当前硬件与历史硬件无同类型匹配")
		}
	} else {
		if !strings.EqualFold(c.MachineHash, a.MachineHash) {
			return nil, cerr(CodeCardBoundOther, "该授权码已绑定其他电脑,请先在管理端解绑")
		}
	}
	ok, err := s.store.casCard(ctx, c, func(n *Card) {
		n.VerifyCount++
		n.LastVerifyAt = now
		if n.FirstVerifyAt == 0 {
			n.FirstVerifyAt = now
		}
		if c.DeviceVersion == 1 {
			n.HardwareFingerprints = fps
			n.HardwareUpdatedAt = now
		}
	})
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, cerr(CodeDeviceMigrationConflict, "授权状态已被并发变更,请重试")
	}
	return c, nil
}

// Ban 封禁:任意状态可封;保留 machine_hash 供解封重算(需求 3.2)。
// 推进 gen:封禁后并发的 activate(基于旧值读出)必然 CAS 失败,不得静默写回 bound。
func (s *Server) Ban(ctx context.Context, key, reason, actor string) error {
	return s.cardOp(ctx, key, reason, actor, "ban", func(c *Card, n *Card) error {
		if c.Status == StatusBanned { // 幂等:已封再封拒绝
			return cerr(CodeBadRequest, "授权码不存在或当前状态不允许该操作(可能已被并发变更)")
		}
		n.Status = StatusBanned
		n.Gen++
		return nil
	})
}

// Unban 解封:按当前字段重算状态(有绑定→bound,无绑定→inactive;过期惰性判定不动字段)。
// 同样推进 gen(gen 不复用,读旧值的并发写永远失败)。
func (s *Server) Unban(ctx context.Context, key, reason, actor string) error {
	return s.cardOp(ctx, key, reason, actor, "unban", func(c *Card, n *Card) error {
		if c.Status != StatusBanned {
			return cerr(CodeBadRequest, "授权码未处于封禁状态")
		}
		if c.MachineHash != "" || c.DeviceID != "" {
			n.Status = StatusBound
		} else {
			n.Status = StatusInactive
		}
		n.Gen++
		return nil
	})
}

// Unbind 解绑:清绑定字段(machine_hash/device/硬件指纹/param_key)+ gen+1 + unbind_count+1,回未激活(需求 3.3)。
// 时长从首次绑定起算:ExpiresAt/ActivatedAt 一律保留,解绑与换机重绑都不重算;
// 下次激活走 inactive 分支沿用原到期时间并重签 param_key,旧机 key 作废。
func (s *Server) Unbind(ctx context.Context, key, reason, actor string) error {
	return s.cardOp(ctx, key, reason, actor, "unbind", func(c *Card, n *Card) error {
		if c.Status != StatusBound {
			return cerr(CodeBadRequest, "授权码不存在或当前状态不允许该操作(可能已被并发变更)")
		}
		n.Status = StatusInactive
		n.Gen++
		n.UnbindCount++
		n.MachineHash = ""
		n.ParamKeyEnc = ""
		n.DeviceID = ""
		n.DevicePublicKey = ""
		n.DeviceVersion = 0
		n.HardwareFingerprints = nil
		n.HardwareUpdatedAt = 0
		n.DeviceMigratedAt = 0
		return nil
	})
}

// cardOp ban/unban/unbind 共用骨架:原因必填 + 读卡 + 应用侧前置校验(mutate 检查旧态 c 并构造新态 n)
// + 整值 CAS(任何并发改动都会改变基线字节,陈旧写失败)+ 审计随后追加(D1=A)。
// 不存在/前置不符/CAS 冲突统一 CodeBadRequest,与原条件失败语义一致。
func (s *Server) cardOp(ctx context.Context, key, reason, actor, action string, mutate func(c, n *Card) error) error {
	if reason == "" {
		return cerr(CodeBadRequest, "必须填写原因 reason")
	}
	c, err := s.store.getCard(ctx, key)
	if err != nil {
		return err
	}
	if c == nil {
		return cerr(CodeBadRequest, "授权码不存在或当前状态不允许该操作(可能已被并发变更)")
	}
	next := *c
	if err := mutate(c, &next); err != nil {
		return err
	}
	ok, err := s.store.casCard(ctx, c, func(n *Card) { *n = next })
	if err != nil {
		return err
	}
	if !ok {
		return cerr(CodeBadRequest, "授权码不存在或当前状态不允许该操作(可能已被并发变更)")
	}
	s.appendAuditLog(ctx, key, auditEntry{Actor: actor, Action: action, CardKey: key, Reason: reason})
	return nil
}
