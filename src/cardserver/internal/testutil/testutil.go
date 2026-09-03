// Package testutil DynamoDB Local 容器测试基建:双表建表/teardown/固定时钟。
// 环境:DDB_ENDPOINT 指向容器(默认 http://127.0.0.1:8000),
// 容器由测试脚本负责拉起(docker run -p 8000 amazon/dynamodb-local)。
package testutil

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/cardserver/internal/core"
)

const (
	TableCards = "test_cardkey"
	TableAudit = "test_cardkey_audit"
)

// NewServer 建测试 Server:唯一表名(并行测试隔离)+ 固定时钟 + 测试密钥。
func NewServer(t *testing.T) *core.Server {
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
	suffix := time.Now().UnixNano()
	s := &core.Server{
		DB:         dynamodb.NewFromConfig(cfg),
		TableCards: TableCards + "_" + itoa(suffix),
		TableAudit: TableAudit + "_" + itoa(suffix),
		AdminToken: "test-admin-token",
		MasterKey:  []byte("0123456789abcdef0123456789abcdef"),
		Now:        time.Now,
	}
	createTables(t, s)
	t.Cleanup(func() { dropTables(s) })
	return s
}

// FixNow 固定时钟(返回推进函数,测试时间旅行用)。
func FixNow(s *core.Server, base time.Time) func(d time.Duration) {
	cur := base
	s.Now = func() time.Time { return cur }
	return func(d time.Duration) { cur = cur.Add(d) }
}

func createTables(t *testing.T, s *core.Server) {
	t.Helper()
	ctx := context.Background()
	ttl := true
	_, err := s.DB.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(s.TableCards),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("gsi1pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("gsi1sk"), AttributeType: types.ScalarAttributeTypeN},
			{AttributeName: aws.String("gsi2pk"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
		},
		GlobalSecondaryIndexes: []types.GlobalSecondaryIndex{
			{
				IndexName: aws.String("gsi1"),
				KeySchema: []types.KeySchemaElement{
					{AttributeName: aws.String("gsi1pk"), KeyType: types.KeyTypeHash},
					{AttributeName: aws.String("gsi1sk"), KeyType: types.KeyTypeRange},
				},
				Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
			},
			{
				IndexName: aws.String("gsi2"),
				KeySchema: []types.KeySchemaElement{
					{AttributeName: aws.String("gsi2pk"), KeyType: types.KeyTypeHash},
				},
				Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
			},
		},
		BillingMode: types.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatalf("建卡密表: %v", err)
	}
	_, err = s.DB.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName: aws.String(s.TableCards),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{
			AttributeName: aws.String("ttl"), Enabled: &ttl,
		},
	})
	if err != nil {
		t.Fatalf("开 TTL: %v", err)
	}
	_, err = s.DB.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(s.TableAudit),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange},
		},
		BillingMode: types.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatalf("建审计表: %v", err)
	}
}

func dropTables(s *core.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = s.DB.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(s.TableCards)})
	_, _ = s.DB.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(s.TableAudit)})
}

func itoa(v int64) string {
	digits := "0123456789"
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = digits[v%10]
		v /= 10
	}
	return string(buf[i:])
}
