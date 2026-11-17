package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	redimo "github.com/aura-studio/redimo/v2"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/billingserver/internal/core"
)

const (
	keyA = "XG5F-75XB-B52F-MQC1" // 已激活(bound,带 param_key_enc)
	keyB = "XG5F-75XB-B52F-MQC2" // 已激活
	keyC = "XG5F-75XB-B52F-MQC3" // 已激活
	keyD = "XG5F-75XB-B52F-MQC4" // 未激活(inactive)

	pkeA = "ZW5jLXBhcmFtLWtleS1BQUFBQUFBQUFBQUFBQUFB"
	pkeB = "ZW5jLXBhcmFtLWtleS1CQkJCQkJCQkJCQkJCQkJC"
	pkeC = "ZW5jLXBhcmFtLWtleS1DQ0NDQ0NDQ0NDQ0NDQ0ND"
)

func mkS(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }
func mkN(v string) types.AttributeValue { return &types.AttributeValueMemberN{Value: v} }

func sha256hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ---------- 纯函数单测(无需 DDB)----------

func TestParseAuditTS(t *testing.T) {
	if got := parseAuditTS("001700000001#0000000003#0000000a"); got != 1700000001 {
		t.Errorf("parseAuditTS=%d want 1700000001", got)
	}
	if got := parseAuditTS("garbage"); got != 0 {
		t.Errorf("垃圾 sk 应回 0,得 %d", got)
	}
	if got := parseAuditTS(""); got != 0 {
		t.Errorf("空 sk 应回 0,得 %d", got)
	}
}

func TestAttrs(t *testing.T) {
	it := map[string]types.AttributeValue{"s": mkS("v"), "n": mkN("42")}
	if sAttr(it, "s") != "v" || sAttr(it, "missing") != "" || sAttr(it, "n") != "" {
		t.Error("sAttr 行为不符")
	}
	if nAttr(it, "n") != 42 || nAttr(it, "missing") != 0 || nAttr(it, "s") != 0 {
		t.Error("nAttr 行为不符")
	}
}

// ---------- 集成测试(gated by DDB_ENDPOINT)----------

func testDB(t *testing.T) *dynamodb.Client {
	t.Helper()
	ep := os.Getenv("DDB_ENDPOINT")
	if ep == "" {
		t.Skip("DDB_ENDPOINT 未设置(需要 DynamoDB Local 容器)")
	}
	cfg, err := config.LoadDefaultConfig(context.Background(),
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
	return dynamodb.NewFromConfig(cfg)
}

// createOldTables 建与生产同构的旧四表 + 新 redimo 单表(pk(B)+sk(B),TTL on exp);
// 纳秒后缀隔离并行测试,t.Cleanup 自动删表。
func createAllTables(t *testing.T, db *dynamodb.Client, names tableNames) {
	t.Helper()
	ctx := context.Background()
	mk := func(name string, attrs []types.AttributeDefinition, keys []types.KeySchemaElement) {
		_, err := db.CreateTable(ctx, &dynamodb.CreateTableInput{
			TableName:            aws.String(name),
			AttributeDefinitions: attrs,
			KeySchema:            keys,
			BillingMode:          types.BillingModePayPerRequest,
		})
		if err != nil {
			t.Fatalf("建表 %s: %v", name, err)
		}
	}
	sKey := func(n string) types.AttributeDefinition {
		return types.AttributeDefinition{AttributeName: aws.String(n), AttributeType: types.ScalarAttributeTypeS}
	}
	hash := func(n string) types.KeySchemaElement {
		return types.KeySchemaElement{AttributeName: aws.String(n), KeyType: types.KeyTypeHash}
	}
	rng := func(n string) types.KeySchemaElement {
		return types.KeySchemaElement{AttributeName: aws.String(n), KeyType: types.KeyTypeRange}
	}
	mk(names.cards, []types.AttributeDefinition{sKey("pk")}, []types.KeySchemaElement{hash("pk")})
	mk(names.audit, []types.AttributeDefinition{sKey("pk"), sKey("sk")}, []types.KeySchemaElement{hash("pk"), rng("sk")})
	mk(names.users, []types.AttributeDefinition{sKey("username")}, []types.KeySchemaElement{hash("username")})
	mk(names.hist, []types.AttributeDefinition{sKey("pk"), sKey("sk")}, []types.KeySchemaElement{hash("pk"), rng("sk")})
	mk(names.redimo, []types.AttributeDefinition{
		{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeB},
		{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeB},
	}, []types.KeySchemaElement{hash("pk"), rng("sk")})
	ttl := true
	if _, err := db.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName:               aws.String(names.redimo),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{AttributeName: aws.String("exp"), Enabled: &ttl},
	}); err != nil {
		t.Fatalf("redimo 开 TTL: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, tb := range []string{names.cards, names.audit, names.users, names.hist, names.redimo} {
			_, _ = db.DeleteTable(c, &dynamodb.DeleteTableInput{TableName: aws.String(tb)})
		}
	})
}

func putItem(t *testing.T, db *dynamodb.Client, table string, item map[string]types.AttributeValue) {
	t.Helper()
	if _, err := db.PutItem(context.Background(), &dynamodb.PutItemInput{
		TableName: aws.String(table), Item: item}); err != nil {
		t.Fatalf("seed %s: %v", table, err)
	}
}

// seedOld 造旧四表全谱:卡表(3 激活 + 1 未激活 + __params__ + __batch_seq__ + nonce + rl)、
// 账户表(root/admin)、审计表(跨 3 pk)、历史表(2 版本,一条带 ttl 一条不带)。
func seedOld(t *testing.T, db *dynamodb.Client, names tableNames) {
	act := func(key, pke, batch string) map[string]types.AttributeValue {
		return map[string]types.AttributeValue{
			"pk": mkS(key), "status": mkS("bound"),
			"machine_hash": mkS("mh-" + key), "gen": mkN("1"), "valid_days": mkN("30"),
			"activated_at": mkN("1700000000"), "expires_at": mkN("1800000000"),
			"batch": mkS(batch), "created_at": mkN("1690000000"),
			"param_key_enc": mkS(pke), "verify_count": mkN("5"),
			"first_verify_at": mkN("1700000100"), "last_verify_at": mkN("1700000200"),
			"unbind_count": mkN("0"),
			"gsi1pk":       mkS("bound"), "gsi1sk": mkN("1690000000"), "gsi2pk": mkS(batch), // 旧 GSI 属性:应被忽略
		}
	}
	putItem(t, db, names.cards, act(keyA, pkeA, "BATCH1"))
	putItem(t, db, names.cards, act(keyB, pkeB, "BATCH1"))
	putItem(t, db, names.cards, act(keyC, pkeC, "BATCH2"))
	putItem(t, db, names.cards, map[string]types.AttributeValue{
		"pk": mkS(keyD), "status": mkS("inactive"),
		"gen": mkN("0"), "valid_days": mkN("30"), "batch": mkS("BATCH2"),
		"created_at": mkN("1690000000"), "verify_count": mkN("0"), "unbind_count": mkN("0"),
	})
	putItem(t, db, names.cards, map[string]types.AttributeValue{
		"pk": mkS(oldParamsRow), "version": mkN("7"), "payload": mkS(`{"concat":1}`)})
	putItem(t, db, names.cards, map[string]types.AttributeValue{
		"pk": mkS(oldBatchSeqRow), "seq": mkN("41")})
	putItem(t, db, names.cards, map[string]types.AttributeValue{
		"pk": mkS("nonce#n1"), "ttl": mkN("9999999999")})
	putItem(t, db, names.cards, map[string]types.AttributeValue{
		"pk": mkS("rl#" + keyA + "#1.2.3.4"), "count": mkN("3"), "window": mkN("1700000000")})

	user := func(name, role string) map[string]types.AttributeValue {
		return map[string]types.AttributeValue{
			"username": mkS(name), "role": mkS(role), "pass_hash": mkS("pbkdf2$" + name),
			"status": mkS("active"), "pass_epoch": mkN("3"), "version": mkN("2"),
			"created_at": mkN("1690000000"), "created_by": mkS("root"), "updated_at": mkN("1690000100"),
		}
	}
	putItem(t, db, names.users, user("root", "root"))
	putItem(t, db, names.users, user("admin1", "admin"))

	var seq int64
	auditRow := func(pk, actor, action string) {
		seq++
		putItem(t, db, names.audit, map[string]types.AttributeValue{
			"pk":    mkS(pk),
			"sk":    mkS(fmt.Sprintf("%013d#%010d#%08x", 1700000000+seq, seq, seq)),
			"actor": mkS(actor), "action": mkS(action), "detail": mkS("d-" + action),
		})
	}
	auditRow(keyA, "root", "generate")
	auditRow(keyA, "root", "activate")
	auditRow(keyB, "root", "generate")
	auditRow("*", "root", "generate")

	savedAt := time.Now().Add(-24 * time.Hour).Unix() // 近一天:saved_at+180d 必在未来,不被过期过滤
	hist := func(version int64, withTTL bool) map[string]types.AttributeValue {
		it := map[string]types.AttributeValue{
			"pk": mkS("__params__"), "sk": mkS(fmt.Sprintf("%020d", version)),
			"version": mkN(fmt.Sprint(version)), "payload": mkS(fmt.Sprintf(`{"v":%d}`, version)),
			"saved_at": mkN(fmt.Sprint(savedAt)), "actor": mkS("root"),
		}
		if withTTL {
			it["ttl"] = mkN("1999999999")
		}
		return it
	}
	putItem(t, db, names.hist, hist(6, true))
	putItem(t, db, names.hist, hist(5, false))
}

func testNames(suffix int64) tableNames {
	return tableNames{
		cards:  fmt.Sprintf("migr_cards_%d", suffix),
		audit:  fmt.Sprintf("migr_audit_%d", suffix),
		users:  fmt.Sprintf("migr_users_%d", suffix),
		hist:   fmt.Sprintf("migr_hist_%d", suffix),
		redimo: fmt.Sprintf("migr_redimo_%d", suffix),
	}
}

// TestMigrateRedimoIntegration 全谱迁移:dry-run 不写 → apply 迁全族 + 自校验 →
// 挂 core.Server 证明字节契约(GetCard/Ban/AuditList/GetParams/历史) → 幂等重跑稳定。
func TestMigrateRedimoIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	names := testNames(time.Now().UnixNano())
	createAllTables(t, db, names)
	seedOld(t, db, names)
	cli := redimo.NewClient(db).Table(names.redimo).StronglyConsistent()

	// ---- 阶段 1:dry-run 只打印计划,绝不写 ----
	var dry bytes.Buffer
	repDry, err := migrate(ctx, db, names, false, &dry)
	if err != nil {
		t.Fatalf("dry-run migrate: %v", err)
	}
	if repDry.Cards != 4 || repDry.Users != 2 || repDry.AuditRows != 4 || repDry.ParamsHist != 2 {
		t.Errorf("dry 计数: cards=%d(4) users=%d(2) audit=%d(4) hist=%d(2)",
			repDry.Cards, repDry.Users, repDry.AuditRows, repDry.ParamsHist)
	}
	if !repDry.ParamsCurrent || !repDry.BatchSeq || repDry.BatchSeqValue != 41 {
		t.Errorf("dry 单例行: params=%v batch=%v seq=%d(41)", repDry.ParamsCurrent, repDry.BatchSeq, repDry.BatchSeqValue)
	}
	if repDry.SkipNonce != 1 || repDry.SkipRL != 1 {
		t.Errorf("dry 跳过: nonce=%d(1) rl=%d(1)", repDry.SkipNonce, repDry.SkipRL)
	}
	if len(repDry.ActivatedHashes) != 3 {
		t.Errorf("dry 激活哈希基线=%d want 3", len(repDry.ActivatedHashes))
	}
	// dry-run 后 redimo 表必须全空
	if rv, err := cli.GET(keyCard + keyA); err != nil || !rv.Empty() {
		t.Errorf("dry-run 不应写卡: rv=%v err=%v", rv, err)
	}
	if rv, _ := cli.GET(keyParams); !rv.Empty() {
		t.Error("dry-run 不应写 params")
	}
	if n, _ := cli.HLEN(keyAudit + keyA); n != 0 {
		t.Errorf("dry-run 不应写审计: HLEN=%d", n)
	}

	// ---- 阶段 2:apply 实际迁移 + 自校验 ----
	var ap bytes.Buffer
	rep, err := migrate(ctx, db, names, true, &ap)
	if err != nil {
		t.Fatalf("apply migrate: %v", err)
	}
	if !rep.HashOK || !rep.CountsOK {
		t.Fatalf("自校验失败: HashOK=%v CountsOK=%v", rep.HashOK, rep.CountsOK)
	}
	if rep.Cards != 4 || rep.Users != 2 || rep.AuditRows != 4 || rep.ParamsHist != 2 {
		t.Errorf("apply 计数: cards=%d users=%d audit=%d hist=%d",
			rep.Cards, rep.Users, rep.AuditRows, rep.ParamsHist)
	}
	wantHashes := map[string]string{keyA: sha256hex(pkeA), keyB: sha256hex(pkeB), keyC: sha256hex(pkeC)}
	for k, want := range wantHashes {
		if rep.ActivatedHashes[k] != want {
			t.Errorf("卡 %s 哈希基线不符", core.MaskCard(k))
		}
	}

	// ---- 阶段 3:挂 core.Server,迁移后数据必须过真实业务路径(字节契约端到端) ----
	srv := &core.Server{Now: func() time.Time { return time.Unix(1710000000, 0) }}
	srv.AttachStore(db, names.redimo)

	c, err := srv.GetCard(ctx, keyA)
	if err != nil || c == nil {
		t.Fatalf("迁移卡 GetCard: c=%v err=%v", c, err)
	}
	if c.ParamKeyEnc != pkeA || c.MachineHash != "mh-"+keyA || c.Batch != "BATCH1" {
		t.Errorf("迁移卡字段不符: pke=%q mh=%q batch=%q", c.ParamKeyEnc, c.MachineHash, c.Batch)
	}
	// CAS 业务操作(Ban):迁移写入的字节必须能作 SETCAS 基线
	if err := srv.Ban(ctx, keyA, "测试封禁", "root"); err != nil {
		t.Fatalf("迁移卡 Ban(CAS 契约): %v", err)
	}
	if c2, _ := srv.GetCard(ctx, keyA); c2.Status != core.StatusBanned || c2.Gen != 2 {
		t.Errorf("Ban 后状态: status=%q gen=%d(want banned/2)", c2.Status, c2.Gen)
	}
	// 审计:keyA 旧审计 2 条(generate/activate) + Ban 追加 1 条 = 3,按 ts 升序
	alAll, err := srv.AuditList(ctx, keyA)
	if err != nil {
		t.Fatal(err)
	}
	if len(alAll) != 3 {
		t.Fatalf("keyA 审计=%d want 3", len(alAll))
	}
	if alAll[0]["action"] != "generate" || alAll[1]["action"] != "activate" || alAll[2]["action"] != "ban" {
		t.Errorf("审计顺序/内容不符: %v %v %v", alAll[0]["action"], alAll[1]["action"], alAll[2]["action"])
	}
	if alAll[0]["ts"].(float64) != 1700000001 {
		t.Errorf("审计 ts 内嵌不符: %v", alAll[0]["ts"])
	}
	// 参数当前态/历史/详情
	p, err := srv.GetParams(ctx, core.ConfigTrackV2)
	if err != nil || p.Version != 7 || paramsWithoutGeneration(t, p.Payload) != `{"concat":1}` {
		t.Errorf("GetParams: %+v err=%v", p, err)
	}
	hist, err := srv.ParamsHistory(ctx, core.ConfigTrackV2)
	// 迁移态 current=v7 但无 v7 历史行(存量断口)→ 列表自愈补记 v7 在前
	if err != nil || len(hist) != 3 || hist[0].Version != 7 || hist[1].Version != 6 {
		t.Errorf("ParamsHistory: %+v err=%v(新→旧,自愈补记的 v7 在前)", hist, err)
	}
	d6, err := srv.GetParamsHistoryDetail(ctx, 6, core.ConfigTrackV2)
	if err != nil || string(d6.Payload) != `{"v":6}` {
		t.Errorf("GetParamsHistoryDetail(6): %+v err=%v", d6, err)
	}
	// 批次计数器:迁移值 41(须为 N 类型,S 会被 store 的 rv.Int() 读成 0)→ 下批 42
	if rv, _ := cli.GET(keyBatchSeq); rv.Int() != 41 {
		t.Errorf("batch:seq Int()=%d want 41", rv.Int())
	}
	if n, err := srv.BatchNext(ctx); err != nil || n != 42 {
		t.Errorf("BatchNext=%d,%v want 42(迁移值 41 +1)", n, err)
	}
	// 账户:迁移用户可读全(含 pass_hash),且经 SetUserStatus 的 version 校验 + CAS 写
	users, err := srv.ListUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("ListUsers: len=%d err=%v", len(users), err)
	}
	var admin1 *core.User
	for i := range users {
		if users[i].Username == "admin1" {
			admin1 = &users[i]
		}
	}
	if admin1 == nil || admin1.Version != 2 || admin1.PassEpoch != 3 {
		t.Fatalf("迁移账户 admin1 不符: %+v", admin1)
	}
	if err := srv.SetUserStatus(ctx, "root", "admin1", core.UserDisabled, 2); err != nil {
		t.Fatalf("迁移账户 SetUserStatus(CAS 契约): %v", err)
	}
	if err := srv.SetUserStatus(ctx, "root", "admin1", core.UserActive, 2); err == nil {
		t.Error("陈旧 version 应被拒(CONFLICT)")
	}

	// ---- 阶段 4:幂等重跑 apply ----
	var re bytes.Buffer
	repRe, err := migrate(ctx, db, names, true, &re)
	if err != nil {
		t.Fatalf("幂等重跑: %v", err)
	}
	if !repRe.HashOK || !repRe.CountsOK {
		t.Errorf("重跑自校验: HashOK=%v CountsOK=%v", repRe.HashOK, repRe.CountsOK)
	}
	if repRe.Cards != 0 || repRe.CardsAlready != 4 {
		t.Errorf("重跑卡: migrated=%d(0) already=%d(4)", repRe.Cards, repRe.CardsAlready)
	}
	if repRe.Users != 0 || repRe.UsersAlready != 2 {
		t.Errorf("重跑账户: migrated=%d(0) already=%d(2)", repRe.Users, repRe.UsersAlready)
	}
	if repRe.AuditRows != 0 {
		t.Errorf("重跑审计: %d(0,同字段已存在跳过)", repRe.AuditRows)
	}
	if repRe.ParamsHist != 0 || repRe.ParamsHistAlready != 2 {
		t.Errorf("重跑历史: migrated=%d(0) already=%d(2)", repRe.ParamsHist, repRe.ParamsHistAlready)
	}
	if !repRe.ParamsAlready || !repRe.BatchSeqAlready {
		t.Errorf("重跑单例行应计已存在: params=%v batch=%v", repRe.ParamsAlready, repRe.BatchSeqAlready)
	}
	// 重跑不得破坏:Ban 后的卡状态保持 banned(gen=2 不被旧字节覆盖)
	if c3, _ := srv.GetCard(ctx, keyA); c3.Status != core.StatusBanned || c3.Gen != 2 {
		t.Errorf("重跑破坏业务态: status=%q gen=%d", c3.Status, c3.Gen)
	}
}

// TestMigrateRedimoMissingSingletons 旧表缺 __params__/__batch_seq__ 两单例行也正确:
// 不报错、不写 params/batch:seq,缺审计/历史空表亦为空迁移。
func TestMigrateRedimoMissingSingletons(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	names := testNames(time.Now().UnixNano())
	createAllTables(t, db, names)
	putItem(t, db, names.cards, map[string]types.AttributeValue{
		"pk": mkS(keyD), "status": mkS("inactive"), "gen": mkN("0"), "valid_days": mkN("30"),
		"batch": mkS("B"), "created_at": mkN("1690000000"), "verify_count": mkN("0"), "unbind_count": mkN("0"),
	})

	var out bytes.Buffer
	rep, err := migrate(ctx, db, names, true, &out)
	if err != nil {
		t.Fatalf("缺单例行迁移: %v", err)
	}
	if !rep.HashOK || !rep.CountsOK {
		t.Errorf("自校验: HashOK=%v CountsOK=%v", rep.HashOK, rep.CountsOK)
	}
	if rep.ParamsCurrent || rep.BatchSeq {
		t.Error("缺单例行不应置位 ParamsCurrent/BatchSeq")
	}
	if rep.Cards != 1 {
		t.Errorf("cards=%d want 1", rep.Cards)
	}
	cli := redimo.NewClient(db).Table(names.redimo).StronglyConsistent()
	if rv, _ := cli.GET(keyParams); !rv.Empty() {
		t.Error("缺 __params__ 时不应写 params:current")
	}
	if rv, _ := cli.GET(keyBatchSeq); !rv.Empty() {
		t.Error("缺 __batch_seq__ 时不应写 batch:seq")
	}
}

// GetParams 只读投影会补 generation 域;落库字节契约比较前先摘掉。
func paramsWithoutGeneration(t *testing.T, payload json.RawMessage) string {
	t.Helper()
	var domains map[string]json.RawMessage
	if err := json.Unmarshal(payload, &domains); err != nil {
		t.Fatalf("参数 payload 解析失败: %v", err)
	}
	delete(domains, "generation")
	raw, err := json.Marshal(domains)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
