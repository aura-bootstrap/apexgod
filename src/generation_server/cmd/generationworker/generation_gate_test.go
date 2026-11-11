package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestHandleDisabledByDefault(t *testing.T) {
	t.Setenv("FENGSHEN_GENERATION_MODE", "")
	result, err := handle(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	status, ok := result.(map[string]string)
	if !ok || status["status"] != "generation_mode_disabled" {
		t.Fatalf("disabled worker result = %#v", result)
	}
}
