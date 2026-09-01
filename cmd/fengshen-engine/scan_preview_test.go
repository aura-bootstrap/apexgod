package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
