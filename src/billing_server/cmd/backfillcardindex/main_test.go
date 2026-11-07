package main

import (
	"bytes"
	"context"
	"errors"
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

func testDB(t *testing.T) *dynamodb.Client {
	t.Helper()
	endpoint := os.Getenv("DDB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DDB_ENDPOINT 未设置(需要 DynamoDB Local 容器)")
	}
	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
		config.WithBaseEndpoint(endpoint),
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

func createTestTable(t *testing.T, db *dynamodb.Client) string {
	t.Helper()
	table := fmt.Sprintf("backfill_card_index_%d", time.Now().UnixNano())
	_, err := db.CreateTable(context.Background(), &dynamodb.CreateTableInput{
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
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = db.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(table)})
	})
	return table
}

func seedLegacyCard(t *testing.T, db *dynamodb.Client, table string, card *core.Card) {
	t.Helper()
	client := redimo.NewClient(db).Table(table).StronglyConsistent()
	key := "fengshen-slicer:card:" + card.PK
	if _, err := client.CreateTypeIfAbsent(key, redimo.TypeString, 0, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SET(key, core.MarshalStoredCard(card)); err != nil {
		t.Fatal(err)
	}
}

func TestBackfillDryRunApplyAndIdempotent(t *testing.T) {
	db := testDB(t)
	table := createTestTable(t, db)
	cards := []*core.Card{
		{PK: "OLD1-0000-0000-0001", Status: core.StatusInactive, Batch: "old", ValidDays: 30, CreatedAt: 100},
		{PK: "OLD2-0000-0000-0002", Status: core.StatusBound, Batch: "old", ValidDays: 30, CreatedAt: 200, MachineHash: "ABCD111122223333"},
	}
	for _, card := range cards {
		seedLegacyCard(t, db, table, card)
	}
	server := &core.Server{}
	server.AttachStore(db, table)
	if err := server.SetCardIndexReady(context.Background()); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	dry, err := backfill(context.Background(), db, table, false, &output)
	if err != nil {
		t.Fatal(err)
	}
	_, indexes, err := loadState(context.Background(), db, table)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Cards != 2 || dry.Repaired != 0 || len(indexes) != 0 || dry.Ready {
		t.Fatalf("dry-run 不得写: report=%+v indexes=%v", dry, indexes)
	}
	if _, err := server.ListCards(context.Background(), core.CardFilter{Batch: "old", Limit: 50}); err != nil {
		t.Fatalf("dry-run 不得清除既有 ready: %v", err)
	}

	applied, err := backfill(context.Background(), db, table, true, &output)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Cards != 2 || applied.Repaired != 2 || !applied.Verified || !applied.Ready {
		t.Fatalf("apply 报告错误: %+v", applied)
	}
	list, err := server.ListCards(context.Background(), core.CardFilter{Batch: "old", Limit: 50})
	if err != nil || len(list.Cards) != 2 {
		t.Fatalf("回填后索引列表错误: cards=%v err=%v", list, err)
	}

	again, err := backfill(context.Background(), db, table, true, &output)
	if err != nil {
		t.Fatal(err)
	}
	if again.Complete != 2 || again.Repaired != 0 || !again.Verified || !again.Ready {
		t.Fatalf("重复 apply 应幂等: %+v", again)
	}
}

func TestBackfillEmptyTableMarksReadyAndListsEmpty(t *testing.T) {
	db := testDB(t)
	table := createTestTable(t, db)
	server := &core.Server{}
	server.AttachStore(db, table)
	if _, err := server.ListCards(context.Background(), core.CardFilter{Limit: 50}); err == nil {
		t.Fatal("空表未初始化时应触发 ready 门禁")
	}
	report, err := backfill(context.Background(), db, table, true, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Cards != 0 || !report.Verified || !report.Ready {
		t.Fatalf("空表回填报告错误: %+v", report)
	}
	list, err := server.ListCards(context.Background(), core.CardFilter{Limit: 50})
	if err != nil || list == nil || len(list.Cards) != 0 {
		t.Fatalf("空表初始化后应返回空列表: list=%v err=%v", list, err)
	}
}

func TestBackfillRetriesConcurrentSnapshotChange(t *testing.T) {
	db := testDB(t)
	table := createTestTable(t, db)
	card := &core.Card{PK: "RACE-0000-0000-0001", Status: core.StatusInactive, Batch: "race", ValidDays: 30, CreatedAt: 100}
	seedLegacyCard(t, db, table, card)
	called := false
	report, err := backfillWithHook(context.Background(), db, table, true, &bytes.Buffer{}, func(key string) error {
		if called {
			return nil
		}
		called = true
		updated := *card
		updated.Status = core.StatusBanned
		updated.Gen++
		_, err := db.UpdateItem(context.Background(), &dynamodb.UpdateItemInput{
			TableName: aws.String(table),
			Key: map[string]types.AttributeValue{
				"pk": &types.AttributeValueMemberB{Value: []byte("fengshen-slicer:card:" + key)},
				"sk": &types.AttributeValueMemberB{Value: []byte{0x00}},
			},
			UpdateExpression:         aws.String("SET #val = :val"),
			ExpressionAttributeNames: map[string]string{"#val": "val"},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":val": &types.AttributeValueMemberS{Value: core.MarshalStoredCard(&updated)},
			},
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Conflicts != 1 || report.Repaired != 1 || !report.Ready {
		t.Fatalf("并发重试报告错误: %+v", report)
	}
	server := &core.Server{}
	server.AttachStore(db, table)
	list, err := server.ListCards(context.Background(), core.CardFilter{Status: core.StatusBanned, Limit: 50})
	if err != nil || len(list.Cards) != 1 || list.Cards[0].PK != card.PK {
		t.Fatalf("应按并发后的新快照建索引: list=%v err=%v", list, err)
	}
}

func TestBackfillFailureLeavesIndexUnready(t *testing.T) {
	db := testDB(t)
	table := createTestTable(t, db)
	card := &core.Card{PK: "FAIL-0000-0000-0001", Status: core.StatusInactive, Batch: "fail", ValidDays: 30, CreatedAt: 100}
	seedLegacyCard(t, db, table, card)
	server := &core.Server{}
	server.AttachStore(db, table)
	if err := server.SetCardIndexReady(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := backfillWithHook(context.Background(), db, table, true, &bytes.Buffer{}, func(string) error {
		return errors.New("stop")
	})
	if err == nil {
		t.Fatal("钩子失败应终止回填")
	}
	if _, err := server.ListCards(context.Background(), core.CardFilter{Limit: 50}); err == nil {
		t.Fatal("回填失败后不得恢复 ready")
	}
}
