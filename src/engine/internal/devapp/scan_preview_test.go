package devapp

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
)

func TestScanPreviewHandler(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"第1集.mp4", "第2集.mp4", "第10集.mp4", "海报.jpg"} {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	s := &server{}

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.handleScanPreview(rec, httptest.NewRequest("POST", "/api/scan/preview",
			strings.NewReader(body)))
		return rec
	}

	// 正常计数
	rec := post(`{"dir":` + jsonq(dir) + `,"regex":"^第(\\d+)集\\.mp4$"}`)
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["count"].(float64) != 3 || resp["first"].(float64) != 1 || resp["last"].(float64) != 10 {
		t.Fatalf("resp=%v", resp)
	}

	// 无匹配:count=0,无 first/last
	rec = post(`{"dir":` + jsonq(dir) + `,"regex":"^第(\\d+)话$"}`)
	resp = map[string]any{} // unmarshal 保留旧键,必须重置
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["count"].(float64) != 0 {
		t.Fatalf("count=%v", resp["count"])
	}
	if _, ok := resp["first"]; ok {
		t.Fatal("count=0 should omit first/last")
	}

	// 坏正则 422
	rec = post(`{"dir":` + jsonq(dir) + `,"regex":"^第\\d+集$"}`)
	if rec.Code != 422 {
		t.Fatalf("no capture group should 422, got %d", rec.Code)
	}
	// 空目录 422
	rec = post(`{"dir":"","regex":"^x(1)$"}`)
	if rec.Code != 422 {
		t.Fatalf("empty dir should 422, got %d", rec.Code)
	}
	// 目录不存在 422
	rec = post(`{"dir":"Z:\\no\\such\\dir","regex":"^x(1)$"}`)
	if rec.Code != 422 {
		t.Fatalf("missing dir should 422, got %d", rec.Code)
	}
}

func jsonq(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestMigrateOutNamePrefix(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := config.MergeCore(configfixture.FullConfig(), configfixture.FullCoreProfile())
	cfg.OutName = "捕蟹王-{prefix}{seq:03d}.mp4"
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	migrateOutNamePrefix(cfgPath)
	got, _, err := config.LoadLocalWithReport(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.OutName, "{prefix}") {
		t.Fatalf("prefix should be stripped, got %q", got.OutName)
	}
	if got.OutName != "捕蟹王-{seq:03d}.mp4" {
		t.Fatalf("migrated template=%q", got.OutName)
	}
	// 不含 {prefix} 时不改文件
	before, _ := os.ReadFile(cfgPath)
	migrateOutNamePrefix(cfgPath)
	after, _ := os.ReadFile(cfgPath)
	if !bytes.Equal(before, after) {
		t.Fatal("no-prefix config should be untouched")
	}
}
