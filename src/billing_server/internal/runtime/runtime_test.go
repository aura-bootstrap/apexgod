package runtime

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
)

// clearOverrides 清掉沙盒覆盖键,让断言落在内嵌 profile 的默认值上。
// viper 忽略空环境变量,故置空等价于未设(跑测试时外层常带着沙盒端点/密钥)。
func clearOverrides(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"FENGSHEN_SLICER_DDB_TABLE",
		"FENGSHEN_SLICER_DDB_ENDPOINT_URL",
		"FENGSHEN_SLICER_DDB_ENDPOINT_SIGNINGREGION",
		"FENGSHEN_SLICER_DDB_CREDENTIALS_ACCESSKEYID",
		"FENGSHEN_SLICER_DDB_CREDENTIALS_SECRETACCESSKEY",
		"FENGSHEN_SLICER_SECRETS_MASTERKEY",
		"FENGSHEN_SLICER_SECRETS_SESSIONKEY",
		"FENGSHEN_SLICER_SECRETS_ROOTPASSWORD",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadNamedSelectsProfile(t *testing.T) {
	tests := []struct {
		name         string
		runtime      string
		wantProfile  string
		wantTable    string
		wantEndpoint string
		wantLocal    bool
		wantError    string
	}{
		{name: "empty runtime is prod", wantProfile: "prod", wantTable: "redimo"},
		{name: "explicit prod", runtime: "prod", wantProfile: "prod", wantTable: "redimo"},
		{name: "test is trimmed and lowercased", runtime: " TEST ", wantProfile: "test", wantTable: "redimo", wantEndpoint: "http://127.0.0.1:8000", wantLocal: true},
		{name: "unknown runtime rejected", runtime: "staging", wantError: "仅支持 prod/test"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clearOverrides(t)
			profile, err := LoadNamed(test.runtime)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("error = %v, want containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if profile.Name != test.wantProfile || profile.Table != test.wantTable ||
				profile.EndpointURL != test.wantEndpoint || profile.Local() != test.wantLocal {
				t.Fatalf("profile = %+v", profile)
			}
			if test.wantLocal && (profile.AccessKeyID != "x" || profile.SecretAccessKey != "x" || profile.SigningRegion != "us-east-1") {
				t.Fatalf("local profile must carry the shared DDB Local credentials: %+v", profile)
			}
		})
	}
}

func TestLoadUsesEnvironmentVariable(t *testing.T) {
	t.Setenv(EnvironmentVariable, "test")
	profile, err := Load()
	if err != nil || !profile.Local() {
		t.Fatalf("Load() = %+v, %v", profile, err)
	}
}

func TestPrefixOverridesOnlyApplyToLocalProfile(t *testing.T) {
	t.Setenv("FENGSHEN_SLICER_DDB_ENDPOINT_URL", "http://127.0.0.1:64022")
	t.Setenv("FENGSHEN_SLICER_DDB_TABLE", "fengshen-r15")
	profile, err := LoadNamed("test")
	if err != nil {
		t.Fatal(err)
	}
	if profile.EndpointURL != "http://127.0.0.1:64022" || profile.Table != "fengshen-r15" {
		t.Fatalf("sandbox overrides lost: %+v", profile)
	}
}

func TestProdRejectsEveryOverride(t *testing.T) {
	for _, override := range []struct{ key, value string }{
		{"FENGSHEN_SLICER_DDB_ENDPOINT_URL", "http://127.0.0.1:8000"},
		{"FENGSHEN_SLICER_DDB_TABLE", "other-table"},
		{"FENGSHEN_SLICER_DDB_ENDPOINT_SIGNINGREGION", "us-west-2"},
		{"FENGSHEN_SLICER_DDB_CREDENTIALS_ACCESSKEYID", "AKIA"},
		{"FENGSHEN_SLICER_SECRETS_MASTERKEY", "0123456789abcdef0123456789abcdef"},
		{"FENGSHEN_SLICER_SECRETS_SESSIONKEY", "0123456789abcdef0123456789abcdef"},
		{"FENGSHEN_SLICER_SECRETS_ROOTPASSWORD", "other-root-password"},
	} {
		t.Run(override.key, func(t *testing.T) {
			clearOverrides(t)
			t.Setenv(override.key, override.value)
			if _, err := LoadNamed("prod"); err == nil || !strings.Contains(err.Error(), "不接受覆盖键") {
				t.Fatalf("prod override accepted: %v", err)
			}
		})
	}
}

// 内嵌密钥必须是可解码的 32 字节形态:prod 换了形态会让存量授权码解不开,test 会让测试基座起不来。
func TestEmbeddedSecretsAre32ByteKeys(t *testing.T) {
	clearOverrides(t)
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			profile, err := LoadNamed(name)
			if err != nil {
				t.Fatal(err)
			}
			for field, value := range map[string]string{
				"secrets.masterKey":  profile.MasterKey,
				"secrets.sessionKey": profile.SessionKey,
			} {
				if raw, err := base64.StdEncoding.DecodeString(value); err == nil && len(raw) == 32 {
					continue
				}
				if len(value) != 32 {
					t.Fatalf("%s 不是 32 字节原文或 base64(32 字节)", field)
				}
			}
			if profile.RootPassword == "" {
				t.Fatalf("%s 缺 secrets.rootPassword", name)
			}
		})
	}
}

// 沙盒沿用既有随机密钥:覆盖键只在 test profile 生效。
func TestLocalSecretOverridesApply(t *testing.T) {
	clearOverrides(t)
	t.Setenv("FENGSHEN_SLICER_SECRETS_MASTERKEY", "sandbox-master-key-0123456789abc")
	t.Setenv("FENGSHEN_SLICER_SECRETS_ROOTPASSWORD", "sandbox-root")
	profile, err := LoadNamed("test")
	if err != nil {
		t.Fatal(err)
	}
	if profile.MasterKey != "sandbox-master-key-0123456789abc" || profile.RootPassword != "sandbox-root" {
		t.Fatalf("sandbox secret overrides lost: %+v", profile)
	}
}

func TestLocalEndpointMustBeLoopbackHTTP(t *testing.T) {
	for _, endpoint := range []string{
		"https://dynamodb.ap-east-1.amazonaws.com",
		"http://10.0.0.5:8000",
		"http://localhost.evil.com:8000",
	} {
		t.Run(endpoint, func(t *testing.T) {
			t.Setenv("FENGSHEN_SLICER_DDB_ENDPOINT_URL", endpoint)
			if _, err := LoadNamed("test"); err == nil || !strings.Contains(err.Error(), "回环 HTTP") {
				t.Fatalf("non-loopback endpoint accepted: %v", err)
			}
		})
	}
}

func TestLocalProfileRequiresCredentials(t *testing.T) {
	// 空环境变量被 viper 忽略,清不掉 profile 值;该门禁只对未来新增的 profile 生效。
	profile := Profile{
		Name: "sandbox", Table: "redimo", EndpointURL: "http://127.0.0.1:8000",
		MasterKey: "0123456789abcdef0123456789abcdef", SessionKey: "0123456789abcdef0123456789abcdef",
	}
	if err := profile.validate(); err == nil || !strings.Contains(err.Error(), "静态凭据") {
		t.Fatalf("credential-less local profile accepted: %v", err)
	}
	profile.Table = ""
	if err := profile.validate(); err == nil || !strings.Contains(err.Error(), "ddb.table") {
		t.Fatalf("table-less profile accepted: %v", err)
	}
}

func TestProfileRequiresSecrets(t *testing.T) {
	profile := Profile{Name: "sandbox", Table: "redimo"}
	if err := profile.validate(); err == nil || !strings.Contains(err.Error(), "secrets.masterKey") {
		t.Fatalf("key-less profile accepted: %v", err)
	}
}

func TestDynamoOptionsMatchProfile(t *testing.T) {
	clearOverrides(t)
	prod, err := LoadNamed("prod")
	if err != nil {
		t.Fatal(err)
	}
	if opts := prod.DynamoOptions(); opts != nil {
		t.Fatalf("prod must keep the AWS default chain, got %d options", len(opts))
	}
	t.Setenv("FENGSHEN_SLICER_DDB_ENDPOINT_URL", "http://localhost:18000")
	local, err := LoadNamed("test")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadDefaultConfig(context.Background(), local.DynamoOptions()...)
	if err != nil {
		t.Fatal(err)
	}
	if got := aws.ToString(cfg.BaseEndpoint); got != "http://localhost:18000" {
		t.Fatalf("endpoint = %q", got)
	}
	if cfg.Region != "us-east-1" {
		t.Fatalf("region = %q", cfg.Region)
	}
	credentials, err := cfg.Credentials.Retrieve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if credentials.AccessKeyID != "x" || credentials.SecretAccessKey != "x" {
		t.Fatalf("credentials = %q/%q", credentials.AccessKeyID, credentials.SecretAccessKey)
	}
}

func TestNamesListsEmbeddedProfiles(t *testing.T) {
	names := Names()
	if len(names) != 2 || names[0] != "prod" || names[1] != "test" {
		t.Fatalf("embedded profiles = %v", names)
	}
}
