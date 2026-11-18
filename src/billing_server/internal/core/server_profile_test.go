package core

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"

	"fengshen-slicer/billingserver/internal/runtime"
)

// clearProfileOverrides 清掉沙盒覆盖键,让断言落在内嵌 profile 的默认值上。
// viper 忽略空环境变量,故置空等价于未设(跑测试时外层常带着沙盒端点/密钥)。
func clearProfileOverrides(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"FENGSHEN_SLICER_DDB_TABLE",
		"FENGSHEN_SLICER_DDB_ENDPOINT_URL",
		"FENGSHEN_SLICER_SECRETS_MASTERKEY",
		"FENGSHEN_SLICER_SECRETS_SESSIONKEY",
		"FENGSHEN_SLICER_SECRETS_ROOTPASSWORD",
	} {
		t.Setenv(key, "")
	}
}

func TestNewServerUsesRuntimeProfile(t *testing.T) {
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	t.Setenv("FENGSHEN_SLICER_DDB_ENDPOINT_URL", "http://127.0.0.1:18000")
	t.Setenv("FENGSHEN_SLICER_DDB_TABLE", "fengshen-profile-test")
	s, err := NewServer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.TableRedimo != "fengshen-profile-test" {
		t.Fatalf("表名未取自 profile 覆盖键: %q", s.TableRedimo)
	}
	options := s.DB.Options()
	if got := aws.ToString(options.BaseEndpoint); got != "http://127.0.0.1:18000" {
		t.Fatalf("endpoint = %q", got)
	}
	if options.Region != "us-east-1" {
		t.Fatalf("region = %q", options.Region)
	}
	credentials, err := options.Credentials.Retrieve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if credentials.AccessKeyID != "x" || credentials.SecretAccessKey != "x" {
		t.Fatalf("本地凭据 = %q/%q", credentials.AccessKeyID, credentials.SecretAccessKey)
	}
}

// 三密钥只能来自内嵌 profile:解出的字节与 root 初始密码逐字段对齐。
func TestNewServerTakesKeysFromProfile(t *testing.T) {
	clearProfileOverrides(t)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	profile, err := runtime.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewServer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	mk, err := DecodeKey("secrets.masterKey", profile.MasterKey)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := DecodeKey("secrets.sessionKey", profile.SessionKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.MasterKey, mk) || !bytes.Equal(s.SessionKey, sk) {
		t.Fatalf("密钥未取自 profile: master=%d 字节 session=%d 字节", len(s.MasterKey), len(s.SessionKey))
	}
	if s.RootPassword != profile.RootPassword {
		t.Fatalf("root 初始密码未取自 profile: %q", s.RootPassword)
	}
}

func TestNewServerRejectsUnknownRuntime(t *testing.T) {
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "staging")
	if _, err := NewServer(context.Background()); err == nil || !strings.Contains(err.Error(), "仅支持 prod/test") {
		t.Fatalf("未知运行环境未被拒绝: %v", err)
	}
}

// 旧的环境变量(选库三项 + 机密三项)必须彻底失效,否则会出现「设了就以为换了库/换了密钥」的误判。
func TestNewServerIgnoresLegacyEnvironmentVariables(t *testing.T) {
	clearProfileOverrides(t)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	t.Setenv("DDB_ENDPOINT", "http://127.0.0.1:19999")
	t.Setenv("TABLE_REDIMO", "legacy-table")
	t.Setenv("AWS_REGION", "eu-west-1")
	t.Setenv("MASTER_KEY", "legacy-master-key-0123456789abcd")
	t.Setenv("SESSION_KEY", "legacy-session-key-0123456789abc")
	t.Setenv("ADMIN_ROOT_PASSWORD", "legacy-root-password")
	s, err := NewServer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.TableRedimo != "redimo" {
		t.Fatalf("旧 TABLE_REDIMO 仍在生效: %q", s.TableRedimo)
	}
	options := s.DB.Options()
	if got := aws.ToString(options.BaseEndpoint); got != "http://127.0.0.1:8000" {
		t.Fatalf("旧 DDB_ENDPOINT 仍在生效: %q", got)
	}
	if options.Region != "us-east-1" {
		t.Fatalf("旧 AWS_REGION 仍在生效: %q", options.Region)
	}
	if bytes.Equal(s.MasterKey, []byte("legacy-master-key-0123456789abcd")) ||
		bytes.Equal(s.SessionKey, []byte("legacy-session-key-0123456789abc")) ||
		s.RootPassword == "legacy-root-password" {
		t.Fatal("旧机密环境变量仍在生效")
	}
}
