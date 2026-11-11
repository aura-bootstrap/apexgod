package devapp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"fengshen-slicer/generation_server/highlight/scoring"
	"fengshen-slicer/engine/internal/dev/store"
)

const highlightSensitiveMessage = "sk-private-key SecretARN=private-arn 提示词与台词 data:image/jpeg;base64,cHJpdmF0ZQ== 模型原始响应"

func assertSafeHighlightDiagnostic(t *testing.T, got, code, want string) {
	t.Helper()
	if !strings.Contains(got, want) || !strings.Contains(got, code) {
		t.Fatalf("中文诊断 = %q，应包含 %q 和稳定码 %s", got, want, code)
	}
	for _, sensitive := range []string{
		"sk-private-key", "private-arn", "提示词", "台词", "base64", "原始响应", "任务失败敏感上下文",
	} {
		if strings.Contains(got, sensitive) {
			t.Fatalf("已知错误 %s 泄露了敏感内容 %q: %q", code, sensitive, got)
		}
	}
}

func TestHighlightErrorMessageUsesAllAPIStableChineseDiagnostics(t *testing.T) {
	// highlightapi 的稳定码以字符串纳入同一映射；开发版生产链不导入其云 SDK。
	cases := []struct {
		code string
		want string
	}{
		{"HIGHLIGHT_INVALID_REQUEST", "高光请求无效"},
		{"HIGHLIGHT_UNAUTHORIZED", "授权失败"},
		{"HIGHLIGHT_FORBIDDEN", "无权使用"},
		{"HIGHLIGHT_QUOTA_EXCEEDED", "配额不足或已用尽"},
		{"HIGHLIGHT_CONFIG_INVALID", "配置无效"},
		{"HIGHLIGHT_CONFIG_NOT_FOUND", "未找到高光配置"},
		{"HIGHLIGHT_CONFIG_CHANGED", "配置已变更"},
		{"HIGHLIGHT_PROVIDER_TIMEOUT", "响应超时"},
		{"HIGHLIGHT_PROVIDER_UNAVAILABLE", "暂时不可用"},
		{"HIGHLIGHT_PROVIDER_RESPONSE_INVALID", "无效响应"},
		{"HIGHLIGHT_PROVIDER_FAILURE", "处理失败"},
		{"HIGHLIGHT_RATE_LIMITED", "请求过于频繁"},
		{"HIGHLIGHT_TEMPORARILY_UNAVAILABLE", "授权服务暂时不可用"},
		{"HIGHLIGHT_INTERNAL", "内部错误"},
	}
	for _, testCase := range cases {
		t.Run(testCase.code, func(t *testing.T) {
			classified := &scoring.Error{Kind: scoring.ErrorKindProtocol, Code: testCase.code}
			err := fmt.Errorf("任务失败敏感上下文 %s: %w", highlightSensitiveMessage, classified)
			got := highlightErrorMessage(err)
			assertSafeHighlightDiagnostic(t, got, testCase.code, testCase.want)
		})
	}
}

func TestHighlightErrorMessageUsesAllScoringStableChineseDiagnostics(t *testing.T) {
	cases := []struct {
		kind scoring.ErrorKind
		code string
		want string
	}{
		{scoring.ErrorKindConfig, scoring.CodeConfigInvalid, "配置无效"},
		{scoring.ErrorKindRequest, scoring.CodeRequestInvalid, "评分请求无效"},
		{scoring.ErrorKindUnauthorized, scoring.CodeUnauthorized, "授权失败"},
		{scoring.ErrorKindQuota, scoring.CodeQuotaExceeded, "配额不足或已用尽"},
		{scoring.ErrorKindTimeout, scoring.CodeProviderTimeout, "响应超时"},
		{scoring.ErrorKindTransport, scoring.CodeProviderUnavailable, "暂时不可用"},
		{scoring.ErrorKindProtocol, scoring.CodeResponseInvalid, "无效响应"},
		{scoring.ErrorKindCanceled, scoring.CodeCanceled, "评分已取消"},
	}
	for _, testCase := range cases {
		t.Run(testCase.code, func(t *testing.T) {
			classified := scoring.NewStableError(testCase.kind, highlightSensitiveMessage)
			if classified.Code != testCase.code {
				t.Fatalf("测试构造错误码 = %s，want %s", classified.Code, testCase.code)
			}
			err := fmt.Errorf("任务失败敏感上下文 %s: %w", highlightSensitiveMessage, classified)
			got := highlightErrorMessage(err)
			assertSafeHighlightDiagnostic(t, got, testCase.code, testCase.want)
		})
	}
}

func TestHighlightErrorMessagePreservesUnknownAndPlainErrors(t *testing.T) {
	unknown := errors.New("HIGHLIGHT_FUTURE_CODE: safe future diagnostic")
	if got := highlightErrorMessage(unknown); got != unknown.Error() {
		t.Fatalf("未知高光错误未保留安全原文: %q", got)
	}
	wrappedUnknown := fmt.Errorf("安全上下文: %w", unknown)
	if got := highlightErrorMessage(wrappedUnknown); got != wrappedUnknown.Error() {
		t.Fatalf("包装后的未知高光错误未保留原文: %q", got)
	}

	unknownScoring := &scoring.Error{Kind: scoring.ErrorKindProtocol, Code: "HIGHLIGHT_FUTURE_SCORING_CODE"}
	if got := highlightErrorMessage(unknownScoring); got != unknownScoring.Error() {
		t.Fatalf("未知 scoring 错误未保留安全原文: %q", got)
	}
	wrappedScoring := fmt.Errorf("安全评分上下文: %w", unknownScoring)
	if got := highlightErrorMessage(wrappedScoring); got != wrappedScoring.Error() {
		t.Fatalf("包装后的未知 scoring 错误未保留原文: %q", got)
	}

	plain := errors.New("既有高光错误原文")
	if got := taskRunErrorMessage(store.TaskModeHighlight, plain); got != plain.Error() {
		t.Fatalf("普通高光错误被改写: %q", got)
	}
}

func TestTaskRunErrorMessageOnlyLocalizesNewHighlightBoundary(t *testing.T) {
	quotaError := scoring.NewStableError(scoring.ErrorKindQuota, "legacy English diagnostic")
	if got := taskRunErrorMessage(store.TaskModeStandard, quotaError); got != quotaError.Error() {
		t.Fatalf("普通切片错误文案变化: %q", got)
	}
	localized := taskRunErrorMessage(store.TaskModeHighlight, quotaError)
	assertSafeHighlightDiagnostic(t, localized, scoring.CodeQuotaExceeded, "配额不足或已用尽")
	if strings.Contains(localized, quotaError.Message()) {
		t.Fatalf("新高光边界拼接了评分服务原文: %q", localized)
	}

	scoringError := scoring.NewStableError(scoring.ErrorKindRequest, "legacy scoring diagnostic")
	if got := taskRunErrorMessage(store.TaskModeStandard, scoringError); got != scoringError.Error() {
		t.Fatalf("普通切片 scoring 错误文案变化: %q", got)
	}
	for _, mode := range []store.TaskMode{store.TaskModeStandard, ""} {
		v3Error := errors.New("V3 旧错误文案")
		if got := taskRunErrorMessage(mode, v3Error); got != v3Error.Error() {
			t.Fatalf("V3/旧任务错误文案在模式 %q 下变化: %q", mode, got)
		}
	}
}
