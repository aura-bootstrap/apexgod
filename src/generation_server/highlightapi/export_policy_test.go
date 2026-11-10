package highlightapi

import (
	"context"
	"encoding/json"
	"github.com/aws/aws-lambda-go/events"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
)

func TestExportPolicyLambdaClientChain(t *testing.T) {
	p := domain.DraftExportPolicy()
	_, hash, _ := domain.CanonicalExportPolicy(p)
	payload, _ := json.Marshal(map[string]any{"ok": true, "principal": "card:test", "device_id": "device-test", "expires_at": time.Now().Add(time.Hour).Unix(), "policy": p, "policy_ref": domain.ExportPolicyRef{Kind: "highlight_export", Version: 1, SHA256: hash}})
	invoke := &fakeLambda{payload: payload}
	auth, _ := NewLambdaAuthorizer(invoke, "billing-highlight")
	secrets := &fakeSecrets{}
	server, _ := NewServer(auth, secrets, nil)
	httpServer := httptest.NewServer(server)
	defer httpServer.Close()
	client, _ := NewClient(httpServer.URL)
	client.AllowInsecure = true
	result, err := client.ResolveExportPolicy(context.Background(), "task-1", "test", nil, testEnvelope)
	if err != nil || result.Policy != p || result.PolicyRef.SHA256 != hash {
		t.Fatalf("resolve %+v %v", result, err)
	}
	if invoke.request.Purpose != PurposePolicyResolve || invoke.request.ConfigRef != nil || secrets.calls != 0 {
		t.Fatalf("wrong authorization/secret path: %+v %d", invoke.request, secrets.calls)
	}
	lambdaBody, _ := json.Marshal(ExportPolicyResolveRequest{SignedEnvelope: json.RawMessage(`{}`), TaskID: "task-1", ClientVersion: "test"})
	lambdaResult, lambdaErr := server.HandleLambda(context.Background(), events.LambdaFunctionURLRequest{RawPath: "/v1/highlight-export/resolve", Body: string(lambdaBody), RequestContext: events.LambdaFunctionURLRequestContext{HTTP: events.LambdaFunctionURLRequestContextHTTPDescription{Method: http.MethodPost, SourceIP: "127.0.0.1"}}})
	if lambdaErr != nil || lambdaResult.StatusCode != http.StatusOK {
		t.Fatalf("lambda route: %+v %v", lambdaResult, lambdaErr)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, httptest.NewRequest(method, "/v1/highlight-export/resolve", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("method %s: %d", method, rec.Code)
		}
	}
	stale := result.PolicyRef
	stale.Version++
	if _, err = client.ResolveExportPolicy(context.Background(), "task-1", "test", &stale, testEnvelope); err == nil || !strings.Contains(err.Error(), string(CodeExportPolicyChanged)) {
		t.Fatalf("stale ref: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(string(payload), hash, strings.Repeat("a", 64), 1),
		strings.Replace(string(payload), `"min":20`, `"min":20,"min":21`, 1),
		strings.Replace(string(payload), `"policy":{`, `"policy":null,"extra":{`, 1),
		strings.Replace(string(payload), `"expires_at":`, `"expires_at":0,"ignored":`, 1),
	} {
		invoke.payload = []byte(bad)
		if _, err = client.ResolveExportPolicy(context.Background(), "task-1", "test", nil, testEnvelope); err == nil {
			t.Fatalf("accepted invalid response %s", bad)
		}
	}
}
