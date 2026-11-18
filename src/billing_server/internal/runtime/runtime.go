// Package runtime 用单一 FENGSHEN_SLICER_RUNTIME 选择运行环境(参照 rocket-nano):
// 内嵌 generic + runtime/<环境> 两层 YAML 深合并,前缀化环境变量只做逐键覆盖。
// 数据库与三密钥都在内嵌 profile 里(仓库 private),部署期不再注入任何机密环境变量。
package runtime

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"sort"
	"strings"

	auraconfig "github.com/aura-studio/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

//go:embed config
var assets embed.FS

// EnvironmentVariable 是选择运行环境的唯一入口;空值按 prod 处理(现网 Lambda 未设该变量)。
const EnvironmentVariable = "FENGSHEN_SLICER_RUNTIME"

const envPrefix = "FENGSHEN_SLICER"

// Profile 是一份运行环境的完整配置。EndpointURL 为空即走真实 AWS 默认凭证链。
// 三密钥保留配置原文(base64 或 32 字节原样),解码由 core.DecodeKey 负责。
type Profile struct {
	Name            string
	Table           string
	EndpointURL     string
	SigningRegion   string
	AccessKeyID     string
	SecretAccessKey string

	MasterKey    string // param_key 信封加密主密钥;换了它存量授权码全部解不开
	SessionKey   string // 会话令牌 HMAC 签名密钥;换了它全部在线会话失效
	RootPassword string // root 初始密码,仅首次种入生效(EnsureRoot 幂等)
}

// Local 报告是否连本地 DynamoDB(而非线上 AWS)。
func (p Profile) Local() bool { return p.EndpointURL != "" }

// Load 按 FENGSHEN_SLICER_RUNTIME 读取内嵌 profile 并套用前缀化覆盖键。
func Load() (Profile, error) { return LoadNamed(os.Getenv(EnvironmentVariable)) }

// LoadNamed 与 Load 相同,但环境名由调用方给出(测试与工具复用)。
func LoadNamed(raw string) (Profile, error) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		name = "prod"
	}
	names, err := profileAssets(name)
	if err != nil {
		return Profile{}, err
	}
	cfg := auraconfig.New()
	cfg.SetRuntimeEnv(name).ReadBinary(func() []string { return names }, assets.ReadFile)
	base := readProfile(cfg, name)
	cfg.AutomaticEnv()
	cfg.SetEnvPrefix(envPrefix)
	cfg.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	profile := readProfile(cfg, name)
	if !base.Local() {
		// 正式环境只认 IAM 默认链与内嵌表名/密钥:任何改道覆盖都会把线上流量或解密能力打到别处。
		if profile != base {
			return Profile{}, fmt.Errorf("runtime %s 走真实 AWS,不接受覆盖键", name)
		}
	}
	if err := profile.validate(); err != nil {
		return Profile{}, err
	}
	return profile, nil
}

func readProfile(cfg *auraconfig.Config, name string) Profile {
	return Profile{
		Name:            name,
		Table:           strings.TrimSpace(cfg.GetString("ddb.table")),
		EndpointURL:     strings.TrimSpace(cfg.GetString("ddb.endpoint.url")),
		SigningRegion:   strings.TrimSpace(cfg.GetString("ddb.endpoint.signingRegion")),
		AccessKeyID:     strings.TrimSpace(cfg.GetString("ddb.credentials.accessKeyID")),
		SecretAccessKey: strings.TrimSpace(cfg.GetString("ddb.credentials.secretAccessKey")),
		MasterKey:       strings.TrimSpace(cfg.GetString("secrets.masterKey")),
		SessionKey:      strings.TrimSpace(cfg.GetString("secrets.sessionKey")),
		RootPassword:    strings.TrimSpace(cfg.GetString("secrets.rootPassword")),
	}
}

func (p Profile) validate() error {
	if p.Table == "" {
		return fmt.Errorf("runtime %s: ddb.table 不得为空", p.Name)
	}
	if p.MasterKey == "" || p.SessionKey == "" {
		return fmt.Errorf("runtime %s: secrets.masterKey/sessionKey 不得为空", p.Name)
	}
	if !p.Local() {
		return nil
	}
	if !loopbackHTTPURL(p.EndpointURL) {
		return fmt.Errorf("runtime %s: 本地 DDB endpoint 必须是回环 HTTP 地址,实际 %s", p.Name, p.EndpointURL)
	}
	if p.AccessKeyID == "" || p.SecretAccessKey == "" {
		return fmt.Errorf("runtime %s: 本地 DDB 需要静态凭据(DDB Local 按 AccessKeyID 分库)", p.Name)
	}
	return nil
}

// DynamoOptions 把 profile 变成 SDK 加载选项;走真实 AWS 时返回 nil,保持默认凭证链与区域。
func (p Profile) DynamoOptions() []func(*config.LoadOptions) error {
	if !p.Local() {
		return nil
	}
	region := p.SigningRegion
	if region == "" {
		region = "us-east-1"
	}
	accessKeyID, secretAccessKey := p.AccessKeyID, p.SecretAccessKey
	return []func(*config.LoadOptions) error{
		config.WithBaseEndpoint(p.EndpointURL),
		config.WithRegion(region),
		config.WithCredentialsProvider(aws.CredentialsProviderFunc(
			func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: accessKeyID, SecretAccessKey: secretAccessKey}, nil
			})),
	}
}

// Connect 按当前运行环境建 DynamoDB 客户端,服务入口与全部 CLI 共用这一条路径。
func Connect(ctx context.Context) (*dynamodb.Client, Profile, error) {
	profile, err := Load()
	if err != nil {
		return nil, Profile{}, err
	}
	cfg, err := config.LoadDefaultConfig(ctx, profile.DynamoOptions()...)
	if err != nil {
		return nil, Profile{}, err
	}
	return dynamodb.NewFromConfig(cfg), profile, nil
}

// Names 列出内嵌的全部运行环境名。
func Names() []string {
	entries, err := fs.ReadDir(assets, "config/runtime")
	if err != nil {
		return nil
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

func profileAssets(name string) ([]string, error) {
	if _, err := fs.ReadDir(assets, "config/runtime/"+name); err != nil {
		return nil, fmt.Errorf("%s 仅支持 %s: %s", EnvironmentVariable, strings.Join(Names(), "/"), name)
	}
	var names []string
	for _, dir := range []string{"config/generic", "config/runtime/" + name} {
		entries, err := fs.ReadDir(assets, dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".yaml") {
				names = append(names, dir+"/"+entry.Name())
			}
		}
	}
	sort.Strings(names)
	return names, nil
}

func loopbackHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" {
		return false
	}
	host := parsed.Hostname()
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}
