package core

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
)

func TestDynamoDBLoadOptionsRuntimeIsolation(t *testing.T) {
	tests := []struct {
		name         string
		runtime      string
		endpoint     string
		wantEndpoint string
		wantLocal    bool
		wantError    string
	}{
		{name: "test defaults to local", runtime: "test", wantEndpoint: "http://127.0.0.1:8000", wantLocal: true},
		{name: "test accepts loopback override", runtime: " TEST ", endpoint: "http://localhost:18000", wantEndpoint: "http://localhost:18000", wantLocal: true},
		{name: "test rejects online endpoint", runtime: "test", endpoint: "https://dynamodb.ap-east-1.amazonaws.com", wantError: "回环 HTTP"},
		{name: "prod uses AWS", runtime: "prod", endpoint: "http://127.0.0.1:8000"},
		{name: "empty runtime uses AWS", endpoint: "http://127.0.0.1:8000"},
		{name: "invalid runtime rejected", runtime: "staging", wantError: "仅支持 test/prod"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("FENGSHEN_SLICER_RUNTIME", test.runtime)
			t.Setenv("DDB_ENDPOINT", test.endpoint)
			opts, err := dynamoDBLoadOptions()
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("error = %v, want containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := config.LoadDefaultConfig(context.Background(), opts...)
			if err != nil {
				t.Fatal(err)
			}
			if got := aws.ToString(cfg.BaseEndpoint); got != test.wantEndpoint {
				t.Fatalf("endpoint = %q, want %q", got, test.wantEndpoint)
			}
			if test.wantLocal {
				credentials, err := cfg.Credentials.Retrieve(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				if credentials.AccessKeyID != "x" || credentials.SecretAccessKey != "x" {
					t.Fatalf("local credentials = %q/%q", credentials.AccessKeyID, credentials.SecretAccessKey)
				}
			}
		})
	}
}
