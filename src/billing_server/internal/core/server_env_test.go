package core

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func setTestKeys(t *testing.T) {
	t.Helper()
	t.Setenv("MASTER_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("SESSION_KEY", "fedcba9876543210fedcba9876543210")
}

func TestNewServerFromEnvUsesRuntimeProfile(t *testing.T) {
	setTestKeys(t)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	t.Setenv("FENGSHEN_SLICER_DDB_ENDPOINT_URL", "http://127.0.0.1:18000")
	t.Setenv("FENGSHEN_SLICER_DDB_TABLE", "fengshen-profile-test")
	s, err := NewServerFromEnv(context.Background())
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

func TestNewServerFromEnvRejectsUnknownRuntime(t *testing.T) {
	setTestKeys(t)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "staging")
	if _, err := NewServerFromEnv(context.Background()); err == nil || !strings.Contains(err.Error(), "仅支持 prod/test") {
		t.Fatalf("未知运行环境未被拒绝: %v", err)
	}
}

// 旧的选库环境变量必须彻底失效,否则会出现「设了 DDB_ENDPOINT 就以为换了库」的误判。
func TestNewServerFromEnvIgnoresLegacyDatabaseVariables(t *testing.T) {
	setTestKeys(t)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	// 清掉新覆盖键,断言才落在内嵌 test profile 的默认值上(外层常带沙盒端点)。
	t.Setenv("FENGSHEN_SLICER_DDB_ENDPOINT_URL", "")
	t.Setenv("FENGSHEN_SLICER_DDB_TABLE", "")
	t.Setenv("DDB_ENDPOINT", "http://127.0.0.1:19999")
	t.Setenv("TABLE_REDIMO", "legacy-table")
	t.Setenv("AWS_REGION", "eu-west-1")
	s, err := NewServerFromEnv(context.Background())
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
}
