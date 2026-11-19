package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWriteLocalHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	writeLocalHealth(rec)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("health body not JSON: %v", err)
	}
	if body["ok"] != true {
		t.Fatalf("health ok = %v, want true", body["ok"])
	}
}