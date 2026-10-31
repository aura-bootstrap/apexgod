// DDB 集成测试(package core_test,经 testutil 连 DynamoDB Local)。
package core_test

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
)

func ctx() context.Context { return context.Background() }

func newCard(t *testing.T, s *core.Server) string {
	t.Helper()
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{
		Count: 1, Batch: "b1", ValidDays: 30, Actor: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	return keys[0]
}

func auth(key, mh string) core.Auth {
	return core.Auth{CardKey: key, MachineHash: mh, TS: time.Now().Unix(), Nonce: "n-" + mh}
}

// ---- 防重放 ----

func TestCheckReplay(t *testing.T) {
	s := testutil.NewServer(t)
	base := time.Now()
	advance := testutil.FixNow(s, base)
	check := func(a core.Auth) error {
		if err := s.CheckTS(a); err != nil {
			return err
		}
		return s.CheckNonce(ctx(), a)
	}
	a := core.Auth{CardKey: "AAAA-BBBB-CCCC-DDDD", MachineHash: "mh", TS: base.Unix(), Nonce: "n1"}
	if err := check(a); err != nil {
		t.Fatalf("首次应通过: %v", err)
	}
	if err := check(a); err == nil {
		t.Fatal("nonce 重放应拒")
	}
	a.Nonce = "n2"
	a.TS = base.Unix() - 3600
	if err := check(a); err != nil {
		t.Fatalf("-3600s 边界应通过: %v", err)
	}
	a.Nonce = "n3"
	a.TS = base.Unix() - 3601
	if err := check(a); err == nil {
		t.Fatal("-3601s 应拒")
	}
	advance(3700 * time.Second)
	a.Nonce = "n4"
	a.TS = base.Unix()
	if err := check(a); err == nil {
		t.Fatal("服务器钟前进后旧 ts 应拒")
	}
}

// ---- 生成 ----

func TestGenerateCards(t *testing.T) {
	s := testutil.NewServer(t)
	// 参数校验
	if _, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1001, Batch: "b", ValidDays: 1}); err == nil {
		t.Fatal("超上限 1000 应拒")
	}
	if _, err := s.GenerateCards(ctx(), core.GenerateSpec{Count: 1, Batch: "b", ValidDays: 0}); err == nil {
		t.Fatal("valid_days 非法应拒")
	}
	// 201 张跨 3 批(100/批)
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{
		Count: 201, Batch: "b1", ValidDays: 30, Actor: "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 201 {
		t.Fatalf("数量错: %d", len(keys))
	}
	uniq := map[string]bool{}
	for _, k := range keys {
		uniq[k] = true
		c, err := s.GetCard(ctx(), k)
		if err != nil || c.Status != core.StatusInactive || c.ValidDays != 30 {
			t.Fatalf("授权码行异常: %v %+v", err, c)
		}
	}
	if len(uniq) != 201 {
		t.Fatal("生成结果有重复")
	}
	// 审计链
	audit, err := s.AuditList(ctx(), "*")
	if err != nil || len(audit) != 1 || audit[0]["action"] != "generate" {
		t.Fatalf("生成审计缺失: %v %v", err, audit)
	}
	if detail := audit[0]["detail"]; detail != "count=201 batch=b1 days=30" {
		t.Fatalf("普通建卡审计 detail 不得被开发字段污染: %q", detail)
	}
}

func TestGenerateCardsCollisionRetry(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	// 注入碰撞生成器:第一次必撞,之后正常
	orig := core.GenCardKey
	defer func() { core.GenCardKey = orig }()
	calls := 0
	core.GenCardKey = func() (string, error) {
		calls++
		if calls == 1 {
			return key, nil // 必撞
		}
		return core.GenerateCardKey()
	}
	keys, err := s.GenerateCards(ctx(), core.GenerateSpec{
		Count: 1, Batch: "b2", ValidDays: 10, Actor: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if keys[0] == key {
		t.Fatal("碰撞后未重试换钥")
	}
}

// ---- 激活/验证状态机 ----

func TestActivateAndVerify(t *testing.T) {
	s := testutil.NewServer(t)
	base := time.Now()
	advance := testutil.FixNow(s, base)
	key := newCard(t, s)

	// 激活(新授权码:明文 param_key 回传一次)
	res, err := s.Activate(ctx(), auth(key, "machineA"), "user")
	if err != nil {
		t.Fatal(err)
	}
	if res.Wrapped {
		t.Fatal("新激活应为明文 param_key(Wrapped=false)")
	}
	pk, err := base64.StdEncoding.DecodeString(res.ParamKey)
	if err != nil || len(pk) != 32 || res.ExpiresAt != base.Unix()+30*86400 {
		t.Fatalf("激活返回异常: key=%dB exp=%d err=%v", len(pk), res.ExpiresAt, err)
	}
	// 同机幂等:持证明重签 param_key(封装回传),不重置到期
	a2 := auth(key, "machineA")
	a2.Proof = core.ReactivateProof(pk, key, "machineA", a2.TS, a2.Nonce)
	res2, err := s.Activate(ctx(), a2, "user")
	if err != nil || res2.ExpiresAt != res.ExpiresAt {
		t.Fatalf("幂等激活异常: %v", err)
	}
	if !res2.Wrapped {
		t.Fatal("幂等激活应封装回传(Wrapped=true)")
	}
	pk2, err := core.UnpackParamKey(pk, res2.ParamKey, core.WrapAAD(key, a2.Nonce))
	if err != nil {
		t.Fatalf("旧 key 解封新 key 失败: %v", err)
	}
	if string(pk2) == string(pk) {
		t.Fatal("幂等激活应重签 param_key")
	}
	// 服务端落库的正是 pk2(轮换生效)
	c, _ := s.GetCard(ctx(), key)
	stored, err := core.OpenWithMaster(s.MasterKey, c.ParamKeyEnc)
	if err != nil || string(stored) != string(pk2) {
		t.Fatalf("落库 key 应为新签 pk2: %v", err)
	}
	// 幂等重激活不得推移首次绑定时刻(到期点由它起算,推移即等于偷偷延长授权)
	if c.ActivatedAt != base.Unix() {
		t.Fatalf("幂等激活应保留首绑时刻 %d,实际 %d", base.Unix(), c.ActivatedAt)
	}
	// 他机拒
	if _, err := s.Activate(ctx(), auth(key, "machineB"), "user"); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardBoundOther) {
		t.Fatalf("他机应 CARD_BOUND_OTHER: %v", err)
	}
	// verify 正常 + 计数
	c, err = s.Verify(ctx(), auth(key, "machineA"))
	if err != nil || c.VerifyCount != 0 { // Verify 返回的是更新前读到的行
		t.Fatalf("verify: %v", err)
	}
	c2, _ := s.GetCard(ctx(), key)
	if c2.VerifyCount != 1 || c2.FirstVerifyAt == 0 || c2.LastVerifyAt == 0 {
		t.Fatalf("verify 计数/时间未落: %+v", c2)
	}
	// verify 他机拒
	if _, err := s.Verify(ctx(), auth(key, "machineB")); err == nil {
		t.Fatal("verify 他机应拒")
	}
	// 过期惰性判定
	advance(31 * 24 * time.Hour)
	if _, err := s.Verify(ctx(), auth(key, "machineA")); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardExpired) {
		t.Fatalf("过期应 CARD_EXPIRED: %v", err)
	}
	c3, _ := s.GetCard(ctx(), key)
	if c3.Status != core.StatusBound {
		t.Fatal("过期不落库,status 仍 bound")
	}
}

// TestActivateIdempotentProofGate 同机幂等重激活的持有证明闸门(S1):
// 无证明/错证明一律 CARD_BOUND_OTHER 且不轮换;对证明才重签并封装回传。
func TestActivateIdempotentProofGate(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	res, err := s.Activate(ctx(), auth(key, "machineA"), "user")
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := base64.StdEncoding.DecodeString(res.ParamKey)
	encBefore, _ := s.GetCard(ctx(), key)

	// 无证明 → 拒,且不轮换(param_key_enc 不变:防 DoS 把合法用户的 key 换掉)
	if _, err := s.Activate(ctx(), auth(key, "machineA"), "user"); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardBoundOther) {
		t.Fatalf("无证明应 CARD_BOUND_OTHER: %v", err)
	}
	// 错证明(拿别的 key 算 HMAC)→ 拒,仍不轮换
	bogus, _ := core.IssueParamKey()
	aBad := auth(key, "machineA")
	aBad.Proof = core.ReactivateProof(bogus, key, "machineA", aBad.TS, aBad.Nonce)
	if _, err := s.Activate(ctx(), aBad, "user"); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardBoundOther) {
		t.Fatalf("错证明应 CARD_BOUND_OTHER: %v", err)
	}
	encAfter, _ := s.GetCard(ctx(), key)
	if encAfter.ParamKeyEnc != encBefore.ParamKeyEnc || encAfter.Gen != encBefore.Gen {
		t.Fatal("无证明/错证明不得轮换 param_key 或推进 gen")
	}

	// 证明绑定 ts/nonce:用旧信封的 proof 配新信封参数,证明即失效
	aStale := auth(key, "machineA")
	aStale.Proof = core.ReactivateProof(pk, key, "machineA", aStale.TS-1, aStale.Nonce)
	if _, err := s.Activate(ctx(), aStale, "user"); err == nil {
		t.Fatal("ts 不符的证明应拒")
	}
}

func TestActivateNotFoundAndBanned(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.Activate(ctx(), auth("AAAA-BBBB-CCCC-DDDD", "m"), "user"); err == nil {
		t.Fatal("不存在授权码应拒")
	}
	key := newCard(t, s)
	if err := s.Ban(ctx(), key, "滥用", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Activate(ctx(), auth(key, "m"), "user"); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardBanned) {
		t.Fatalf("封禁卡激活应 CARD_BANNED: %v", err)
	}
	// 封禁后 verify 也拒
	if _, err := s.Verify(ctx(), auth(key, "m")); err == nil {
		t.Fatal("封禁卡 verify 应拒")
	}
}

func TestConcurrentActivateOnlyOneWins(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	var wg sync.WaitGroup
	wins, boundOther := 0, 0
	var mu sync.Mutex
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.Activate(ctx(), auth(key, "machine"+string(rune('A'+i))), "user")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				wins++
			} else if strings.Contains(err.Error(), core.CodeCardBoundOther) {
				boundOther++
			}
		}(i)
	}
	wg.Wait()
	if wins != 1 || boundOther != 1 {
		t.Fatalf("并发双击应恰好一胜一拒: wins=%d other=%d", wins, boundOther)
	}
}

// ---- 封/解封/解绑 ----

func TestBanUnbanUnbind(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	if _, err := s.Activate(ctx(), auth(key, "machineA"), "user"); err != nil {
		t.Fatal(err)
	}
	// 原因必填
	if err := s.Ban(ctx(), key, "", "admin"); err == nil {
		t.Fatal("ban 缺原因应拒")
	}
	// 封 → verify 拒 → 解封(有绑定回 bound)→ verify 通;ban/unban 均推进 gen(封禁竞态 fencing)
	c0, _ := s.GetCard(ctx(), key)
	if err := s.Ban(ctx(), key, "滥用", "admin"); err != nil {
		t.Fatal(err)
	}
	cB, _ := s.GetCard(ctx(), key)
	if cB.Gen != c0.Gen+1 {
		t.Fatalf("ban 应推进 gen: %d → %d", c0.Gen, cB.Gen)
	}
	if _, err := s.Verify(ctx(), auth(key, "machineA")); err == nil {
		t.Fatal("封禁中 verify 应拒")
	}
	if err := s.Unban(ctx(), key, "误封", "admin"); err != nil {
		t.Fatal(err)
	}
	c, _ := s.GetCard(ctx(), key)
	if c.Status != core.StatusBound {
		t.Fatalf("解封应回 bound(有绑定): %s", c.Status)
	}
	if c.Gen != cB.Gen+1 {
		t.Fatalf("unban 应推进 gen: %d → %d", cB.Gen, c.Gen)
	}
	if _, err := s.Verify(ctx(), auth(key, "machineA")); err != nil {
		t.Fatalf("解封后 verify 应通: %v", err)
	}
	// 解绑:清绑定 + gen+1 + unbind_count+1;时长字段保留(首次绑定起算,解绑/换绑不重算)
	c0 = c
	if err := s.Unbind(ctx(), key, "换机", "admin"); err != nil {
		t.Fatal(err)
	}
	c1, _ := s.GetCard(ctx(), key)
	if c1.Status != core.StatusInactive || c1.MachineHash != "" || c1.UnbindCount != 1 || c1.Gen != c0.Gen+1 {
		t.Fatalf("解绑后字段异常: %+v", c1)
	}
	if c1.ExpiresAt != c0.ExpiresAt || c1.ActivatedAt != c0.ActivatedAt {
		t.Fatalf("解绑不得改变时长字段: before exp=%d act=%d after exp=%d act=%d",
			c0.ExpiresAt, c0.ActivatedAt, c1.ExpiresAt, c1.ActivatedAt)
	}
	// 解绑后他机可激活(重签 param_key),到期时间与首次激活时刻均沿用
	if _, err := s.Activate(ctx(), auth(key, "machineB"), "user"); err != nil {
		t.Fatalf("解绑后重激活应通: %v", err)
	}
	c2, _ := s.GetCard(ctx(), key)
	if c2.ExpiresAt != c0.ExpiresAt || c2.ActivatedAt != c0.ActivatedAt {
		t.Fatalf("换机重激活不得重算时长: before exp=%d act=%d after exp=%d act=%d",
			c0.ExpiresAt, c0.ActivatedAt, c2.ExpiresAt, c2.ActivatedAt)
	}
	// 审计链完整
	audit, err := s.AuditList(ctx(), key)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"activate", "ban", "unban", "unbind", "activate"}
	if len(audit) != len(want) {
		t.Fatalf("审计链长度 %d want %d: %v", len(audit), len(want), audit)
	}
	for i, a := range audit {
		if a["action"] != want[i] {
			t.Fatalf("审计链[%d]=%v want %s", i, a["action"], want[i])
		}
	}
}

// TestUnbindKeepsExpiryAndExpiredRejects 时长从首次绑定起算:
// 解绑→换机重激活沿用原到期点;到期后再换机激活一律拒(须续期)。
func TestUnbindKeepsExpiryAndExpiredRejects(t *testing.T) {
	s := testutil.NewServer(t)
	advance := testutil.FixNow(s, time.Now())
	key := newCard(t, s)
	if _, err := s.Activate(ctx(), auth(key, "machineA"), "user"); err != nil {
		t.Fatal(err)
	}
	c0, _ := s.GetCard(ctx(), key)

	advance(10 * 24 * time.Hour)
	if err := s.Unbind(ctx(), key, "换机", "admin"); err != nil {
		t.Fatal(err)
	}
	res, err := s.Activate(ctx(), auth(key, "machineB"), "user")
	if err != nil {
		t.Fatalf("剩余 20 天换机激活应通: %v", err)
	}
	if res.ExpiresAt != c0.ExpiresAt {
		t.Fatalf("换机激活到期点应沿用: got %d want %d", res.ExpiresAt, c0.ExpiresAt)
	}
	c1, _ := s.GetCard(ctx(), key)
	if c1.ActivatedAt != c0.ActivatedAt || c1.ExpiresAt != c0.ExpiresAt {
		t.Fatalf("重激活不得改时长字段: %+v", c1)
	}
	if _, err := s.Verify(ctx(), auth(key, "machineB")); err != nil {
		t.Fatalf("新机 verify 应通: %v", err)
	}

	// 跨过到期点后解绑,再激活须按到期拒绝
	advance(21 * 24 * time.Hour)
	if err := s.Unbind(ctx(), key, "再换机", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Activate(ctx(), auth(key, "machineC"), "user"); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardExpired) {
		t.Fatalf("到期后重激活应 CARD_EXPIRED: %v", err)
	}
}

// TestVerifyDistinguishesUnboundFromMissing 解绑后 verify 回 CARD_NOT_ACTIVATED,
// 卡号打错回 CARD_NOT_FOUND。客户端据前者自愈清本地凭据回落未激活,后者不可据此清。
func TestVerifyDistinguishesUnboundFromMissing(t *testing.T) {
	s := testutil.NewServer(t)
	key := newCard(t, s)
	if _, err := s.Activate(ctx(), auth(key, "machineA"), "user"); err != nil {
		t.Fatal(err)
	}
	if err := s.Unbind(ctx(), key, "换机", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx(), auth(key, "machineA")); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardNotActivated) {
		t.Fatalf("解绑后 verify 应 CARD_NOT_ACTIVATED: %v", err)
	}
	if _, err := s.Verify(ctx(), auth("ZZZZ-ZZZZ-ZZZZ-ZZZ0", "machineA")); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardNotFound) {
		t.Fatalf("不存在卡 verify 应 CARD_NOT_FOUND: %v", err)
	}
	// 封禁优先于未绑定:解绑态再封禁须回 CARD_BANNED(清凭据白名单不含此码)
	if err := s.Ban(ctx(), key, "违规", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Verify(ctx(), auth(key, "machineA")); err == nil ||
		!strings.Contains(err.Error(), core.CodeCardBanned) {
		t.Fatalf("解绑且封禁应 CARD_BANNED: %v", err)
	}
}

// TestBanNonexistent 封不存在的键不得凭空建行(Update 无存在性断言会静默建行)。
func TestBanNonexistent(t *testing.T) {
	s := testutil.NewServer(t)
	err := s.Ban(ctx(), "ZZZZ-ZZZZ-ZZZZ-ZZZ0", "幽灵", "admin")
	if err == nil || !strings.Contains(err.Error(), core.CodeBadRequest) {
		t.Fatalf("封不存在卡应 BAD_REQUEST: %v", err)
	}
	if _, err := s.GetCard(ctx(), "ZZZZ-ZZZZ-ZZZZ-ZZZ0"); err == nil {
		t.Fatal("失败 ban 不得留下卡行")
	}
}

// ---- 限频 ----

func TestRateLimitWindowAndLock(t *testing.T) {
	s := testutil.NewServer(t)
	advance := testutil.FixNow(s, time.Now())
	for i := 0; i < 3; i++ {
		n, err := s.Hit(ctx(), "verify", "card1", 60)
		if err != nil || n != int64(i+1) {
			t.Fatalf("窗口计数: n=%d err=%v", n, err)
		}
	}
	advance(61 * time.Second) // 跨窗口重置
	if n, _ := s.Hit(ctx(), "verify", "card1", 60); n != 1 {
		t.Fatalf("跨窗口应重置: %d", n)
	}
	// 连续失败锁
	for i := 0; i < 10; i++ {
		lock, err := s.FailLock(ctx(), "activate", "1.2.3.4", 10, 1800)
		if err != nil {
			t.Fatal(err)
		}
		if i < 9 && lock != 0 {
			t.Fatalf("第 %d 次不应锁", i+1)
		}
		if i == 9 && lock != 1800 {
			t.Fatalf("第 10 次应锁 1800s, got %d", lock)
		}
	}
	if rem, _ := s.LockedFor(ctx(), "activate", "1.2.3.4"); rem <= 0 {
		t.Fatal("锁定查询应 >0")
	}
	if err := s.ResetFail(ctx(), "activate", "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	if rem, _ := s.LockedFor(ctx(), "activate", "1.2.3.4"); rem != 0 {
		t.Fatal("清零后不应锁")
	}
}

// ---- 参数库 ----

func TestParamsVersioning(t *testing.T) {
	s := testutil.NewServer(t)
	if _, err := s.GetParams(ctx(), core.ConfigTrackV2); err == nil {
		t.Fatal("未配置应 CodeNoParams")
	}
	v1, err := s.PutParams(ctx(), currentParamsJSON(t, 900), "admin", 0, core.ConfigTrackV2)
	if err != nil || v1 != 1 {
		t.Fatalf("首配 version=1: %d %v", v1, err)
	}
	v2, err := s.PutParams(ctx(), currentParamsJSON(t, 1000), "admin", 1, core.ConfigTrackV2)
	if err != nil || v2 != 2 {
		t.Fatalf("二配 version=2: %d %v", v2, err)
	}
	// base_version=0 无豁免:行已存在时按陈旧处理(管理端加载失败路径不得静默覆盖)
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 1100), "admin", 0, core.ConfigTrackV2); err == nil ||
		!strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("已存在行 base_version=0 应 CONFLICT: %v", err)
	}
	// 乐观锁:base_version 落后于当前(2)→ CONFLICT,不写
	if _, err := s.PutParams(ctx(), currentParamsJSON(t, 1200), "admin", 1, core.ConfigTrackV2); err == nil {
		t.Fatal("base_version 落后应 CONFLICT")
	} else if !strings.Contains(err.Error(), core.CodeConflict) {
		t.Fatalf("应为 CONFLICT,实得: %v", err)
	}
	row, _ := s.GetParams(ctx(), core.ConfigTrackV2)
	if row.Version != 2 || !strings.Contains(string(row.Payload), `"target_duration_sec":1000`) {
		t.Fatalf("读回异常: %+v", row)
	}
	audit, _ := s.AuditList(ctx(), "__params__")
	if len(audit) != 2 {
		t.Fatalf("参数更新审计应 2 条: %v", audit)
	}
}
