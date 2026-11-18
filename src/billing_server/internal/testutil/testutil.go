// Package testutil DynamoDB Local 容器测试基建:单表 redimo 建表/teardown/固定时钟。
// 运行环境由 FENGSHEN_SLICER_RUNTIME=test 选中,容器地址/表名走 profile 与
// FENGSHEN_SLICER_DDB_* 覆盖键;容器由测试脚本负责拉起(docker run amazon/dynamodb-local)。
package testutil

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	redimo "github.com/aura-studio/redimo/v2"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go/middleware"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/runtime"
)

const TableRedimo = "test_redimo"

// LocalDB 建本地测试客户端;未选 test 运行环境时跳过(需要 DynamoDB Local 容器)。
// 全部集成测试共用这一条路径,避免各自读环境变量造成门禁不一致。
func LocalDB(t *testing.T, options ...func(*middleware.Stack) error) (*dynamodb.Client, runtime.Profile) {
	t.Helper()
	profile, err := runtime.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !profile.Local() {
		t.Skipf("%s 未选本地运行环境(需要 DynamoDB Local 容器)", runtime.EnvironmentVariable)
	}
	cfg, err := config.LoadDefaultConfig(context.Background(),
		append(profile.DynamoOptions(), config.WithAPIOptions(options))...)
	if err != nil {
		t.Fatal(err)
	}
	return dynamodb.NewFromConfig(cfg), profile
}

// NewServer 建测试 Server:唯一表名(并行测试隔离)+ 固定时钟 + profile 密钥。
func NewServer(t *testing.T) *core.Server {
	t.Helper()
	return NewServerWithAPIOptions(t)
}

func NewServerWithAPIOptions(t *testing.T, options ...func(*middleware.Stack) error) *core.Server {
	t.Helper()
	db, profile := LocalDB(t, options...)
	masterKey, err := core.DecodeKey("secrets.masterKey", profile.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	sessionKey, err := core.DecodeKey("secrets.sessionKey", profile.SessionKey)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	suffix := time.Now().UnixNano()
	s := &core.Server{
		SessionKey: sessionKey,
		MasterKey:  masterKey,
		Now:        time.Now,
	}
	s.AttachStore(db, TableRedimo+"_"+itoa(suffix))
	createTable(t, s)
	if err := s.SetCardIndexReady(ctx); err != nil {
		t.Fatalf("设置授权码索引 ready: %v", err)
	}
	t.Cleanup(func() { dropTable(s) })
	return s
}

// FixNow 固定时钟(返回推进函数,测试时间旅行用)。store 时钟经闭包跟随 s.Now,一并冻结。
func FixNow(s *core.Server, base time.Time) func(d time.Duration) {
	cur := base
	s.Now = func() time.Time { return cur }
	return func(d time.Duration) { cur = cur.Add(d) }
}

// redimoClient 测试种子直写用(绕过 Server 业务方法,精确控制落库形态)。
func redimoClient(s *core.Server) redimo.Client {
	return redimo.NewClient(s.DB).Table(s.TableRedimo).StronglyConsistent()
}

// userSeed 与 core 的 userStored 落库契约逐字段同序(map 序列化按字母序排键,
// 与 struct 声明序字节不同,会让整值 CAS 基线永不匹配——种子必须同字节)。
type userSeed struct {
	Username  string `json:"username"`
	Role      string `json:"role"`
	PassHash  string `json:"pass_hash"`
	Status    string `json:"status"`
	PassEpoch int64  `json:"pass_epoch"`
	Version   int64  `json:"version"`
	CreatedAt int64  `json:"created_at"`
	CreatedBy string `json:"created_by,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

// SeedUser 直接落一个管理员账户(绕过 CreateAdmin),用于测试登录/角色闸/乐观锁。
// role 取 core.RoleRoot / core.RoleAdmin。JSON 形态与 store 的 userStored 落库契约一致。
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
	body, err := json.Marshal(userSeed{
		Username: username, Role: role, PassHash: hash, Status: core.UserActive,
		PassEpoch: 1, Version: 1, CreatedAt: now, CreatedBy: "test", UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	cli := redimoClient(s)
	key := "fengshen-slicer:user:" + username
	if _, err := cli.CreateTypeIfAbsent(key, redimo.TypeString, 0, now); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET(key, string(body)); err != nil {
		t.Fatal(err)
	}
}

// paramsHistSeed 与 core 的 paramsHistStored 落库契约逐字段同序。
type paramsHistSeed struct {
	Version int64           `json:"version"`
	Payload json.RawMessage `json:"payload"`
	SavedAt int64           `json:"saved_at"`
	Actor   string          `json:"actor"`
}

// SeedParamsHist 直接落一条参数历史行(模拟老版本写入的脏数据,回滚剔除测试用)。
// JSON 形态与 store 的 paramsHistStored 落库契约一致。
func SeedParamsHist(t *testing.T, s *core.Server, version int64, payload string, actor string) {
	t.Helper()
	now := s.Now().Unix()
	body, err := json.Marshal(paramsHistSeed{
		Version: version, Payload: json.RawMessage(payload), SavedAt: now, Actor: actor,
	})
	if err != nil {
		t.Fatal(err)
	}
	cli := redimoClient(s)
	key := "fengshen-slicer:params:hist:" + itoa(version)
	if _, err := cli.CreateTypeIfAbsent(key, redimo.TypeString, 0, now); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.SET(key, string(body)); err != nil {
		t.Fatal(err)
	}
}

// StripCardExpiry 模拟旧版解绑抹期:把卡行 JSON 里的 expires_at/activated_at 字段抹掉
// (订正工具 restoreexpiry 的测试造数用)。用正则原位删字段而非 map 重序列化,
// 保持其余字节与 cardStored 结构体序一致,不破坏后续整值 CAS 基线。
func StripCardExpiry(t *testing.T, s *core.Server, cardKey string) {
	t.Helper()
	cli := redimoClient(s)
	key := "fengshen-slicer:card:" + cardKey
	rv, err := cli.GET(key)
	if err != nil {
		t.Fatal(err)
	}
	raw := rv.String()
	stripped := stripExpiryRe.ReplaceAllString(raw, "")
	if stripped == raw {
		t.Fatalf("卡行未见时长字段,无法模拟抹期: %s", raw)
	}
	if _, err := cli.SET(key, stripped); err != nil {
		t.Fatal(err)
	}
}

var stripExpiryRe = regexp.MustCompile(`,"(activated_at|expires_at)":\d+`)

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

// createTable 建 redimo 单表:pk(B)+sk(B),无 GSI/LSI,TTL on exp。
func createTable(t *testing.T, s *core.Server) {
	t.Helper()
	ctx := context.Background()
	_, err := s.DB.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(s.TableRedimo),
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
		t.Fatalf("建 redimo 表: %v", err)
	}
	ttl := true
	if _, err := s.DB.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName: aws.String(s.TableRedimo),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{
			AttributeName: aws.String("exp"), Enabled: &ttl,
		},
	}); err != nil {
		t.Fatalf("开 TTL: %v", err)
	}
}

func dropTable(s *core.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = s.DB.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(s.TableRedimo)})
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
