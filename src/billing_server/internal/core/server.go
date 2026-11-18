package core

import (
	"context"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"fengshen-slicer/billingserver/internal/runtime"
)

// Server 承载内核全部依赖:DynamoDB 客户端(仅迁移/建表工具用)、单表 redimo 存储、环境密钥、时钟(可注入)。
type Server struct {
	DB          *dynamodb.Client // 业务读写全走 store;DB 仅留給迁移/建表 CLI
	TableRedimo string           // 默认 redimo(单表:pk(B)+sk(B),TTL on exp)

	store *store // 业务存储入口(强一致 redimo 客户端 + 跟随 Now 的时钟)

	SessionKey   []byte // 32 字节,会话令牌 HMAC 签名密钥(与 MASTER_KEY 职责分离)
	RootPassword string // 部署期种入 root 的初始密码(仅 EnsureRoot 用,不留存于账户表明文)
	MasterKey    []byte // 32 字节,param_key 信封加密主密钥(环境变量明文注入)

	Now func() time.Time // 时钟注入点(测试固定时钟)
}

// NewServerFromEnv 构建 Server:运行环境(数据库 endpoint/区域/凭据/表名)只由
// FENGSHEN_SLICER_RUNTIME 选中的内嵌 profile 决定,见 internal/runtime;
// 这里只读密钥类环境变量 MASTER_KEY/SESSION_KEY/ADMIN_ROOT_PASSWORD。
func NewServerFromEnv(ctx context.Context) (*Server, error) {
	mk, err := DecodeKey("MASTER_KEY", os.Getenv("MASTER_KEY"))
	if err != nil {
		return nil, err
	}
	sk, err := DecodeKey("SESSION_KEY", os.Getenv("SESSION_KEY"))
	if err != nil {
		return nil, err
	}
	profile, err := runtime.Load()
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadDefaultConfig(ctx, profile.DynamoOptions()...)
	if err != nil {
		return nil, err
	}
	s := &Server{
		SessionKey:   sk,
		RootPassword: os.Getenv("ADMIN_ROOT_PASSWORD"),
		MasterKey:    mk,
		Now:          time.Now,
	}
	s.AttachStore(dynamodb.NewFromConfig(cfg), profile.Table)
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
