package userapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	billingtest "fengshen-slicer/billingserver/testsupport"
	"fengshen-slicer/generation_server/contracts"
	generationtest "fengshen-slicer/generation_server/testsupport"
)

type generationAuthorization struct {
	delegate generationtest.AuthorizationInvoker
	mu       sync.Mutex
	err      error
}

func (a *generationAuthorization) InvokeGenerationAuth(ctx context.Context, payload []byte) ([]byte, error) {
	a.mu.Lock()
	err := a.err
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return a.delegate.InvokeGenerationAuth(ctx, payload)
}

func (a *generationAuthorization) SetError(err error) {
	a.mu.Lock()
	a.err = err
	a.mu.Unlock()
}

func assertNoProviderCanaries(t *testing.T, label string, data []byte) {
	t.Helper()
	for index, canary := range [][]byte{[]byte(testDeepSeekKey), []byte(testMiniMaxKey)} {
		if bytes.Contains(data, canary) {
			t.Fatalf("%s contains provider canary %d", label, index+1)
		}
	}
}

func assertJSONNoProviderCanaries(t *testing.T, label string, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s: %v", label, err)
	}
	assertNoProviderCanaries(t, label, data)
	return data
}

func assertNoForbiddenText(t *testing.T, label string, data []byte, forbidden ...string) {
	t.Helper()
	for _, value := range forbidden {
		if value != "" && bytes.Contains(data, []byte(value)) {
			t.Fatalf("%s contains forbidden field or endpoint %q", label, value)
		}
	}
}

func assertTreeNoProviderCanaries(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		assertNoProviderCanaries(t, path, data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func runRealChainToSucceeded(t *testing.T, chain *realChain, name string) string {
	t.Helper()
	chain.upstreams.SetMiniMaxTaskStatus("succeeded")
	local, err := chain.server.v3.Create(context.Background(), *chain.createDraft(t, name))
	if err != nil {
		t.Fatal(err)
	}
	chain.driveWorkerOnPoll(local.ID)
	if err := chain.server.v3.Run(context.Background(), local.ID); err != nil {
		t.Fatal(err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), local.ID)
	if err != nil || local.Status != contracts.JobSucceeded || local.RemoteID == "" {
		t.Fatal("real chain did not reach local success")
	}
	return local.ID
}

func processRemoteUntilFailed(t *testing.T, chain *realChain, remoteID string) *contracts.Job {
	t.Helper()
	for attempt := 0; attempt < 6; attempt++ {
		chain.generation.Advance(time.Second)
		if err := chain.generation.Process(context.Background(), remoteID); err != nil {
			t.Fatal("worker returned an unexpected infrastructure error")
		}
		remote := chain.generation.Job(context.Background(), remoteID)
		if remote != nil && remote.Status == contracts.JobFailed {
			return remote
		}
	}
	t.Fatal("worker did not reach its bounded failure state")
	return nil
}

func TestV3SecurityGateCanaryStaysInsideControlledSecretStore(t *testing.T) {
	chain := newRealChain(t)
	localID := runRealChainToSucceeded(t, chain, "秘密泄漏门禁")

	responses := []any{
		chain.billing.Admin(t, http.MethodGet, "/admin/params?track=v3", nil),
		chain.billing.Admin(t, http.MethodPost, "/admin/params/locks?track=v3", map[string]any{"version": 1, "max_client_version": "3.1.0"}),
		chain.billing.Admin(t, http.MethodGet, "/admin/params/history?track=v3", nil),
		chain.billing.Admin(t, http.MethodGet, "/admin/params/history/1?track=v3", nil),
		chain.billing.Admin(t, http.MethodGet, "/admin/params/locks/1?track=v3", nil),
	}
	for _, response := range responses {
		assertJSONNoProviderCanaries(t, "management response", response)
	}
	paramPackSeen := false
	for _, response := range chain.billing.Responses() {
		assertNoProviderCanaries(t, "billing HTTP response "+response.Path, response.Body)
		if bytes.Contains(response.Body, []byte(`"param_pack"`)) && bytes.Contains(response.Body, []byte(`"config_track":"v3"`)) {
			paramPackSeen = true
		}
	}
	if !paramPackSeen {
		t.Fatal("test did not observe an encrypted V3 client parameter pack")
	}
	clientConfig, _, err := chain.server.guard.FetchV3(context.Background(), "3.1.0")
	if err != nil {
		t.Fatal(err)
	}
	clientJSON := assertJSONNoProviderCanaries(t, "V3 client projection", clientConfig)
	assertNoForbiddenText(t, "V3 client projection", clientJSON, "secret_arn", "execution_snapshot", chain.upstreams.DeepSeekURL(), chain.upstreams.MiniMaxURL())

	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	localJSON := assertJSONNoProviderCanaries(t, "local job and artifact metadata", local)
	assertNoForbiddenText(t, "local job and artifact metadata", localJSON, "secret_arn", "execution_snapshot", "upload_url", "required_headers")
	remote := chain.generation.Job(context.Background(), local.RemoteID)
	if remote == nil {
		t.Fatal("remote job is missing")
	}
	assertJSONNoProviderCanaries(t, "internal job persistence", remote)
	viewJSON := assertJSONNoProviderCanaries(t, "public job DTO", remote.View())
	assertNoForbiddenText(t, "public job DTO", viewJSON, "secret_arn", "execution_snapshot", "storage_key", "upload_url", "required_headers")

	chain.closeEngine()
	assertTreeNoProviderCanaries(t, chain.root)
	assertTreeNoProviderCanaries(t, chain.outputDir)
}

func TestV3SecurityGateSecretsManagerFailureIsSanitizedAndBlocksMiniMax(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "秘密读取故障")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	chain.billing.Secrets.SetGetError(billingtest.DeepSeekSecretARN, errors.New("secret backend unavailable: "+testDeepSeekKey))
	remote := processRemoteUntilFailed(t, chain, local.RemoteID)
	assertJSONNoProviderCanaries(t, "secret failure remote job", remote)
	assertJSONNoProviderCanaries(t, "secret failure public DTO", remote.View())
	if got := chain.upstreams.Count("minimax", "submit"); got != 0 {
		t.Fatalf("secret failure submitted MiniMax %d times", got)
	}
	if err := chain.server.v3.Run(context.Background(), localID); err != nil {
		t.Fatal(err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), localID)
	if err != nil || local.Status != contracts.JobFailed {
		t.Fatal("secret failure was not published as a local failure")
	}
	assertJSONNoProviderCanaries(t, "secret failure local job", local)
	chain.closeEngine()
	assertTreeNoProviderCanaries(t, chain.root)
}

func TestV3SecurityGatePrivateImageReadFailureNeverSubmitsMiniMax(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "对象存储故障")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	chain.generation.Store.SetReadError(errors.New("private image backend unavailable: " + testMiniMaxKey))
	if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
		t.Fatal("initial refinement and submission failed unexpectedly")
	}
	remote := processRemoteUntilFailed(t, chain, local.RemoteID)
	assertJSONNoProviderCanaries(t, "storage failure remote job", remote)
	if got := chain.upstreams.Count("deepseek", "refine"); got != 1 {
		t.Fatalf("storage retries repeated DeepSeek %d times", got)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 0 {
		t.Fatalf("private image failure submitted MiniMax %d times", got)
	}
	if err := chain.server.v3.Run(context.Background(), localID); err != nil {
		t.Fatal(err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), localID)
	if err != nil || local.Status != contracts.JobFailed {
		t.Fatal("private image failure was not published as a local failure")
	}
	assertJSONNoProviderCanaries(t, "storage failure local job", local)
	chain.closeEngine()
	assertTreeNoProviderCanaries(t, chain.root)
}

func TestV3SecurityGateDynamoDBFailureBlocksModelsAndRecoversOnce(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "数据库故障")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	chain.generation.SetDynamoDBError(errors.New("DynamoDB unavailable"))
	if err := chain.generation.Process(context.Background(), local.RemoteID); err == nil {
		t.Fatal("DynamoDB failure was not propagated to the worker")
	}
	if calls := chain.upstreams.Calls(); len(calls) != 0 {
		t.Fatal("DynamoDB failure reached an upstream model")
	}
	chain.generation.SetDynamoDBError(nil)
	chain.upstreams.SetMiniMaxTaskStatus("succeeded")
	chain.driveWorkerOnPoll(localID)
	if err := chain.server.v3.Run(context.Background(), localID); err != nil {
		t.Fatal(err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), localID)
	if err != nil || local.Status != contracts.JobSucceeded {
		t.Fatal("DynamoDB recovery did not complete the existing job")
	}
	if got := chain.upstreams.Count("deepseek", "refine"); got != 1 {
		t.Fatalf("DynamoDB recovery called DeepSeek %d times", got)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 1 {
		t.Fatalf("DynamoDB recovery called MiniMax submit %d times", got)
	}
}

func TestV3SecurityGateBillingOutagePreservesOldJobAndV2Authorization(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "授权故障隔离")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	chain.upstreams.SetMiniMaxTaskStatus("succeeded")
	var remote *contracts.Job
	for attempt := 0; attempt < 5; attempt++ {
		chain.generation.Advance(time.Second)
		if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
			t.Fatal("worker failed before billing outage")
		}
		remote = chain.generation.Job(context.Background(), local.RemoteID)
		if remote != nil && remote.Status == contracts.JobSucceeded {
			break
		}
	}
	if remote == nil || remote.Status != contracts.JobSucceeded || len(remote.Artifacts) != 1 {
		t.Fatal("existing job did not privatize its artifact before billing outage")
	}

	chain.authorization.SetError(errors.New("billing generation authorization unavailable"))
	newLocal, err := chain.server.v3.Create(context.Background(), *chain.createDraft(t, "授权中断新消费"))
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.server.v3.Run(context.Background(), newLocal.ID); err == nil {
		t.Fatal("billing outage unexpectedly authorized new consumption")
	}
	newLocal, err = chain.server.v3Store.Get(context.Background(), newLocal.ID)
	if err != nil || newLocal.RemoteID != "" {
		t.Fatal("billing outage created a remote job")
	}

	if err := chain.server.v3.Run(context.Background(), localID); err != nil {
		t.Fatal("existing job query or download depended on billing")
	}
	local, err = chain.server.v3Store.Get(context.Background(), localID)
	if err != nil || local.Status != contracts.JobSucceeded || len(local.Artifacts) != 1 || local.Artifacts[0].State != "delivered" {
		t.Fatal("existing job was not delivered during billing outage")
	}
	if err := chain.server.guard.Check(context.Background()); err != nil {
		t.Fatal("V3 generation authorization outage affected V2 device authorization")
	}
	if got := chain.upstreams.Count("deepseek", "refine"); got != 1 {
		t.Fatalf("billing outage changed DeepSeek calls to %d", got)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 1 {
		t.Fatalf("billing outage changed MiniMax submissions to %d", got)
	}
}
