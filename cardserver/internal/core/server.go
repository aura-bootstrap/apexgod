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

	AdminToken string // /admin/* Bearer 口令(恒定时间比较)
	MasterKey  []byte // 32 字节,param_key 信封加密主密钥(环境变量明文注入)

	Now func() time.Time // 时钟注入点(测试固定时钟)

	// Projects 已注册项目号清单(GET /admin/projects 用);由 cmd 入口注入
	// internal/project.ListProjects,避免 core→project 环依赖。nil 时返回空清单。
	Projects func() []string

	mu    sync.Mutex
	nonce map[string]bool // 进程内 nonce 快拒(DynamoDB 条件写仍是权威)
}

// NewServerFromEnv 按环境变量构建:TABLE_CARDS/TABLE_AUDIT/ADMIN_TOKEN/MASTER_KEY,
// DDB_ENDPOINT 非空走本地(开发/测试),AWS_REGION 缺省 us-east-1。
func NewServerFromEnv(ctx context.Context) (*Server, error) {
	mk, err := DecodeKey(os.Getenv("MASTER_KEY"))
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
		DB:         dynamodb.NewFromConfig(cfg),
		TableCards: envOr("TABLE_CARDS", "dynamo_fengshen_cardkey"),
		TableAudit: envOr("TABLE_AUDIT", "dynamo_fengshen_cardkey_audit"),
		AdminToken: os.Getenv("ADMIN_TOKEN"),
		MasterKey:  mk,
		Now:        time.Now,
		nonce:      map[string]bool{},
	}
	return s, nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
