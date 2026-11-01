package core

import (
	"context"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// Server 承载内核全部依赖:DynamoDB 客户端(仅迁移/建表工具用)、单表 redimo 存储、环境密钥、时钟(可注入)。
type Server struct {
	DB          *dynamodb.Client // 业务读写全走 store;DB 仅留給迁移/建表 CLI
	TableRedimo string           // 默认 redimo(单表:pk(B)+sk(B),TTL on exp)

	store *store // 业务存储入口(强一致 redimo 客户端 + 跟随 Now 的时钟)

	SessionKey     []byte // 32 字节,会话令牌 HMAC 签名密钥(与 MASTER_KEY 职责分离)
	RootPassword   string // 部署期种入 root 的初始密码(仅 EnsureRoot 用,不留存于账户表明文)
	MasterKey      []byte // 32 字节,param_key 信封加密主密钥(环境变量明文注入)
	DevelopmentKey []byte // 32 字节,开发版独立 HMAC 凭证;为空时关闭 development-v3

	providerSecrets    ProviderSecretWriter
	providerSecretARNs map[Provider]string

	Now func() time.Time // 时钟注入点(测试固定时钟)
}

// NewServerFromEnv 按环境变量构建:TABLE_REDIMO/SESSION_KEY/ADMIN_ROOT_PASSWORD/MASTER_KEY,
// DDB_ENDPOINT 非空走本地(开发/测试),AWS_REGION 缺省 us-east-1。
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
		SessionKey:   sk,
		RootPassword: os.Getenv("ADMIN_ROOT_PASSWORD"),
		MasterKey:    mk,
		Now:          time.Now,
	}
	if raw := os.Getenv("DEVELOPMENT_KEY"); raw != "" {
		s.DevelopmentKey, err = DecodeKey("DEVELOPMENT_KEY", raw)
		if err != nil {
			return nil, err
		}
	}
	s.AttachStore(dynamodb.NewFromConfig(cfg), envOr("TABLE_REDIMO", "redimo"))
	s.ConfigureProviderSecrets(
		secretsmanager.NewFromConfig(cfg),
		os.Getenv("DEEPSEEK_SECRET_ARN"),
		os.Getenv("MINIMAX_SECRET_ARN"),
	)
	return s, nil
}

// AttachStore 装配单表存储(NewServerFromEnv 与测试基座共用)。
// store 时钟经闭包跟随 s.Now,FixNow 固定时钟后存储层时间语义同步冻结。
func (s *Server) AttachStore(db *dynamodb.Client, table string) {
	if s.Now == nil {
		s.Now = time.Now
	}
	s.DB = db
	s.TableRedimo = table
	s.store = newStore(db, table, func() time.Time { return s.Now() })
}

func (s *Server) SetCardIndexReady(ctx context.Context) error {
	return s.store.setCardIndexReady(ctx)
}

func (s *Server) ClearCardIndexReady(ctx context.Context) error {
	return s.store.clearCardIndexReady(ctx)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
