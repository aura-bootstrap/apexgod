package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	keyA = "XG5F-75XB-B52F-MQC1" // 裸键卡(待改名)
	keyB = "XG5F-75XB-B52F-MQC2" // 已带前缀卡(应跳过)

	pkeA = "ZW5jLXBhcmFtLWtleS1BQUFBQUFBQUFBQUFBQUFB"
	pkeB = "ZW5jLXBhcmFtLWtleS1CQkJCQkJCQkJCQkJCQkJC"
)

// testDB 与 migrateredimo 同约定:DDB_ENDPOINT 未设则 skip。
func testDB(t *testing.T) *dynamodb.Client {
	t.Helper()
	ep := getenv("DDB_ENDPOINT")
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

// createRedimoTable 建与生产同构的 redimo 单表(pk(B)+sk(B),TTL on exp),纳秒后缀隔离。
func createRedimoTable(t *testing.T, db *dynamodb.Client, table string) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.CreateTable(ctx, &dynamodb.CreateTableInput{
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
		t.Fatalf("建表 %s: %v", table, err)
	}
	ttl := true
	if _, err := db.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName:               aws.String(table),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{AttributeName: aws.String("exp"), Enabled: &ttl},
	}); err != nil {
		t.Fatalf("开 TTL: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = db.DeleteTable(c, &dynamodb.DeleteTableInput{TableName: aws.String(table)})
	})
}

// TestMigratePrefixIntegration:dry-run 不写 → apply 原样改名(字节/S/N/TTL 契约) →
// 挂 core.Server 过真实业务路径 → 幂等重跑稳定。
func TestMigratePrefixIntegration(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	table := fmt.Sprintf("migpfx_redimo_%d", time.Now().UnixNano())
	createRedimoTable(t, db, table)
	cli := redimo.NewClient(db).Table(table).StronglyConsistent()

	// ---- 造数:裸键全谱(卡/批次/参数/审计) + 临时键 + 已带前缀键 ----
	cardA := core.MarshalStoredCard(&core.Card{
		PK: keyA, Status: core.StatusBound, MachineHash: "mh-" + keyA,
		Gen: 1, ValidDays: 30, Batch: "BATCH1", CreatedAt: 1690000000,
		ActivatedAt: 1700000000, ExpiresAt: 1800000000, ParamKeyEnc: pkeA,
	})
	mustSet(t, cli, "card:"+keyA, cardA)
	mustSet(t, cli, "batch:seq", redimo.IntValue{I: 41})
	mustSet(t, cli, "params:current", core.MarshalStoredParams(7, json.RawMessage(`{"concat":1}`)))
	auditBody := core.MarshalStoredAudit("root", "generate", keyA, "", "d-gen", 1700000001)
	if _, err := cli.HSET("audit:"+keyA, "001700000001#0000000001#00000001", auditBody); err != nil {
		t.Fatalf("seed 审计: %v", err)
	}
	mustSet(t, cli, "nonce:n1", "1")                                        // 临时键:应跳过
	mustSet(t, cli, "rl:verify:"+keyA+":1700000000", redimo.IntValue{I: 3}) // 限频键:应跳过
	mustSet(t, cli, keyNS+"card:"+keyB, core.MarshalStoredCard(&core.Card{
		PK: keyB, Status: core.StatusInactive, Gen: 0, ValidDays: 30,
		Batch: "BATCH1", CreatedAt: 1690000000,
	})) // 已带前缀:应跳过

	// ---- 阶段 1:dry-run 只打印计划,绝不写 ----
	var dry bytes.Buffer
	repDry, err := migrate(ctx, db, table, false, &dry)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if repDry.Renamed != 4 {
		t.Errorf("dry 计划改名键数=%d want 4(card/batch:seq/params:current/audit)", repDry.Renamed)
	}
	if repDry.SkipTemp == 0 || repDry.SkipPrefixed == 0 {
		t.Errorf("dry 跳过: temp=%d prefixed=%d(均应 >0)", repDry.SkipTemp, repDry.SkipPrefixed)
	}
	if rv, _ := cli.GET(keyNS + "card:" + keyA); !rv.Empty() {
		t.Error("dry-run 不应写前缀键")
	}
	if rv, _ := cli.GET("card:" + keyA); rv.String() != cardA {
		t.Error("dry-run 不应动裸键")
	}

	// ---- 阶段 2:apply 改名,值逐字节保留 ----
	var ap bytes.Buffer
	rep, err := migrate(ctx, db, table, true, &ap)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if rep.Renamed != 4 || rep.Residual != 0 {
		t.Fatalf("apply: renamed=%d(4) residual=%d(0)", rep.Renamed, rep.Residual)
	}
	if rv, _ := cli.GET(keyNS + "card:" + keyA); rv.String() != cardA {
		t.Errorf("改名后卡字节不符: %q", rv.String())
	}
	if rv, _ := cli.GET(keyNS + "batch:seq"); rv.Int() != 41 {
		t.Errorf("batch:seq 改名后 Int()=%d want 41(N 类型必须保留)", rv.Int())
	}
	if n, _ := cli.HLEN(keyNS + "audit:" + keyA); n != 1 {
		t.Errorf("审计改名后 HLEN=%d want 1", n)
	}
	// 裸键全部消失
	for _, k := range []string{"card:" + keyA, "batch:seq", "params:current"} {
		if rv, _ := cli.GET(k); !rv.Empty() {
			t.Errorf("裸键 %s 应已删除", k)
		}
	}
	if n, _ := cli.HLEN("audit:" + keyA); n != 0 {
		t.Errorf("裸审计键应已删除: HLEN=%d", n)
	}
	// 临时键原位不动
	if rv, _ := cli.GET("nonce:n1"); rv.Empty() {
		t.Error("nonce 临时键不应被改名/删除")
	}
	if rv, _ := cli.GET("rl:verify:" + keyA + ":1700000000"); rv.Int() != 3 {
		t.Errorf("rl 临时键不应被动: Int()=%d want 3", rv.Int())
	}
	// 已带前缀键未被二次改名
	if rv, _ := cli.GET(keyNS + "card:" + keyB); rv.Empty() {
		t.Error("已带前缀的卡键不应被动")
	}
	if rv, _ := cli.GET(keyNS + keyNS + "card:" + keyB); !rv.Empty() {
		t.Error("不得出现双前缀键")
	}

	// ---- 阶段 3:挂 core.Server,改名后数据必须过真实业务路径 ----
	srv := &core.Server{Now: func() time.Time { return time.Unix(1710000000, 0) }}
	srv.AttachStore(db, table)
	c, err := srv.GetCard(ctx, keyA)
	if err != nil || c == nil {
		t.Fatalf("改名卡 GetCard: c=%v err=%v", c, err)
	}
	if c.ParamKeyEnc != pkeA || c.MachineHash != "mh-"+keyA || c.Status != core.StatusBound {
		t.Errorf("改名卡字段不符: pke=%q mh=%q status=%q", c.ParamKeyEnc, c.MachineHash, c.Status)
	}
	if p, err := srv.GetParams(ctx, core.ConfigTrackV2); err != nil || p.Version != 7 || paramsWithoutGeneration(t, p.Payload) != `{"concat":1}` {
		t.Errorf("GetParams: %+v err=%v", p, err)
	}
	if n, err := srv.BatchNext(ctx); err != nil || n != 42 {
		t.Errorf("BatchNext=%d,%v want 42(改名值 41 +1)", n, err)
	}
	al, err := srv.AuditList(ctx, keyA)
	if err != nil || len(al) != 1 || al[0]["action"] != "generate" {
		t.Errorf("AuditList: %+v err=%v", al, err)
	}

	// ---- 阶段 4:幂等重跑(BatchNext 只读不落库,计数器仍是 41;重跑不得动它) ----
	var re bytes.Buffer
	repRe, err := migrate(ctx, db, table, true, &re)
	if err != nil {
		t.Fatalf("幂等重跑: %v", err)
	}
	if repRe.Renamed != 0 || repRe.Residual != 0 {
		t.Errorf("重跑: renamed=%d(0) residual=%d(0)", repRe.Renamed, repRe.Residual)
	}
	if rv, _ := cli.GET(keyNS + "batch:seq"); rv.Int() != 41 {
		t.Errorf("重跑破坏计数器: Int()=%d want 41", rv.Int())
	}
	if c2, _ := srv.GetCard(ctx, keyA); c2 == nil || c2.ParamKeyEnc != pkeA {
		t.Errorf("重跑破坏卡数据: %+v", c2)
	}
}

func mustSet(t *testing.T, cli redimo.Client, key string, val any) {
	t.Helper()
	if _, err := cli.SET(key, val); err != nil {
		t.Fatalf("seed %s: %v", key, err)
	}
}

func getenv(k string) string { return envOr(k, "") }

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
