// Package testutil DynamoDB Local 容器测试基建:三表建表/teardown/固定时钟。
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
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"fengshen-slicer/cardserver/internal/core"
)

const (
	TableCards = "test_cardkey"
	TableAudit = "test_cardkey_audit"
	TableUsers = "test_admin_user"
	TableParamsHist = "test_params_hist"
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
		TableUsers: TableUsers + "_" + itoa(suffix),
		TableParamsHist: TableParamsHist + "_" + itoa(suffix),
		SessionKey: []byte("fedcba9876543210fedcba9876543210"),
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

// SeedUser 直接落一个管理员账户(绕过 CreateAdmin),用于测试登录/角色闸/乐观锁。
// role 取 core.RoleRoot / core.RoleAdmin。
func SeedUser(t *testing.T, s *core.Server, username, pw, role string) {
	t.Helper()
	salt, err := core.GenSalt()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := core.HashPassword(pw, salt)
	if err != nil {
		t.Fatal(err)
	}
	now := s.Now().Unix()
	u := core.User{
		Username: username, Role: role, PassHash: hash, Status: core.UserActive,
		PassEpoch: 1, Version: 1, CreatedAt: now, CreatedBy: "test", UpdatedAt: now,
	}
	av, err := attributevalue.MarshalMap(u)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.PutItem(context.Background(), &dynamodb.PutItemInput{
		TableName: aws.String(s.TableUsers), Item: av,
	}); err != nil {
		t.Fatal(err)
	}
}

// LoginToken 走真实登录 + 会话签发,返回可直接放进 Authorization 的 Bearer 令牌。
func LoginToken(t *testing.T, s *core.Server, username, pw string) string {
	t.Helper()
	u, err := s.Login(context.Background(), username, pw)
	if err != nil {
		t.Fatalf("login %s: %v", username, err)
	}
	tok, err := s.IssueSession(u)
	if err != nil {
		t.Fatal(err)
	}
	return tok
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
		t.Fatalf("建授权码表: %v", err)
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
	_, err = s.DB.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(s.TableUsers),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("username"), AttributeType: types.ScalarAttributeTypeS},
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("username"), KeyType: types.KeyTypeHash},
		},
		BillingMode: types.BillingModePayPerRequest,
	})
	if err != nil {
		t.Fatalf("建管理员表: %v", err)
	}
	_, err = s.DB.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(s.TableParamsHist),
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
		t.Fatalf("建参数历史表: %v", err)
	}
	_, err = s.DB.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName: aws.String(s.TableParamsHist),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{
			AttributeName: aws.String("ttl"), Enabled: &ttl,
		},
	})
	if err != nil {
		t.Fatalf("开历史表 TTL: %v", err)
	}
}

func dropTables(s *core.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = s.DB.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(s.TableCards)})
	_, _ = s.DB.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(s.TableAudit)})
	_, _ = s.DB.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(s.TableUsers)})
	_, _ = s.DB.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(s.TableParamsHist)})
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
