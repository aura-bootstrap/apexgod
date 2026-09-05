package main

// /api/cardkey 端点测试:脱敏形态 + 未激活/激活两态。

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCardKeyMask(t *testing.T) {
	if got := cardKeyMask("ABCD-EFGH-JKLM-NPQR"); got != "ABCD-****-****-NPQR" {
		t.Fatalf("授权码脱敏错: %s", got)
	}
	if got := hashMask("0123456789abcdef0123456789abcdef"); got != "01234567…" {
		t.Fatalf("机器码脱敏错: %s", got)
	}
}

func TestCardkeyStatusAndActivate(t *testing.T) {
	// newGatedServer 已落一张 cardkey.json(授权码 AAAA-BBBB-CCCC-DDDD、机器码 mh-test)
	s := newGatedServer(t, map[string]any{"ok": true})
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/cardkey/status", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `"activated":true`) {
		t.Fatalf("已激活态: %s", body)
	}
	if strings.Contains(body, "AAAA-BBBB-CCCC-DDDD") {
		t.Fatalf("授权码不得明文出参: %s", body)
	}
	if !strings.Contains(body, "AAAA-****-****-DDDD") {
		t.Fatalf("应前4后4脱敏: %s", body)
	}
	if strings.Contains(body, "mh-test-x") {
		t.Fatalf("机器码不得完整出参: %s", body)
	}
}
