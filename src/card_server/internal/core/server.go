package core

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

// Server 承载内核全部依赖:DynamoDB 客户端、表名、环境密钥、时钟(可注入)。
type Server struct {
	DB         *dynamodb.Client
	TableCards string // 默认 dynamo_fengshen_cardkey
	TableAudit string // 默认 dynamo_fengshen_cardkey_audit
	TableUsers string // 默认 dynamo_fengshen_admin_user(管理员账户表)

	SessionKey   []byte // 32 字节,会话令牌 HMAC 签名密钥(与 MASTER_KEY 职责分离)
	RootPassword string // 部署期种入 root 的初始密码(仅 EnsureRoot 用,不留存于账户表明文)
	MasterKey    []byte // 32 字节,param_key 信封加密主密钥(环境变量明文注入)

	Now func() time.Time // 时钟注入点(测试固定时钟)

	// Projects 已注册项目号清单(GET /admin/projects 用);由 cmd 入口注入
	// internal/project.ListProjects,避免 core→project 环依赖。nil 时返回空清单。
	Projects func() []string

	mu    sync.Mutex
	nonce map[string]bool // 进程内 nonce 快拒(DynamoDB 条件写仍是权威)
}

// NewServerFromEnv 按环境变量构建:TABLE_CARDS/TABLE_AUDIT/TABLE_USERS/SESSION_KEY/
// ADMIN_ROOT_PASSWORD/MASTER_KEY,DDB_ENDPOINT 非空走本地(开发/测试),AWS_REGION 缺省 us-east-1。
func NewServerFromEnv(ctx context.Context) (*Server, error) {
	mk, err := DecodeKey("MASTER_KEY", os.Getenv("MASTER_KEY"))
	if err != nil {
		return nil, err
	}
	sk, err := DecodeKey("SESSION_KEY", os.Getenv("SESSION_KEY"))
	if err != nil {
		return nil, err
	}
	var opts []func(*config.LoadOptions) error
	if ep := os.Getenv("DDB_ENDPOINT"); ep != "" {
		// 本地 DynamoDB Local:固定 endpoint + 假凭据(不碰 IMDS/真实凭证链)。
		// 注意:DDB Local 未开 -sharedDb 时按 AccessKeyID 分库,
		// 这里必须与 testutil/mktables 用同一对("x"),否则互相看不见表。
		opts = append(opts,
			config.WithBaseEndpoint(ep),
			config.WithRegion(envOr("AWS_REGION", "us-east-1")),
			config.WithCredentialsProvider(aws.CredentialsProviderFunc(
				func(context.Context) (aws.Credentials, error) {
					return aws.Credentials{AccessKeyID: "x", SecretAccessKey: "x"}, nil
				})),
		)
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	s := &Server{
		DB:           dynamodb.NewFromConfig(cfg),
		TableCards:   envOr("TABLE_CARDS", "dynamo_fengshen_cardkey"),
		TableAudit:   envOr("TABLE_AUDIT", "dynamo_fengshen_cardkey_audit"),
		TableUsers:   envOr("TABLE_USERS", "dynamo_fengshen_admin_user"),
		SessionKey:   sk,
		RootPassword: os.Getenv("ADMIN_ROOT_PASSWORD"),
		MasterKey:    mk,
		Now:          time.Now,
		nonce:        map[string]bool{},
	}
	return s, nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
