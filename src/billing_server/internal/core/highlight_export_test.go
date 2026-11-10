package core_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"fengshen-slicer/billingserver/internal/core"
	"fengshen-slicer/billingserver/internal/testutil"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go/middleware"
)

const exportDraft = `{"schema":1,"export_duration_seconds":{"min":20,"max":120,"default":60}}`

func TestHighlightExportFailedCommitLeavesNoHistoryAndCanRetry(t *testing.T) {
	fail := false
	option := func(stack *middleware.Stack) error {
		return stack.Initialize.Add(middleware.InitializeMiddlewareFunc("fail-export-commit", func(ctx context.Context, in middleware.InitializeInput, next middleware.InitializeHandler) (middleware.InitializeOutput, middleware.Metadata, error) {
			rejected := false
			switch p := in.Parameters.(type) {
			case *dynamodb.UpdateItemInput:
				if key, ok := p.Key["pk"].(*types.AttributeValueMemberB); ok && string(key.Value) == "fengshen-slicer:params:highlight_export_policy:current" {
					rejected = true
				}
			case *dynamodb.TransactWriteItemsInput:
				rejected = true
			}
			if fail && rejected {
				return middleware.InitializeOutput{}, middleware.Metadata{}, &types.ConditionalCheckFailedException{}
			}
			return next.HandleInitialize(ctx, in)
		}), middleware.Before)
	}
	s := testutil.NewServerWithAPIOptions(t, option)
	ctx := context.Background()
	fail = true
	if _, err := s.PutHighlightExportPolicy(ctx, json.RawMessage(exportDraft), "root", 0); err == nil {
		t.Fatal("failure injection did not reject commit")
	}
	fail = false
	if _, err := s.GetHighlightExportPolicy(ctx, 1); err == nil {
		t.Fatal("failed commit published orphan history")
	}
	if _, err := s.PutHighlightExportPolicy(ctx, json.RawMessage(exportDraft), "retry", 0); err != nil {
		t.Fatalf("retry blocked: %v", err)
	}
}

func TestHighlightExportStore(t *testing.T) {
	recorder := &generationAuthOperationRecorder{}
	s := testutil.NewServerWithAPIOptions(t, recorder.record)
	ctx := context.Background()
	if _, err := s.GetHighlightExportPolicy(ctx, 0); err == nil || !strings.Contains(err.Error(), "highlight_export_policy_missing") {
		t.Fatalf("missing policy: %v", err)
	}
	v1, err := s.PutHighlightExportPolicy(ctx, json.RawMessage(exportDraft), "root", 0)
	if err != nil || v1.Version != 1 || len(v1.SHA256) != 64 {
		t.Fatalf("create: %+v %v", v1, err)
	}
	if _, err := s.PutHighlightExportPolicy(ctx, json.RawMessage(exportDraft), "root", 0); err == nil {
		t.Fatal("stale base accepted")
	}
	boundary := json.RawMessage(`{"schema":1,"export_duration_seconds":{"min":1,"max":600,"default":600}}`)
	v2, err := s.PutHighlightExportPolicy(ctx, boundary, "root", 1)
	if err != nil || v2.Version != 2 || v2.SHA256 == v1.SHA256 {
		t.Fatalf("update: %+v %v", v2, err)
	}
	old, err := s.GetHighlightExportPolicy(ctx, 1)
	if err != nil || old != v1 {
		t.Fatalf("history changed: %+v %v", old, err)
	}
	history, err := s.HighlightExportPolicyHistory(ctx)
	if err != nil || len(history) != 2 || history[0].Version != 2 || history[1].Version != 1 {
		t.Fatalf("history: %+v %v", history, err)
	}
	if recorder.count("Scan") != 0 {
		t.Fatal("Scan used")
	}
}

func TestHighlightExportInvalidJSON(t *testing.T) {
	s := testutil.NewServer(t)
	invalid := []string{`null`, `[]`, `{}`, `{"schema":null,"export_duration_seconds":{"min":1,"max":600,"default":1}}`, `{"schema":1,"export_duration_seconds":null}`, `{"schema":1,"export_duration_seconds":{"min":null,"max":120,"default":60}}`, `{"schema":1,"export_duration_seconds":{"min":1,"max":120,"default":null}}`, `{"schema":1,"export_duration_seconds":{"min":20,"max":null,"default":60}}`}
	for _, value := range []string{`0`, `-1`, `601`, `20.0`, `2e1`, `9223372036854775808`, `"20"`, `true`, `[]`, `{}`} {
		invalid = append(invalid, strings.Replace(exportDraft, `"min":20`, `"min":`+value, 1))
	}
	invalid = append(invalid, strings.Replace(exportDraft, `"default":60`, `"default":121`, 1), strings.Replace(exportDraft, `"min":20`, `"min":20,"min":21`, 1), strings.Replace(exportDraft, `"schema":1`, `"schema":1,"schema":1`, 1), strings.Replace(exportDraft, `"schema":1`, `"Schema":1`, 1), strings.Replace(exportDraft, `"schema":1`, `"schema":2`, 1), strings.Replace(exportDraft, `"schema":1`, `"extra":1,"schema":1`, 1), exportDraft+` {}`)
	for _, raw := range invalid {
		t.Run(raw, func(t *testing.T) {
			if _, err := s.PutHighlightExportPolicy(context.Background(), json.RawMessage(raw), "root", 0); err == nil {
				t.Fatal("invalid JSON accepted")
			}
		})
	}
	if _, err := s.GetHighlightExportPolicy(context.Background(), 0); err == nil {
		t.Fatal("invalid write published policy")
	}
}

func TestHighlightExportConcurrentCAS(t *testing.T) {
	s := testutil.NewServer(t)
	ctx := context.Background()
	if _, err := s.PutHighlightExportPolicy(ctx, json.RawMessage(exportDraft), "root", 0); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, n := range []string{"61", "62"} {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			_, err := s.PutHighlightExportPolicy(ctx, json.RawMessage(strings.Replace(exportDraft, `"default":60`, `"default":`+n, 1)), "root", 1)
			results <- err
		}(n)
	}
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !strings.Contains(err.Error(), core.CodeConflict) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("successful writers: %d", success)
	}
}

func TestHighlightExportAdminAuthAndHistory(t *testing.T) {
	s := testutil.NewServer(t)
	testutil.SeedUser(t, s, "root", "test-root-password", core.RoleRoot)
	token := testutil.LoginToken(t, s, "root", "test-root-password")
	call := func(method, path, auth string, payload json.RawMessage) core.Resp {
		return s.HandleRequest(context.Background(), core.Request{Method: method, Path: path, AuthHeader: auth, SourceIP: "10.91.0.1", Body: payload})
	}
	if r := call("GET", "/admin/params/highlight-export", "", nil); r.OK || r.Code != core.CodeUnauthorized {
		t.Fatalf("unauthorized: %+v", r)
	}
	body := json.RawMessage(`{"base_version":0,"payload":` + exportDraft + `}`)
	if r := call("PUT", "/admin/params/highlight-export", "Bearer "+token, body); !r.OK || r.ParamVersion != 1 {
		t.Fatalf("save: %+v", r)
	}
	if r := call("PUT", "/admin/params/highlight-export", "Bearer "+token, body); r.OK || r.Code != core.CodeConflict {
		t.Fatalf("stale: %+v", r)
	}
	for _, path := range []string{"/admin/params/highlight-export", "/admin/params/highlight-export/history", "/admin/params/highlight-export/history/1"} {
		if r := call("GET", path, "Bearer "+token, nil); !r.OK || !strings.Contains(r.Message, `"version":1`) {
			t.Fatalf("read: %+v", r)
		}
	}
}

func TestHighlightExportAuthorizedWithoutSecret(t *testing.T) {
	f := newHighlightDeviceFixture(t)
	s := f.server
	if _, err := s.ClearHighlightSecret(context.Background(), core.DefaultHighlightConfig().Provider, "root"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutHighlightExportPolicy(context.Background(), json.RawMessage(exportDraft), "root", 0); err != nil {
		t.Fatal(err)
	}
	req := core.HighlightAuthRequest{SignedEnvelope: f.envelope(t, highlightTask("export-task", "", "highlight"), "export-allowed"), SourceIP: "10.90.0.1", Purpose: core.HighlightAuthPurpose("policy-resolve"), TaskID: "export-task"}
	response := s.AuthorizeHighlight(context.Background(), req)
	wire, _ := json.Marshal(response)
	if !response.OK || !strings.Contains(string(wire), `"policy_ref"`) || strings.Contains(string(wire), "secret_revision") || response.Execution != nil {
		t.Fatalf("policy resolve: %s", wire)
	}
	for i, mutate := range []func(*core.HighlightAuthRequest){
		func(r *core.HighlightAuthRequest) { r.Usage = &core.HighlightUsage{} },
		func(r *core.HighlightAuthRequest) { r.RequestID = "request-1" },
		func(r *core.HighlightAuthRequest) { r.ConfigRef = &f.ref },
		func(r *core.HighlightAuthRequest) { r.Purpose = "invalid" },
	} {
		invalid := req
		invalid.SignedEnvelope = f.envelope(t, highlightTask("export-task", "", "highlight"), "export-invalid-"+string(rune('a'+i)))
		mutate(&invalid)
		if denied := s.AuthorizeHighlight(context.Background(), invalid); denied.OK {
			t.Fatalf("invalid auth accepted: %+v", invalid)
		}
	}
	req.SignedEnvelope = f.envelope(t, highlightTask("wrong-task", "", "highlight"), "export-denied")
	if denied := s.AuthorizeHighlight(context.Background(), req); denied.OK {
		t.Fatal("unsigned task accepted")
	}
	req.SignedEnvelope = json.RawMessage(`{}`)
	if denied := s.AuthorizeHighlight(context.Background(), req); denied.OK {
		t.Fatal("unauthorized accepted")
	}
}
