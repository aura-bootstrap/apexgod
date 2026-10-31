package core

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// store_redimo_test.go redimo 单表存储层的独立集成测试基座。
// 与现有 testutil 解耦(那套仍服务旧四表形态,切换阶段再统一);这里自建
// pk(B)+sk(B)、无 GSI/无 LSI、TTL on exp 的 redimo 测试表,跑 store 方法。

// newRedimoTable 在 DDB Local 建一张隔离的 redimo 测试表,返回客户端与表名。
func newRedimoTable(t *testing.T) (*dynamodb.Client, string) {
	t.Helper()
	ep := os.Getenv("DDB_ENDPOINT")
	if ep == "" {
		t.Skip("DDB_ENDPOINT 未设置(需要 DynamoDB Local 容器)")
	}
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx,
		config.WithRegion("us-east-1"),
		config.WithBaseEndpoint(ep),
		config.WithCredentialsProvider(aws.CredentialsProviderFunc(
			func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: "x", SecretAccessKey: "x"}, nil
			})),
	)
	if err != nil {
		t.Fatal(err)
	}
	ddb := dynamodb.NewFromConfig(cfg)
	table := "test_redimo_" + itoa(time.Now().UnixNano())

	if _, err := ddb.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(table),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeB},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeB},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange},
		},
		BillingMode: types.BillingModePayPerRequest,
	}); err != nil {
		t.Fatalf("建 redimo 测试表: %v", err)
	}
	ttl := true
	if _, err := ddb.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName:               aws.String(table),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{AttributeName: aws.String("exp"), Enabled: &ttl},
	}); err != nil {
		t.Fatalf("开 redimo 测试表 TTL: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = ddb.DeleteTable(c, &dynamodb.DeleteTableInput{TableName: aws.String(table)})
	})
	return ddb, table
}

// newTestStore 真实时钟的测试 store。
func newTestStore(t *testing.T) *store {
	t.Helper()
	ddb, table := newRedimoTable(t)
	return newStore(ddb, table, time.Now)
}

// newTestStoreClocked 可控时钟的测试 store(返回推进函数做时间旅行)。
func newTestStoreClocked(t *testing.T, base time.Time) (*store, func(time.Duration)) {
	t.Helper()
	ddb, table := newRedimoTable(t)
	cur := base
	advance := func(d time.Duration) { cur = cur.Add(d) }
	return newStore(ddb, table, func() time.Time { return cur }), advance
}

func sampleCard(key string) *Card {
	return &Card{
		PK: key, Status: StatusInactive, Gen: 0, ValidDays: 30, Batch: "1",
		Note: "t", CreatedAt: 1700000000, VerifyCount: 0, UnbindCount: 0,
	}
}

func TestCardStoredGenerationDevRoundTripAndLegacyDefault(t *testing.T) {
	original := sampleCard("EZEY-0000-0000-00D0")
	original.GenerationDev = true
	raw, err := json.Marshal(cardToStored(original))
	if err != nil {
		t.Fatal(err)
	}
	var stored cardStored
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if roundTripped := storedToCard(&stored); !roundTripped.GenerationDev {
		t.Fatalf("generation_dev 未通过 cardStored 往返保留: %+v", roundTripped)
	}

	var legacy cardStored
	if err := json.Unmarshal([]byte(`{"pk":"EZEY-0000-0000-00D1","status":"inactive"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if oldCard := storedToCard(&legacy); oldCard.GenerationDev {
		t.Fatalf("缺少 generation_dev 的旧卡必须默认 false: %+v", oldCard)
	}
}

func TestStoreCardGetMissing(t *testing.T) {
	st := newTestStore(t)
	c, err := st.getCard(context.Background(), "AAAA-BBBB-CCCC-DDDD")
	if err != nil {
		t.Fatal(err)
	}
	if c != nil {
		t.Fatalf("缺失键应返回 nil, 实得 %+v", c)
	}
}

func TestStoreCreateCardIdempotentAndRoundTrip(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	c := sampleCard("EZEY-0000-0000-0001")
	c.ParamKeyEnc = "enc-ciphertext-bytes" // 密文须随值项落库
	ok, err := st.createCard(ctx, c)
	if err != nil || !ok {
		t.Fatalf("首次 createCard 应成功: ok=%v err=%v", ok, err)
	}
	// 幂等闸:同键再建应 created=false(不覆盖)
	ok2, err := st.createCard(ctx, sampleCard("EZEY-0000-0000-0001"))
	if err != nil || ok2 {
		t.Fatalf("重复 createCard 应 created=false: ok=%v err=%v", ok2, err)
	}
	got, err := st.getCard(ctx, "EZEY-0000-0000-0001")
	if err != nil || got == nil {
		t.Fatalf("getCard 应读到: %v", err)
	}
	if got.ParamKeyEnc != "enc-ciphertext-bytes" {
		t.Fatalf("param_key_enc 未随值项落库: %q", got.ParamKeyEnc)
	}
	if got.Status != StatusInactive || got.Batch != "1" || got.ValidDays != 30 {
		t.Fatalf("字段回读不符: %+v", got)
	}
}

// TestStoreCasCardRoundTripStable 验证 createCard→getCard→casCard 的 JSON 字节稳定性:
// 若回读再序列化与落库字节不一致,SETCAS 基线比对会失败,这里以"读回原样做基线改 Gen"证明成立。
func TestStoreCasCardRoundTripStable(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.createCard(ctx, sampleCard("EZEY-0000-0000-0002")); err != nil {
		t.Fatal(err)
	}
	old, err := st.getCard(ctx, "EZEY-0000-0000-0002")
	if err != nil || old == nil {
		t.Fatal("读基线失败")
	}
	ok, err := st.casCard(ctx, old, func(c *Card) { c.Gen = 1; c.Status = StatusBound })
	if err != nil || !ok {
		t.Fatalf("基于回读值的 casCard 应成功(字节稳定): ok=%v err=%v", ok, err)
	}
	got, _ := st.getCard(ctx, "EZEY-0000-0000-0002")
	if got.Gen != 1 || got.Status != StatusBound {
		t.Fatalf("CAS 后字段未更新: %+v", got)
	}
}

// TestStoreCasCardStaleBaselineFails 两个持有同一旧基线的写,仅一胜(等价 gen 围栏语义)。
func TestStoreCasCardStaleBaselineFails(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.createCard(ctx, sampleCard("EZEY-0000-0000-0003")); err != nil {
		t.Fatal(err)
	}
	base, _ := st.getCard(ctx, "EZEY-0000-0000-0003")
	// 两个写者持有同一 base
	w1 := *base
	w2 := *base
	ok1, err := st.casCard(ctx, &w1, func(c *Card) { c.Status = StatusBound; c.Gen = 1 })
	if err != nil || !ok1 {
		t.Fatalf("写者1 应胜: ok=%v err=%v", ok1, err)
	}
	ok2, err := st.casCard(ctx, &w2, func(c *Card) { c.Status = StatusBanned; c.Gen = 1 })
	if err != nil {
		t.Fatal(err)
	}
	if ok2 {
		t.Fatal("写者2 持陈旧基线应 CAS 失败")
	}
	got, _ := st.getCard(ctx, "EZEY-0000-0000-0003")
	if got.Status != StatusBound {
		t.Fatalf("应以写者1 为准: %+v", got)
	}
}

// ---- 批次计数器 ----

func TestStoreBatchSeqBranchesAndConcurrency(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	cur, exists, err := st.batchSeq(ctx)
	if err != nil || cur != 0 || exists {
		t.Fatalf("缺省应为 (0,false): cur=%d exists=%v err=%v", cur, exists, err)
	}
	// 缺省分配:0→1(不存在→建)
	if ok, err := st.advanceBatchSeq(ctx, 0, 1, false); err != nil || !ok {
		t.Fatalf("首分配应成功: ok=%v err=%v", ok, err)
	}
	if cur, exists, _ = st.batchSeq(ctx); cur != 1 || !exists {
		t.Fatalf("分配后应为 (1,true): cur=%d exists=%v", cur, exists)
	}
	// 显式纯数字大于计数器 → 跟进到 5
	if ok, _ := st.advanceBatchSeq(ctx, 1, 5, true); !ok {
		t.Fatal("跟进到 5 应成功")
	}
	if cur, _, _ = st.batchSeq(ctx); cur != 5 {
		t.Fatalf("应为 5: %d", cur)
	}
	// 并发双分配:同一基线 5,仅一胜
	ok1, _ := st.advanceBatchSeq(ctx, 5, 6, true)
	ok2, _ := st.advanceBatchSeq(ctx, 5, 6, true)
	if !ok1 || ok2 {
		t.Fatalf("并发双分配应仅一胜: ok1=%v ok2=%v", ok1, ok2)
	}
}

// ---- 参数当前态(版本乐观锁) ----

func TestStoreParamsVersionLock(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, found, err := st.getParams(ctx, ConfigTrackV2); err != nil || found {
		t.Fatalf("未配置应 found=false: found=%v err=%v", found, err)
	}
	// 首写(attribute_not_exists 语义)
	if ok, err := st.casParams(ctx, nil, 1, json.RawMessage(`{"a":1}`), true, ConfigTrackV2); err != nil || !ok {
		t.Fatalf("首写应成功: ok=%v err=%v", ok, err)
	}
	row, found, _ := st.getParams(ctx, ConfigTrackV2)
	if !found || row.Version != 1 {
		t.Fatalf("应读到 version=1: %+v", row)
	}
	// 正确基线推进到 v2
	if ok, _ := st.casParams(ctx, row, 2, json.RawMessage(`{"a":2}`), false, ConfigTrackV2); !ok {
		t.Fatal("正确基线 CAS 应成功")
	}
	// 陈旧基线(v1)写 v3 必败
	stale := &ParamsRow{Version: 1, Payload: json.RawMessage(`{"a":1}`)}
	if ok, _ := st.casParams(ctx, stale, 3, json.RawMessage(`{"a":3}`), false, ConfigTrackV2); ok {
		t.Fatal("陈旧基线 CAS 应失败")
	}
	cur, _, _ := st.getParams(ctx, ConfigTrackV2)
	if cur.Version != 2 {
		t.Fatalf("应停留在 version=2: %d", cur.Version)
	}
}

// ---- 参数历史(含 180 天过期) ----

func TestStoreParamsHistoryAndExpiry(t *testing.T) {
	// DynamoDB TTL uses wall time even when the application clock is injected.
	base := time.Now()
	st, adv := newTestStoreClocked(t, base)
	ctx := context.Background()
	if err := st.putParamsHist(ctx, 1, json.RawMessage(`{"x":1}`), "root", st.now().Unix(), ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	adv(time.Second)
	if err := st.putParamsHist(ctx, 2, json.RawMessage(`{"x":2}`), "root", st.now().Unix(), ConfigTrackV2); err != nil {
		t.Fatal(err)
	}
	// current 行是 hist 存在的前提(生产上 hist 只在 current CAS 成功后跟写);
	// paramsHistory 以 current 版本为锚直接寻址,直写历史行的测试须同步落 current。
	if ok, err := st.casParams(ctx, nil, 2, json.RawMessage(`{"x":2}`), true, ConfigTrackV2); err != nil || !ok {
		t.Fatalf("落 current: ok=%v err=%v", ok, err)
	}
	hist, err := st.paramsHistory(ctx, ConfigTrackV2)
	if err != nil || len(hist) != 2 {
		t.Fatalf("应有 2 条历史: %v len=%d", err, len(hist))
	}
	if hist[0].Version != 2 || hist[1].Version != 1 {
		t.Fatalf("应按版本倒序: %+v", hist)
	}
	d, found, err := st.getParamsHistDetail(ctx, 1, ConfigTrackV2)
	if err != nil || !found || string(d.Payload) != `{"x":1}` {
		t.Fatalf("v1 详情应可读: found=%v payload=%s err=%v", found, d.Payload, err)
	}
	// 推进超过 180 天 → 详情按不存在、列表过滤
	adv(181 * 24 * time.Hour)
	if _, found, _ := st.getParamsHistDetail(ctx, 1, ConfigTrackV2); found {
		t.Fatal("超 180 天详情应判为不存在")
	}
	// 非当前版本(v1)过期即过滤;当前版本(v2)过期触发自愈补记——
	// 「使用中」版本必须始终在列表中,补记后详情可读且内容与 current 一致
	hist2, _ := st.paramsHistory(ctx, ConfigTrackV2)
	if len(hist2) != 1 || hist2[0].Version != 2 || hist2[0].Actor != paramsHistRepairActor {
		t.Fatalf("过期后应只剩自愈补记的当前版本: %+v", hist2)
	}
	if d, found, _ := st.getParamsHistDetail(ctx, 2, ConfigTrackV2); !found || string(d.Payload) != `{"x":2}` {
		t.Fatalf("补记后当前版本详情应可读: found=%v payload=%s", found, d.Payload)
	}
}

// ---- 账户生命周期 ----

func TestStoreUserLifecycle(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u := &User{Username: "alice", Role: RoleAdmin, PassHash: "pbkdf2$...", Status: UserActive,
		PassEpoch: 7, Version: 1, CreatedAt: 1700000000, CreatedBy: "root", UpdatedAt: 1700000000}
	if ok, err := st.createUser(ctx, u); err != nil || !ok {
		t.Fatalf("建号应成功: ok=%v err=%v", ok, err)
	}
	if ok, _ := st.createUser(ctx, u); ok {
		t.Fatal("撞名应 ok=false")
	}
	got, err := st.getUser(ctx, "alice")
	if err != nil || got == nil || got.PassHash != "pbkdf2$..." || got.PassEpoch != 7 {
		t.Fatalf("账户回读不符(含 pass_hash): %+v err=%v", got, err)
	}
	// version 乐观锁:正确基线改 status
	if ok, _ := st.casUser(ctx, got, func(x *User) { x.Status = UserDisabled; x.Version = 2 }); !ok {
		t.Fatal("正确基线 casUser 应成功")
	}
	// 陈旧基线必败
	stale := *got
	if ok, _ := st.casUser(ctx, &stale, func(x *User) { x.Status = UserActive }); ok {
		t.Fatal("陈旧基线 casUser 应失败")
	}
	// 陈旧基线删除必败,正确基线删除后读 nil
	stale2 := *got
	if ok, _ := st.deleteUser(ctx, &stale2); ok {
		t.Fatal("陈旧基线 deleteUser 应失败")
	}
	cur, _ := st.getUser(ctx, "alice")
	if ok, err := st.deleteUser(ctx, cur); err != nil || !ok {
		t.Fatalf("deleteUser: ok=%v err=%v", ok, err)
	}
	if g, _ := st.getUser(ctx, "alice"); g != nil {
		t.Fatal("删除后应为 nil")
	}
}

// ---- 审计链(List 保序 + ts 内嵌 + pk 隔离) ----

func TestStoreAuditChain(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	pk := "AAAA-BBBB-CCCC-DDDD"
	for _, action := range []string{"activate", "verify-x", "ban"} {
		if err := st.appendAudit(ctx, pk, auditEntry{Actor: "root", Action: action, CardKey: pk, Detail: "d"}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.auditList(ctx, pk)
	if err != nil || len(list) != 3 {
		t.Fatalf("应有 3 条审计: %v len=%d", err, len(list))
	}
	for i, want := range []string{"activate", "verify-x", "ban"} {
		if list[i]["action"] != want {
			t.Fatalf("第 %d 条应为 %s, 实得 %v", i, want, list[i]["action"])
		}
		if _, hasTS := list[i]["ts"]; !hasTS {
			t.Fatalf("第 %d 条应带 ts: %v", i, list[i])
		}
		if list[i]["actor"] != "root" || list[i]["detail"] != "d" {
			t.Fatalf("第 %d 条字段不符: %v", i, list[i])
		}
	}
	// 异 pk 隔离
	if other, _ := st.auditList(ctx, "__admin__#root"); len(other) != 0 {
		t.Fatalf("异 pk 应为空: len=%d", len(other))
	}
}

// ---- 限频窗口滚动 ----

func TestStoreRateLimitWindowRoll(t *testing.T) {
	base := time.Unix(1700000000, 0)
	st, adv := newTestStoreClocked(t, base)
	ctx := context.Background()
	if n, err := st.hit(ctx, "verify", "k:ip", 60); err != nil || n != 1 {
		t.Fatalf("第 1 次应为 1: n=%d err=%v", n, err)
	}
	if n, _ := st.hit(ctx, "verify", "k:ip", 60); n != 2 {
		t.Fatalf("同窗口第 2 次应为 2: n=%d", n)
	}
	adv(61 * time.Second) // 跨窗口 → 换键重置
	if n, _ := st.hit(ctx, "verify", "k:ip", 60); n != 1 {
		t.Fatalf("窗口滚动后应重置为 1: n=%d", n)
	}
}

// ---- 失败锁 ----

func TestStoreFailLockTrip(t *testing.T) {
	base := time.Unix(1700000000, 0)
	st, adv := newTestStoreClocked(t, base)
	ctx := context.Background()
	if r, err := st.failLock(ctx, "login", "u@ip", 2, 1800); err != nil || r != 0 {
		t.Fatalf("未达阈值应返回 0: r=%d err=%v", r, err)
	}
	if r, _ := st.failLock(ctx, "login", "u@ip", 2, 1800); r != 1800 {
		t.Fatalf("达阈值应返回锁定时长 1800: r=%d", r)
	}
	if lf, _ := st.lockedFor(ctx, "login", "u@ip"); lf <= 0 {
		t.Fatalf("锁定后 lockedFor 应 >0: %d", lf)
	}
	adv(1801 * time.Second) // 锁期满
	if lf, _ := st.lockedFor(ctx, "login", "u@ip"); lf != 0 {
		t.Fatalf("锁期满应为 0: %d", lf)
	}
	// 成功路径清零
	if err := st.resetFail(ctx, "login", "u@ip"); err != nil {
		t.Fatal(err)
	}
	if r, _ := st.failLock(ctx, "login", "u@ip", 2, 1800); r != 0 {
		t.Fatalf("resetFail 后重新计数应从 0 起: r=%d", r)
	}
}

// ---- nonce 重放与过期 ----

func TestStoreNonceReplayAndExpiry(t *testing.T) {
	base := time.Unix(1700000000, 0)
	st, adv := newTestStoreClocked(t, base)
	ctx := context.Background()
	if burned, err := st.burnNonce(ctx, "nonce-1"); err != nil || !burned {
		t.Fatalf("首烧应成功: burned=%v err=%v", burned, err)
	}
	if burned, _ := st.burnNonce(ctx, "nonce-1"); burned {
		t.Fatal("7200s 内复用同 nonce 应判重放(created=false)")
	}
	adv(7201 * time.Second) // 超过 nonceTTLSec → 可重用
	if burned, _ := st.burnNonce(ctx, "nonce-1"); !burned {
		t.Fatal("过期后同 nonce 应可重新接受")
	}
}
