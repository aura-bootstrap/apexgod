package main

import (
	"os"
	"strings"
	"testing"
)

func readHighlightDeployFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func highlightTemplateSection(t *testing.T, template, startMarker, endMarker string) string {
	t.Helper()
	start := strings.Index(template, startMarker)
	if start < 0 {
		t.Fatalf("template is missing %s", startMarker)
	}
	end := strings.Index(template[start+len(startMarker):], endMarker)
	if end < 0 {
		t.Fatalf("template is missing %s after %s", endMarker, startMarker)
	}
	return template[start : start+len(startMarker)+end]
}

func TestHighlightAuthLambdaIsTypedIAMOnlyAndIndependent(t *testing.T) {
	entrypoint := readHighlightDeployFile(t, "main.go")
	for _, required := range []string{"lambda.Start(handle)", "core.HighlightAuthRequest", "srv.AuthorizeHighlight(ctx, req)"} {
		if !strings.Contains(entrypoint, required) {
			t.Errorf("typed highlightauth entrypoint is missing %q", required)
		}
	}
	for _, forbidden := range []string{"LambdaFunctionURL", "FunctionUrlConfig", "AuthorizeGeneration"} {
		if strings.Contains(entrypoint, forbidden) {
			t.Errorf("highlightauth must not contain %q", forbidden)
		}
	}

	template := readHighlightDeployFile(t, "../../deploy/template.yaml")
	function := highlightTemplateSection(t, template, "  HighlightAuthFunction:\n", "  HighlightAuthInvokePermission:\n")
	for _, required := range []string{
		"Type: AWS::Serverless::Function",
		"FunctionName: fengshen-highlight-auth",
		"CodeUri: ../dist/highlightauth.zip",
		"TABLE_REDIMO: !Ref RedimoTable",
		"MASTER_KEY: !Ref MasterKey",
	} {
		if !strings.Contains(function, required) {
			t.Errorf("highlightauth function is missing %q", required)
		}
	}
	for _, forbidden := range []string{"FunctionUrlConfig", "AuthType: NONE", "secretsmanager:", "VOLCANO_HIGHLIGHT_SECRET_ARN", "DEEPSEEK_HIGHLIGHT_SECRET_ARN"} {
		if strings.Contains(function, forbidden) {
			t.Errorf("highlightauth must not expose public access or secret-manager access: %q", forbidden)
		}
	}
	permission := highlightTemplateSection(t, template, "  HighlightAuthInvokePermission:\n", "  # generation API")
	for _, required := range []string{
		"Type: AWS::Lambda::Permission",
		"Condition: HasGenerationApiRole",
		"Action: lambda:InvokeFunction",
		"FunctionName: !GetAtt HighlightAuthFunction.Arn",
		"Principal: !Ref GenerationApiRoleArn",
	} {
		if !strings.Contains(permission, required) {
			t.Errorf("highlightauth invoke permission is missing %q", required)
		}
	}
	if strings.Contains(permission, `Principal: '*'`) || strings.Contains(permission, `Principal: "*"`) {
		t.Fatal("highlightauth must not grant public invoke permission")
	}
}

func TestHighlightSecretIAMAndPackagingAreWriteOnly(t *testing.T) {
	template := readHighlightDeployFile(t, "../../deploy/template.yaml")
	admin := highlightTemplateSection(t, template, "  CardServerFunction:\n", "  # 内部模型授权")
	for _, required := range []string{
		"VOLCANO_HIGHLIGHT_SECRET_ARN: !Ref VolcanoHighlightSecretArn",
		"DEEPSEEK_HIGHLIGHT_SECRET_ARN: !Ref DeepSeekHighlightSecretArn",
		"Sid: WriteOnlyTraditionalHighlightSecrets",
		"Action: [ secretsmanager:PutSecretValue ]",
		"- !Ref VolcanoHighlightSecretArn",
		"- !Ref DeepSeekHighlightSecretArn",
		"HasHighlightSecretArns",
	} {
		if !strings.Contains(admin, required) {
			t.Errorf("highlight secret admin wiring is missing %q", required)
		}
	}
	if strings.Contains(admin, "secretsmanager:GetSecretValue") {
		t.Fatal("admin Lambda must never read highlight plaintext secrets")
	}

	script := readHighlightDeployFile(t, "../../deploy/deploy.sh")
	for _, required := range []string{
		"-o dist/highlightauth-bootstrap ./cmd/highlightauth",
		"('dist/highlightauth-bootstrap', 'dist/highlightauth.zip')",
		"fileb://dist/highlightauth.zip",
		`if [[ -n "${VOLCANO_HIGHLIGHT_SECRET_ARN:-}" ]]; then`,
		`overrides+=("VolcanoHighlightSecretArn=$VOLCANO_HIGHLIGHT_SECRET_ARN")`,
		`if [[ -n "${DEEPSEEK_HIGHLIGHT_SECRET_ARN:-}" ]]; then`,
		`overrides+=("DeepSeekHighlightSecretArn=$DEEPSEEK_HIGHLIGHT_SECRET_ARN")`,
	} {
		if !strings.Contains(script, required) {
			t.Errorf("highlightauth packaging is missing %q", required)
		}
	}
}
