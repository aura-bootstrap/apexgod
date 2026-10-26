package main

import (
	"os"
	"strings"
	"testing"
)

func readGenerationAuthDeployFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func templateSection(t *testing.T, template, startMarker, endMarker string) string {
	t.Helper()
	start := strings.Index(template, startMarker)
	if start < 0 {
		t.Fatalf("模板缺少 %s", startMarker)
	}
	endRelative := strings.Index(template[start+len(startMarker):], endMarker)
	if endRelative < 0 {
		t.Fatalf("模板 %s 后缺少 %s", startMarker, endMarker)
	}
	return template[start : start+len(startMarker)+endRelative]
}

func TestGenerationAuthTemplateIsIAMOnlyAndConditional(t *testing.T) {
	template := readGenerationAuthDeployFile(t, "../../deploy/template.yaml")
	function := templateSection(t, template, "  GenerationAuthFunction:\n", "  GenerationAuthInvokePermission:\n")
	for _, required := range []string{
		"Type: AWS::Serverless::Function",
		"FunctionName: fengshen-generation-auth",
		"CodeUri: ../dist/generationauth.zip",
		"TABLE_REDIMO: !Ref RedimoTable",
		"MASTER_KEY: !Ref MasterKey",
	} {
		if !strings.Contains(function, required) {
			t.Errorf("generation_auth function 缺少 %q", required)
		}
	}
	if strings.Contains(function, "FunctionUrlConfig") || strings.Contains(function, "AuthType: NONE") {
		t.Fatal("generation_auth 不得配置 Function URL 或公网认证")
	}
	if strings.Contains(function, "ADMIN_ROOT_PASSWORD") {
		t.Fatal("generation_auth 不需要管理员 root 初始密码")
	}

	permission := templateSection(t, template, "  GenerationAuthInvokePermission:\n", "Outputs:\n")
	for _, required := range []string{
		"Type: AWS::Lambda::Permission",
		"Condition: HasGenerationApiRole",
		"Action: lambda:InvokeFunction",
		"FunctionName: !GetAtt GenerationAuthFunction.Arn",
		"Principal: !Ref GenerationApiRoleArn",
	} {
		if !strings.Contains(permission, required) {
			t.Errorf("generation_auth invoke permission 缺少 %q", required)
		}
	}
	if strings.Contains(permission, `Principal: '*'`) || strings.Contains(permission, `Principal: "*"`) {
		t.Fatal("generation_auth 不得授予公网或通配 invoke 权限")
	}
	parameters := templateSection(t, template, "  GenerationApiRoleArn:\n", "Conditions:\n")
	if !strings.Contains(parameters, "Default: ''") {
		t.Fatal("generation API 角色尚未创建时须允许空 ARN")
	}
	if !strings.Contains(template, "HasGenerationApiRole: !Not [!Equals [!Ref GenerationApiRoleArn, '']]") {
		t.Fatal("空 generation API 角色 ARN 必须通过 Condition 禁止生成 Permission")
	}
}

func TestGenerationAuthPackagingAndDirectLambdaEntrypoint(t *testing.T) {
	script := readGenerationAuthDeployFile(t, "../../deploy/deploy.sh")
	for _, required := range []string{
		"-o dist/generationauth-bootstrap ./cmd/generationauth",
		"('dist/generationauth-bootstrap', 'dist/generationauth.zip')",
		"fileb://dist/generationauth.zip",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("deploy.sh 缺少 generation_auth 构建/打包步骤 %q", required)
		}
	}
	entrypoint := readGenerationAuthDeployFile(t, "main.go")
	if !strings.Contains(entrypoint, "lambda.Start(handle)") ||
		!strings.Contains(entrypoint, "core.GenerationAuthRequest") ||
		strings.Contains(entrypoint, "LambdaFunctionURL") {
		t.Fatal("generation_auth 必须使用 typed direct Lambda handler，而非 Function URL 事件")
	}
}
