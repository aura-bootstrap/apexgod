package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
)

func TestHighlightAuthUsesTypedAuthorizer(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, highlightAuthPath, strings.NewReader(`{
		"signed_envelope": {},"source_ip":"127.0.0.1","purpose":"resolve","task_id":"highlight-config-preview"
	}`))
	request.RemoteAddr = "127.0.0.1:12345"
	response := httptest.NewRecorder()
	localHandler(&core.Server{}).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("expected typed authorization HTTP status, got %d", response.Code)
	}
	var payload core.HighlightAuthResponse
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.OK || payload.Code != core.CodeHighlightUnauthorized || payload.Message == "缺少授权码 card_key" {
		t.Fatalf("request fell through to the ordinary V2 handler: %+v", payload)
	}
}

func TestHighlightAuthRejectsNonLoopback(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, highlightAuthPath, strings.NewReader(`{}`))
	request.RemoteAddr = "192.0.2.1:12345"
	response := httptest.NewRecorder()
	localHandler(&core.Server{}).ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("expected non-loopback request to be hidden, got %d", response.Code)
	}
}
