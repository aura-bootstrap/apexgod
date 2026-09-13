package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// 授权码 pk 恒为 Crockford base32 XXXX-XXXX-XXXX-XXXX(不含 '#'/'_'),
// 与辅助行(__params__/nonce#/rl#/__admin__#)命名空间不相交——迁移扁平化后无碰撞。
const (
	keyA = "XG5F-75XB-B52F-MQC1" // 已激活,带 param_key_enc
	keyB = "XG5F-75XB-B52F-MQC2" // 已激活,带 param_key_enc
	keyC = "XG5F-75XB-B52F-MQC3" // 已激活,带 param_key_enc
	keyD = "XG5F-75XB-B52F-MQC4" // 未激活,无 param_key_enc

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

func TestStripFengshen(t *testing.T) {
	cases := []struct{ in, want string }{
		{"fengshen#" + keyA, keyA},
		{"fengshen#__params__", "__params__"},
		{"fengshen#bound", "bound"},
		{keyA, keyA},                         // 无前缀原样
		{"__admin__#root", "__admin__#root"}, // 非 fengshen# 前缀不动
		{"fengshen#nonce#n1", "nonce#n1"},    // 只剥一层(nonce 行实际不进此分支)
	}
	for _, c := range cases {
		got := stripFengshen(mkS(c.in))
		gs, ok := got.(*types.AttributeValueMemberS)
		if !ok || gs.Value != c.want {
			t.Errorf("stripFengshen(%q)=%v, want %q", c.in, got, c.want)
		}
	}
	// 非 S 类型原样返回(不误伤 gsi1sk 等 N 属性)
	if n := mkN("123"); stripFengshen(n) != n {
		t.Error("stripFengshen 应原样返回非 S 属性")
	}
}

func TestPkOf(t *testing.T) {
	if got := pkOf(map[string]types.AttributeValue{"pk": mkS("X")}); got != "X" {
		t.Errorf("pkOf=%q want X", got)
	}
	if got := pkOf(map[string]types.AttributeValue{}); got != "" {
		t.Errorf("pkOf(空)=%q want 空", got)
	}
	if got := pkOf(map[string]types.AttributeValue{"pk": mkN("1")}); got != "" {
		t.Errorf("pkOf(N 类型)=%q want 空", got)
	}
}

func TestCollectParamKeyHashes(t *testing.T) {
	items := []map[string]types.AttributeValue{
		{"pk": mkS("fengshen#" + keyA), "param_key_enc": mkS(pkeA)}, // 迁移前:带前缀
		{"pk": mkS(keyB), "param_key_enc": mkS(pkeB)},               // 迁移后:裸 pk
		{"pk": mkS("fengshen#nonce#n")},                             // 无 param_key_enc → 跳过
		{"pk": mkS("__params__"), "version": mkN("7")},              // 无 param_key_enc → 跳过
	}
	m := collectParamKeyHashes(items)
	if len(m) != 2 {
		t.Fatalf("collectParamKeyHashes len=%d want 2", len(m))
	}
	// key 统一剥前缀:fengshen#keyA 归一到 keyA,使迁移前后可按同一 key 比对
	if m[keyA] != sha256hex(pkeA) {
		t.Errorf("keyA 哈希失配: got %q want %q", m[keyA], sha256hex(pkeA))
	}
	if m[keyB] != sha256hex(pkeB) {
		t.Errorf("keyB 哈希失配")
	}
}

func TestCountResidualFengshen(t *testing.T) {
	items := []map[string]types.AttributeValue{
		{"pk": mkS("fengshen#" + keyA)},    // 计入
		{"pk": mkS("fengshen#__params__")}, // 计入
		{"pk": mkS("fengshen#nonce#n")},    // 排除(nonce,TTL 自然过期)
		{"pk": mkS(keyB)},                  // 排除(裸)
		{"pk": mkS("rl#x")},                // 排除
		{"pk": mkS("__admin__#root")},      // 排除
	}
	if got := countResidualFengshen(items); got != 2 {
		t.Errorf("countResidualFengshen=%d want 2", got)
	}
}

func TestHashesEqual(t *testing.T) {
	a := map[string]string{"K1": "h1", "K2": "h2"}
	if !hashesEqual(a, map[string]string{"K2": "h2", "K1": "h1"}) {
		t.Error("相同内容应相等(与遍历顺序无关)")
	}
	if hashesEqual(a, map[string]string{"K1": "h1"}) {
		t.Error("长度不同应不等")
	}
	if hashesEqual(a, map[string]string{"K1": "h1", "K2": "XX"}) {
		t.Error("值不同应不等")
	}
	if hashesEqual(a, map[string]string{"K1": "h1", "K3": "h2"}) {
		t.Error("键不同应不等")
	}
	if !hashesEqual(map[string]string{}, map[string]string{}) {
		t.Error("两个空表应相等")
	}
}

func TestCloneItemIsolation(t *testing.T) {
	orig := map[string]types.AttributeValue{"pk": mkS("fengshen#" + keyA), "status": mkS("bound")}
	c := cloneItem(orig)
	c["pk"] = mkS(keyA) // 改副本 pk
	delete(c, "status") // 删副本键
	if pkOf(orig) != "fengshen#"+keyA {
		t.Error("cloneItem 改副本 pk 污染了原 item")
	}
	if _, ok := orig["status"]; !ok {
		t.Error("cloneItem 删副本键污染了原 item")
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

// createMigrateTables 建与生产同构的 cardkey(pk + gsi1/gsi2 + TTL)与 audit(pk + sk)表,
// 纳秒后缀隔离并行测试;t.Cleanup 自动删表。
func createMigrateTables(t *testing.T, db *dynamodb.Client, cards, audit string) {
	t.Helper()
	ctx := context.Background()
	ttl := true
	_, err := db.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(cards),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("gsi1pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("gsi1sk"), AttributeType: types.ScalarAttributeTypeN},
			{AttributeName: aws.String("gsi2pk"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash}},
		GlobalSecondaryIndexes: []types.GlobalSecondaryIndex{
			{IndexName: aws.String("gsi1"),
				KeySchema: []types.KeySchemaElement{
					{AttributeName: aws.String("gsi1pk"), KeyType: types.KeyTypeHash},
					{AttributeName: aws.String("gsi1sk"), KeyType: types.KeyTypeRange}},
				Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll}},
			{IndexName: aws.String("gsi2"),
				KeySchema: []types.KeySchemaElement{
					{AttributeName: aws.String("gsi2pk"), KeyType: types.KeyTypeHash}},
				Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll}},
		},
		BillingMode: types.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatalf("建授权码表: %v", err)
	}
	if _, err = db.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName:               aws.String(cards),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{AttributeName: aws.String("ttl"), Enabled: &ttl},
	}); err != nil {
		t.Fatalf("开 TTL: %v", err)
	}
	_, err = db.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(audit),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange}},
		BillingMode: types.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatalf("建审计表: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = db.DeleteTable(c, &dynamodb.DeleteTableInput{TableName: aws.String(cards)})
		_, _ = db.DeleteTable(c, &dynamodb.DeleteTableInput{TableName: aws.String(audit)})
	})
}

func putItem(t *testing.T, db *dynamodb.Client, table string, item map[string]types.AttributeValue) {
	t.Helper()
	if _, err := db.PutItem(context.Background(), &dynamodb.PutItemInput{
		TableName: aws.String(table), Item: item}); err != nil {
		t.Fatalf("seed %s: %v", table, err)
	}
}

func getItem(t *testing.T, db *dynamodb.Client, table, pk string) map[string]types.AttributeValue {
	t.Helper()
	res, err := db.GetItem(context.Background(), &dynamodb.GetItemInput{
		TableName:      aws.String(table),
		Key:            map[string]types.AttributeValue{"pk": mkS(pk)},
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		t.Fatalf("getItem %s/%s: %v", table, pk, err)
	}
	return res.Item // 不存在时 nil
}

func scanByPK(t *testing.T, db *dynamodb.Client, table string) map[string]map[string]types.AttributeValue {
	t.Helper()
	items, err := scanAll(context.Background(), db, table)
	if err != nil {
		t.Fatalf("scan %s: %v", table, err)
	}
	m := make(map[string]map[string]types.AttributeValue, len(items))
	for _, it := range items {
		m[pkOf(it)] = it
	}
	return m
}

// seedCards 造 cardkey 表旧格式全谱:3 激活卡 + 1 未激活卡 + params + nonce + rl + 2 残留。
func seedCards(t *testing.T, db *dynamodb.Client, table string) {
	act := func(key, pke, batch string) map[string]types.AttributeValue {
		return map[string]types.AttributeValue{
			"pk": mkS("fengshen#" + key), "status": mkS("bound"),
			"machine_hash": mkS("mh-" + key), "gen": mkN("1"), "valid_days": mkN("30"),
			"activated_at": mkN("1700000000"), "expires_at": mkN("1800000000"),
			"batch": mkS(batch), "created_at": mkN("1690000000"),
			"param_key_enc": mkS(pke), "verify_count": mkN("5"),
			"first_verify_at": mkN("1700000100"), "last_verify_at": mkN("1700000200"),
			"unbind_count": mkN("0"),
			"gsi1pk":       mkS("fengshen#bound"), "gsi1sk": mkN("1690000000"), "gsi2pk": mkS("fengshen#" + batch),
			"legacy_note": mkS("keepme-" + key), // 未知属性:验证 raw-map 迁移不丢字段
		}
	}
	putItem(t, db, table, act(keyA, pkeA, "BATCH1"))
	putItem(t, db, table, act(keyB, pkeB, "BATCH1"))
	putItem(t, db, table, act(keyC, pkeC, "BATCH2"))
	// 未激活卡(无 param_key_enc)
	putItem(t, db, table, map[string]types.AttributeValue{
		"pk": mkS("fengshen#" + keyD), "status": mkS("inactive"),
		"gen": mkN("0"), "valid_days": mkN("30"), "batch": mkS("BATCH2"),
		"created_at": mkN("1690000000"), "verify_count": mkN("0"), "unbind_count": mkN("0"),
		"gsi1pk": mkS("fengshen#inactive"), "gsi1sk": mkN("1690000000"), "gsi2pk": mkS("fengshen#BATCH2"),
	})
	// 参数库行
	putItem(t, db, table, map[string]types.AttributeValue{
		"pk": mkS("fengshen#__params__"), "version": mkN("7"), "payload": mkS(`{"concat":1}`),
	})
	// nonce 行(有 TTL → 跳过,任其自然过期)
	putItem(t, db, table, map[string]types.AttributeValue{
		"pk": mkS("fengshen#nonce#n1"), "ttl": mkN("9999999999"),
	})
	// 限频行(rl# → 本就无前缀,不动)
	putItem(t, db, table, map[string]types.AttributeValue{
		"pk": mkS("rl#" + keyA + "#1.2.3.4"), "count": mkN("3"), "window": mkN("1700000000"),
	})
	// 测试残留(smk490435# → 删除)
	putItem(t, db, table, map[string]types.AttributeValue{"pk": mkS("smk490435#r1"), "junk": mkS("x")})
	putItem(t, db, table, map[string]types.AttributeValue{"pk": mkS("smk490435#r2"), "junk": mkS("y")})
}

var auditSeqTest int64

// seedAuditRow 造一条旧格式审计行:pk=完整前缀键、带 project 列、唯一 sk。
func seedAuditRow(t *testing.T, db *dynamodb.Client, table, pk, actor, action, project string) {
	auditSeqTest++
	item := map[string]types.AttributeValue{
		"pk":     mkS(pk),
		"sk":     mkS(fmt.Sprintf("%013d#%010d#%08x", 1700000000+auditSeqTest, auditSeqTest, auditSeqTest)),
		"actor":  mkS(actor),
		"action": mkS(action),
	}
	if project != "" {
		item["project"] = mkS(project)
	}
	putItem(t, db, table, item)
}

func seedAudit(t *testing.T, db *dynamodb.Client, table string) {
	// 业务审计(fengshen#<pk>,带 project=fengshen 列)
	seedAuditRow(t, db, table, "fengshen#"+keyA, "root", "generate", "fengshen")
	seedAuditRow(t, db, table, "fengshen#__params__", "root", "params_update", "fengshen")
	seedAuditRow(t, db, table, "fengshen#*", "root", "generate", "fengshen")
	// 账号审计(__admin__#root,pk 不变;按 T11 spec 跳过,残留 project 列无害)
	seedAuditRow(t, db, table, "__admin__#root", "root", "admin_create", "__admin__")
}

// TestMigrateIntegration 全谱迁移:dry-run 核对计划 → apply 断言扁平化 + param_key_enc 不变 +
// 卡列表无 rl/nonce/params 泄漏 → 幂等重跑稳定(AC-1/AC-3)。
func TestMigrateIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	cards := fmt.Sprintf("mig_cardkey_%d", suffix)
	audit := fmt.Sprintf("mig_audit_%d", suffix)
	createMigrateTables(t, db, cards, audit)

	seedCards(t, db, cards)
	seedAudit(t, db, audit)

	wantHashes := map[string]string{keyA: sha256hex(pkeA), keyB: sha256hex(pkeB), keyC: sha256hex(pkeC)}

	// ---- 阶段 1:dry-run 只打印计划,绝不写 ----
	var dry bytes.Buffer
	repDry, err := migrate(ctx, db, cards, audit, false, &dry)
	if err != nil {
		t.Fatalf("dry-run migrate: %v", err)
	}
	if repDry.ActivatedCards != 3 {
		t.Errorf("dry ActivatedCards=%d want 3", repDry.ActivatedCards)
	}
	if repDry.CardMigrated != 5 {
		t.Errorf("dry CardMigrated=%d want 5(4 卡 + params)", repDry.CardMigrated)
	}
	if repDry.CardDeletedResidue != 2 {
		t.Errorf("dry CardDeletedResidue=%d want 2", repDry.CardDeletedResidue)
	}
	if repDry.CardSkipNonce != 1 {
		t.Errorf("dry CardSkipNonce=%d want 1", repDry.CardSkipNonce)
	}
	if repDry.CardSkipRL != 1 {
		t.Errorf("dry CardSkipRL=%d want 1", repDry.CardSkipRL)
	}
	if repDry.ResidualFengshen != 5 {
		t.Errorf("dry ResidualFengshen(待迁移)=%d want 5", repDry.ResidualFengshen)
	}
	if repDry.AuditCopied != 3 {
		t.Errorf("dry AuditCopied=%d want 3", repDry.AuditCopied)
	}
	if repDry.AuditSkipFlat != 1 {
		t.Errorf("dry AuditSkipFlat=%d want 1(__admin__# 账号行)", repDry.AuditSkipFlat)
	}
	for _, marker := range []string{"[plan-migrate]", "[plan-del]", "[plan-copy]"} {
		if !strings.Contains(dry.String(), marker) {
			t.Errorf("dry-run 输出应含 %q", marker)
		}
	}
	// dry-run 未落任何写:旧行全在、无扁平行、残留未删
	pksDry := scanByPK(t, db, cards)
	for _, old := range []string{"fengshen#" + keyA, "fengshen#__params__", "fengshen#nonce#n1",
		"rl#" + keyA + "#1.2.3.4", "smk490435#r1", "smk490435#r2"} {
		if _, ok := pksDry[old]; !ok {
			t.Errorf("dry-run 后旧行 %q 不应消失", old)
		}
	}
	if _, ok := pksDry[keyA]; ok {
		t.Error("dry-run 不应写出扁平行")
	}

	// ---- 阶段 2:apply 实际迁移 ----
	var ap bytes.Buffer
	rep, err := migrate(ctx, db, cards, audit, true, &ap)
	if err != nil {
		t.Fatalf("apply migrate: %v", err)
	}
	if !rep.ParamKeyHashOK {
		t.Error("apply 后 ParamKeyHashOK=false(param_key_enc 迁移前后 SHA256 应一致)")
	}
	if rep.ResidualFengshen != 0 {
		t.Errorf("apply 后 ResidualFengshen=%d want 0", rep.ResidualFengshen)
	}
	if rep.ActivatedCards != 3 {
		t.Errorf("apply ActivatedCards=%d want 3", rep.ActivatedCards)
	}
	if rep.CardMigrated != 5 || rep.CardDeletedResidue != 2 {
		t.Errorf("apply CardMigrated=%d(want 5) CardDeletedResidue=%d(want 2)", rep.CardMigrated, rep.CardDeletedResidue)
	}
	if rep.AuditCopied != 3 {
		t.Errorf("apply AuditCopied=%d want 3", rep.AuditCopied)
	}
	// 工具自校验的哈希表须与独立计算的基线一致
	if !hashesEqual(rep.ParamKeyHashes, wantHashes) {
		t.Errorf("apply ParamKeyHashes=%v want %v", rep.ParamKeyHashes, wantHashes)
	}

	// 卡行:pk 扁平化、gsi 剥前缀、param_key_enc 与未知属性逐字节保留、旧行删除
	gotA := getItem(t, db, cards, keyA)
	if gotA == nil {
		t.Fatalf("apply 后扁平卡行 %q 应存在", keyA)
	}
	if s := strAttr(gotA, "param_key_enc"); s != pkeA {
		t.Errorf("keyA param_key_enc=%q want %q(逐字节保留)", s, pkeA)
	}
	if s := strAttr(gotA, "gsi1pk"); s != "bound" {
		t.Errorf("keyA gsi1pk=%q want bound(剥前缀)", s)
	}
	if s := strAttr(gotA, "gsi2pk"); s != "BATCH1" {
		t.Errorf("keyA gsi2pk=%q want BATCH1(剥前缀)", s)
	}
	if s := strAttr(gotA, "legacy_note"); s != "keepme-"+keyA {
		t.Errorf("keyA legacy_note=%q(未知属性应经 raw-map 保留)", s)
	}
	if getItem(t, db, cards, "fengshen#"+keyA) != nil {
		t.Error("apply 后旧行 fengshen#keyA 应已删除")
	}
	// 独立复核 3 张激活卡 param_key_enc 的 SHA256
	for _, kc := range []struct{ key, pke string }{{keyA, pkeA}, {keyB, pkeB}, {keyC, pkeC}} {
		it := getItem(t, db, cards, kc.key)
		if it == nil {
			t.Fatalf("激活卡 %q 迁移后应存在", kc.key)
		}
		if h := sha256hex(strAttr(it, "param_key_enc")); h != sha256hex(kc.pke) {
			t.Errorf("卡 %q param_key_enc SHA256 迁移后变化", kc.key)
		}
	}
	// params 行扁平化、payload 保留
	if p := getItem(t, db, cards, "__params__"); p == nil {
		t.Error("apply 后 __params__ 行应存在")
	} else if strAttr(p, "payload") != `{"concat":1}` {
		t.Errorf("__params__ payload 未保留: %q", strAttr(p, "payload"))
	}
	if getItem(t, db, cards, "fengshen#__params__") != nil {
		t.Error("apply 后旧 fengshen#__params__ 应已删除")
	}
	// nonce/rl 跳过、残留删除
	if getItem(t, db, cards, "fengshen#nonce#n1") == nil {
		t.Error("nonce 行应跳过(保留待 TTL 过期)")
	}
	if getItem(t, db, cards, "rl#"+keyA+"#1.2.3.4") == nil {
		t.Error("rl 行应原样保留")
	}
	if getItem(t, db, cards, "smk490435#r1") != nil || getItem(t, db, cards, "smk490435#r2") != nil {
		t.Error("smk490435# 残留行应已删除")
	}

	// 卡列表(有 status 属性的行)= 恰好 4 张扁平卡,无 rl/nonce/params/残留泄漏(AC-3)
	cardList := listCardKeys(t, db, cards)
	want := map[string]bool{keyA: true, keyB: true, keyC: true, keyD: true}
	if len(cardList) != len(want) {
		t.Errorf("卡列表数=%d want %d: %v", len(cardList), len(want), cardList)
	}
	for _, k := range cardList {
		if !want[k] {
			t.Errorf("卡列表泄漏非卡行 %q(不应含 rl/nonce/params/残留)", k)
		}
	}

	// 审计:业务行 Put 裸 pk 副本(去 project 列)、旧行保留;账号行不动
	auditItems, err := scanAll(ctx, db, audit)
	if err != nil {
		t.Fatalf("scan audit: %v", err)
	}
	byPK := map[string][]map[string]types.AttributeValue{}
	for _, it := range auditItems {
		byPK[pkOf(it)] = append(byPK[pkOf(it)], it)
	}
	// 新扁平业务副本存在且无 project 列
	for _, pk := range []string{keyA, "__params__", "*"} {
		rows := byPK[pk]
		if len(rows) == 0 {
			t.Errorf("审计扁平副本 %q 应存在", pk)
			continue
		}
		if _, has := rows[0]["project"]; has {
			t.Errorf("审计扁平副本 %q 不应含 project 列", pk)
		}
	}
	// 旧 fengshen# 业务行保留(append-only,不删)
	for _, pk := range []string{"fengshen#" + keyA, "fengshen#__params__", "fengshen#*"} {
		rows := byPK[pk]
		if len(rows) == 0 {
			t.Errorf("旧审计行 %q 应保留(不删)", pk)
			continue
		}
		if _, has := rows[0]["project"]; !has {
			t.Errorf("旧审计行 %q 应仍带原 project 列(未被触碰)", pk)
		}
	}
	// 账号审计行 pk 不变、被跳过(spec:T11 只处理 fengshen# 行)
	if rows := byPK["__admin__#root"]; len(rows) != 1 {
		t.Errorf("__admin__#root 账号审计行数=%d want 1(跳过不动)", len(rows))
	}

	// ---- 阶段 3:幂等重跑 apply,数据安全且稳定 ----
	var re bytes.Buffer
	repRe, err := migrate(ctx, db, cards, audit, true, &re)
	if err != nil {
		t.Fatalf("幂等重跑 migrate: %v", err)
	}
	if !repRe.ParamKeyHashOK || repRe.ResidualFengshen != 0 {
		t.Errorf("重跑后 ParamKeyHashOK=%v ResidualFengshen=%d(want true/0)", repRe.ParamKeyHashOK, repRe.ResidualFengshen)
	}
	if repRe.CardMigrated != 0 {
		t.Errorf("重跑 CardMigrated=%d want 0(卡行已扁平 → 跳过)", repRe.CardMigrated)
	}
	if repRe.CardSkipFlat != 5 {
		t.Errorf("重跑 CardSkipFlat=%d want 5(4 卡 + params 已扁平)", repRe.CardSkipFlat)
	}
	if repRe.AuditAlready != 3 {
		t.Errorf("重跑 AuditAlready=%d want 3(裸副本已存在 → 条件失败跳过)", repRe.AuditAlready)
	}
	if repRe.AuditCopied != 0 {
		t.Errorf("重跑 AuditCopied=%d want 0", repRe.AuditCopied)
	}
	// 数据未被重跑破坏
	if s := strAttr(getItem(t, db, cards, keyA), "param_key_enc"); s != pkeA {
		t.Errorf("重跑后 keyA param_key_enc=%q want %q", s, pkeA)
	}
	if n := len(scanByPK(t, db, audit)); n != 7 {
		t.Errorf("重跑后审计行数=%d want 7(3 旧 + 3 副本 + 1 账号,无重复)", n)
	}
}

// listCardKeys 模拟 listScan 的正向判定(仅卡行有 status 属性),返回其 pk 列表。
func listCardKeys(t *testing.T, db *dynamodb.Client, table string) []string {
	t.Helper()
	items, err := scanAll(context.Background(), db, table)
	if err != nil {
		t.Fatalf("scan %s: %v", table, err)
	}
	var keys []string
	for _, it := range items {
		if _, ok := it["status"]; ok { // attribute_exists(status) 正向筛卡行
			keys = append(keys, pkOf(it))
		}
	}
	return keys
}

func strAttr(it map[string]types.AttributeValue, k string) string {
	if it == nil {
		return ""
	}
	if s, ok := it[k].(*types.AttributeValueMemberS); ok {
		return s.Value
	}
	return ""
}
