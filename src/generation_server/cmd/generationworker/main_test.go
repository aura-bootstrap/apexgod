package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/internal/artifacts"
	"fengshen-slicer/generation_server/internal/provider"
	"fengshen-slicer/generation_server/internal/provider/minimaxh3"
)

func TestLogEventIsDirectJSONForMetricFilter(t *testing.T) {
	var output bytes.Buffer
	previous := eventLogger.Writer()
	eventLogger.SetOutput(&output)
	defer eventLogger.SetOutput(previous)
	logEvent("needs_review", "job-1", "SUBMIT_UNKNOWN")
	line := output.String()
	if strings.Count(line, "\n") != 1 || !strings.HasPrefix(line, "{") {
		t.Fatalf("event is not one unprefixed JSON line: %q", line)
	}
	var event map[string]string
	if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &event); err != nil {
		t.Fatalf("event JSON is invalid: %v", err)
	}
	if event["event"] != "needs_review" || event["job_id"] != "job-1" || event["error_code"] != "SUBMIT_UNKNOWN" {
		t.Fatalf("unexpected event fields: %#v", event)
	}
}

func deploymentSection(t *testing.T, template, start, end string) string {
	t.Helper()
	_, remainder, found := strings.Cut(template, start)
	if !found {
		t.Fatalf("deployment section %q is missing", start)
	}
	section, _, found := strings.Cut(remainder, end)
	if !found {
		t.Fatalf("deployment section %q has no end marker %q", start, end)
	}
	return section
}

func deploymentInteger(t *testing.T, section, key string) int {
	t.Helper()
	pattern := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(key) + `:\s*([0-9]+)\s*$`)
	matches := pattern.FindAllStringSubmatch(section, -1)
	if len(matches) != 1 {
		t.Fatalf("deployment key %s occurs %d times", key, len(matches))
	}
	value, err := strconv.Atoi(matches[0][1])
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func readGenerationDeploymentTemplate(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../deploy/template.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDeploymentArtifactBudget(t *testing.T) {
	template := readGenerationDeploymentTemplate(t)
	worker := deploymentSection(t, template, "  GenerationWorkerFunction:", "\n  RecoverySchedulerRole:")
	queue := deploymentSection(t, template, "  JobQueue:", "\n  ArtifactBucket:")
	timeout := deploymentInteger(t, worker, "Timeout")
	if timeout != 600 {
		t.Fatalf("worker timeout = %d, want 600 seconds", timeout)
	}
	if size := deploymentInteger(t, worker, "Size"); size != 2048 {
		t.Fatalf("worker ephemeral storage = %d MiB, want 2048", size)
	}
	if batchSize := deploymentInteger(t, worker, "BatchSize"); batchSize != 1 {
		t.Fatalf("worker batch size = %d, want one bounded artifact operation", batchSize)
	}
	if visibility := deploymentInteger(t, queue, "VisibilityTimeout"); visibility < timeout+60 {
		t.Fatalf("queue visibility = %d, want at least worker timeout plus 60 seconds", visibility)
	}
}

func TestDeploymentSecretsImagesAndRetentionAreLeastPrivilege(t *testing.T) {
	template := readGenerationDeploymentTemplate(t)
	for _, required := range []string{
		"DeepSeekSecret:\n    Type: AWS::SecretsManager::Secret",
		"MiniMaxSecret:\n    Type: AWS::SecretsManager::Secret",
		"SecretString: !Ref DeepSeekAPIKey",
		"SecretString: !Ref MiniMaxAPIKey",
		"DeepSeekSecretArn:\n    Value: !Ref DeepSeekSecret",
		"MiniMaxSecretArn:\n    Value: !Ref MiniMaxSecret",
	} {
		if !strings.Contains(template, required) {
			t.Errorf("generation 模板缺少 %q", required)
		}
	}
	for _, forbidden := range []string{"UpstreamToken", "UPSTREAM_TOKEN_SECRET_ARN"} {
		if strings.Contains(template, forbidden) {
			t.Fatalf("旧单一静态上游秘密依赖仍存在: %s", forbidden)
		}
	}
	api := deploymentSection(t, template, "  GenerationApiFunction:", "\n  GenerationWorkerFunction:")
	for _, required := range []string{
		"Action: [ s3:GetObject, s3:PutObject, s3:PutObjectTagging ]",
		"Resource: !Sub '${ArtifactBucket.Arn}/images/*'",
	} {
		if !strings.Contains(api, required) {
			t.Errorf("generation API 图片权限缺少 %q", required)
		}
	}
	if strings.Contains(api, "rekognition:") {
		t.Fatal("本地 OpenCV 检测不得保留 Rekognition 权限")
	}
	if strings.Contains(api, "secretsmanager:") {
		t.Fatal("generation API 不得读取上游 Key 明文")
	}
	worker := deploymentSection(t, template, "  GenerationWorkerFunction:", "\n  RecoverySchedulerRole:")
	for _, required := range []string{
		"Action: [ s3:GetObject ]\n              Resource: !Sub '${ArtifactBucket.Arn}/images/*'",
		"Action: [ secretsmanager:GetSecretValue ]",
		"- !Ref DeepSeekSecret",
		"- !Ref MiniMaxSecret",
	} {
		if !strings.Contains(worker, required) {
			t.Errorf("generation worker 权限缺少 %q", required)
		}
	}
	if strings.Contains(worker, "s3:PutObjectTagging") {
		t.Fatal("worker 不得修改图片保留类别")
	}
	bucket := deploymentSection(t, template, "  ArtifactBucket:", "\n  ArtifactBucketPolicy:")
	for _, required := range []string{
		"Id: ExpireUnusedPortraitUploads",
		"ExpirationInDays: 1",
		"Prefix: images/",
		"Key: fengshen-retention",
		"Value: unused",
		"Id: ExpirePrivateArtifactsAndOrphans",
		"ExpirationInDays: 366",
		"BlockPublicAcls: true",
		"RestrictPublicBuckets: true",
	} {
		if !strings.Contains(bucket, required) {
			t.Errorf("私有桶生命周期缺少 %q", required)
		}
	}
	policy := deploymentSection(t, template, "  ArtifactBucketPolicy:", "\n  DeepSeekSecret:")
	if !strings.Contains(policy, "Sid: DenyInsecureTransport") || !strings.Contains(policy, "'aws:SecureTransport': 'false'") {
		t.Fatal("私有桶未强制 TLS")
	}
}

type workerSecretResolver struct {
	calls int
}

func (s *workerSecretResolver) Resolve(context.Context, string) (string, error) {
	s.calls++
	return "worker-only-canary-token", nil
}

func TestRegisterMiniMaxDoesNotReadOrExposeCredential(t *testing.T) {
	registry := provider.NewRegistry()
	source := &workerSecretResolver{}
	if err := registerMiniMax(registry, source, artifacts.NewMemoryStore()); err != nil {
		t.Fatal(err)
	}
	implementation, err := registry.ResolveExecution(minimaxh3.Name, contracts.ExecutionSnapshot{
		MiniMax: contracts.ProviderExecutionConfig{
			URL: "https://metaso.cn/api/openai/v1/videos", Model: contracts.MiniMaxModel,
			SecretARN: "arn:aws:secretsmanager:ap-east-1:123456789012:secret:minimax",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := implementation.Descriptor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if source.calls != 0 || descriptor.SupportsCancel || len(descriptor.Capabilities) != 1 || descriptor.Capabilities[0] != contracts.ArtifactVideo {
		t.Fatalf("secret calls=%d descriptor=%#v", source.calls, descriptor)
	}
}
