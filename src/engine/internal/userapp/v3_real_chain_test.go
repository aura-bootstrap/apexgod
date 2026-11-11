package userapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	billingtest "fengshen-slicer/billingserver/testsupport"
	"fengshen-slicer/generation_server/contracts"
	generationtest "fengshen-slicer/generation_server/testsupport"
	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/v3engine"
)

const (
	testDeepSeekKey = "test-deepseek-key-not-for-production"
	testMiniMaxKey  = "test-minimax-key-not-for-production"
)

type realChain struct {
	billing       *billingtest.Harness
	generation    *generationtest.Harness
	upstreams     *generationtest.Upstreams
	authorization *generationAuthorization
	server        *server
	root          string
	imagePath     string
	imagePNG      []byte
	imageSHA      string
	outputDir     string
}

func newRealChain(t *testing.T) *realChain {
	t.Helper()
	upstreams := generationtest.NewUpstreams(t, testDeepSeekKey, testMiniMaxKey)
	return newRealChainWithUpstreams(t, upstreams, testDeepSeekKey, testMiniMaxKey)
}

func newRealChainWithUpstreams(t *testing.T, upstreams *generationtest.Upstreams, deepSeekKey, miniMaxKey string) *realChain {
	t.Helper()
	billing := billingtest.New(t)
	billing.ConfigureV3(t, upstreams.DeepSeekURL(), upstreams.MiniMaxURL(), deepSeekKey, miniMaxKey)
	authorization := &generationAuthorization{delegate: billing}
	generation := generationtest.NewHarness(t, authorization, billing.Secrets, upstreams)
	generation.AcceptFaces()
	root := t.TempDir()
	t.Setenv(v3DataRootEnv, root)
	t.Setenv("FENGSHEN_SLICER_RUNTIME", "test")
	t.Setenv("FENGSHEN_CARDKEY_URL", billing.HTTP.URL)
	t.Setenv(generationURLEnv, generation.URL())
	previousVersion := appVersion
	appVersion = "3.1.0"
	t.Cleanup(func() { appVersion = previousVersion })
	engineServer := newServer(root, filepath.Join(root, "v2-config-must-not-exist.json"))
	if engineServer.v3Err != nil {
		t.Fatal(engineServer.v3Err)
	}
	engineServer.guard.HardwareFunc = func() ([]cardkey.HardwareFingerprint, error) {
		return []cardkey.HardwareFingerprint{{Type: cardkey.HardwareSMBIOSUUID, Hash: strings.Repeat("a", 64)}}, nil
	}
	engineServer.guard.VMHintFunc = func() bool { return false }
	if _, err := engineServer.guard.Activate(context.Background(), billing.GenerateCard(t)); err != nil {
		t.Fatalf("activate real billing card: %v", err)
	}
	canvas := image.NewRGBA(image.Rect(0, 0, 3, 2))
	canvas.Set(1, 1, color.RGBA{R: 200, G: 120, B: 80, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, canvas); err != nil {
		t.Fatal(err)
	}
	imagePNG := encoded.Bytes()
	imagePath := filepath.Join(t.TempDir(), "portrait.png")
	if err := os.WriteFile(imagePath, imagePNG, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(imagePNG)
	chain := &realChain{
		billing: billing, generation: generation, upstreams: upstreams, authorization: authorization, server: engineServer, root: root,
		imagePath: imagePath, imagePNG: imagePNG, imageSHA: hex.EncodeToString(digest[:]), outputDir: t.TempDir(),
	}
	t.Cleanup(chain.closeEngine)
	return chain
}

func (c *realChain) closeEngine() {
	if c.server == nil {
		return
	}
	_ = c.server.v3Store.Close()
	if c.server.hub.logf != nil {
		c.server.hub.logf.Close()
	}
	c.server = nil
}

func configureTestHardware(engineServer *server) {
	engineServer.guard.HardwareFunc = func() ([]cardkey.HardwareFingerprint, error) {
		return []cardkey.HardwareFingerprint{{Type: cardkey.HardwareSMBIOSUUID, Hash: strings.Repeat("a", 64)}}, nil
	}
	engineServer.guard.VMHintFunc = func() bool { return false }
}

func (c *realChain) restartEngine(t *testing.T) {
	t.Helper()
	c.closeEngine()
	engineServer := newServer(c.root, filepath.Join(c.root, "v2-config-must-not-exist.json"))
	if engineServer.v3Err != nil {
		t.Fatal(engineServer.v3Err)
	}
	configureTestHardware(engineServer)
	c.server = engineServer
}

func (c *realChain) createDraft(t *testing.T, name string) *v3engine.PortraitVideoDraft {
	t.Helper()
	runNow := true
	return &v3engine.PortraitVideoDraft{
		Name: name, LocalImagePath: c.imagePath, ImageSHA256: c.imageSHA,
		TemplateID: "portrait-template", TemplateVersion: 7, Resolution: "768P", DurationSeconds: 8, Ratio: "16:9",
		OutputDir: c.outputDir, RunNow: &runNow,
	}
}

func (c *realChain) driveWorkerOnPoll(localID string) {
	c.server.v3.Sleep = func(ctx context.Context, _ time.Duration) error {
		job, err := c.server.v3Store.Get(ctx, localID)
		if err != nil {
			return err
		}
		c.generation.Advance(time.Second)
		return c.generation.Process(ctx, job.RemoteID)
	}
}

func (c *realChain) createRemote(t *testing.T, name string) string {
	t.Helper()
	local, err := c.server.v3.Create(context.Background(), *c.createDraft(t, name))
	if err != nil {
		t.Fatalf("create local task: %v", err)
	}
	c.server.v3.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	if err := c.server.v3.Run(context.Background(), local.ID); err != context.Canceled {
		t.Fatalf("run until remote attachment: %v", err)
	}
	local, err = c.server.v3Store.Get(context.Background(), local.ID)
	if err != nil || local.RemoteID == "" {
		t.Fatalf("remote task was not attached: local=%+v err=%v", local, err)
	}
	return local.ID
}

func TestV3RealChainPortraitTemplateToPrivateVideo(t *testing.T) {
	chain := newRealChain(t)
	ctx := context.Background()
	chain.upstreams.SetMiniMaxTaskStatus("succeeded")
	local, err := chain.server.v3.Create(ctx, *chain.createDraft(t, "真实整链"))
	if err != nil {
		t.Fatalf("create local task: %v", err)
	}
	chain.driveWorkerOnPoll(local.ID)
	if err := chain.server.v3.Run(ctx, local.ID); err != nil {
		t.Fatalf("run real chain: %v", err)
	}
	local, err = chain.server.v3Store.Get(ctx, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if local.Status != contracts.JobSucceeded || local.RemoteID == "" || len(local.Artifacts) != 1 {
		t.Fatalf("local task did not finish with one video: %+v lastError=%+v", local, local.LastError)
	}
	remote := chain.generation.Job(ctx, local.RemoteID)
	if remote == nil || remote.Status != contracts.JobSucceeded || remote.Refinement == nil || remote.ProviderRef != "video-test-1" {
		t.Fatalf("remote task did not persist the two-stage result: %+v", remote)
	}
	wantTemplate := contracts.TextTemplate{
		ID: "portrait-template", Version: 7, Name: "正脸模板", VisualRequirement: "原始画面需求",
		CameraRequirement: "原始运镜需求", DialogueText: "原始人物台词",
	}
	if remote.ExecutionSnapshot.Template != wantTemplate {
		t.Fatalf("template snapshot changed: got %+v want %+v", remote.ExecutionSnapshot.Template, wantTemplate)
	}
	if remote.Refinement.RefinedVisual != "微调后的正脸画面" || remote.Refinement.RefinedDialogue != "微调后的自然台词" ||
		remote.Refinement.FinalPrompt.CameraRequirement != "原始运镜需求" {
		t.Fatalf("refinement was not persisted correctly: %+v", remote.Refinement)
	}
	deepSeekCalls := chain.upstreams.DeepSeekSubmissions()
	if len(deepSeekCalls) != 1 || deepSeekCalls[0].VisualRequirement != "原始画面需求" || deepSeekCalls[0].DialogueText != "原始人物台词" {
		t.Fatalf("DeepSeek received wrong template fields: %+v", deepSeekCalls)
	}
	miniMaxCalls := chain.upstreams.MiniMaxSubmissions()
	if len(miniMaxCalls) != 1 {
		t.Fatalf("MiniMax submit count=%d, want 1", len(miniMaxCalls))
	}
	wantPrompt := "画面需求：\n微调后的正脸画面\n\n人物台词：\n微调后的自然台词\n\n运镜需求：\n原始运镜需求"
	if !bytes.Equal(miniMaxCalls[0].ImagePNG, chain.imagePNG) || miniMaxCalls[0].Prompt != wantPrompt ||
		miniMaxCalls[0].Model != contracts.MiniMaxModel || miniMaxCalls[0].Duration != 8 ||
		miniMaxCalls[0].Resolution != "768P" || miniMaxCalls[0].Ratio != "16:9" {
		t.Fatalf("MiniMax did not receive the original image and complete prompt: %+v", miniMaxCalls[0])
	}
	wantCalls := []generationtest.Call{
		{Sequence: 1, Provider: "deepseek", Operation: "refine"},
		{Sequence: 2, Provider: "minimax", Operation: "submit"},
		{Sequence: 3, Provider: "minimax", Operation: "status"},
		{Sequence: 4, Provider: "minimax", Operation: "content"},
	}
	if got := chain.upstreams.Calls(); !reflect.DeepEqual(got, wantCalls) {
		t.Fatalf("upstream order=%+v want %+v", got, wantCalls)
	}
	artifact := local.Artifacts[0]
	video := []byte("private-video-from-real-worker")
	digest := sha256.Sum256(video)
	if artifact.DeliverySHA != hex.EncodeToString(digest[:]) || artifact.DeliverySize != int64(len(video)) || artifact.State != "delivered" {
		t.Fatalf("delivered artifact metadata is invalid: %+v", artifact)
	}
	delivered, err := os.ReadFile(artifact.DeliveryPath)
	if err != nil || !bytes.Equal(delivered, video) {
		t.Fatalf("local video mismatch: path=%q err=%v", artifact.DeliveryPath, err)
	}
	if _, err := os.Stat(filepath.Join(chain.root, "v2-config-must-not-exist.json")); !os.IsNotExist(err) {
		t.Fatalf("production chain touched V2 config: %v", err)
	}
	if _, err := os.Stat(filepath.Join(chain.root, "tasks.db")); !os.IsNotExist(err) {
		t.Fatalf("production chain touched V2 task database: %v", err)
	}
	if _, err := os.Stat(filepath.Join(chain.root, "bin")); !os.IsNotExist(err) {
		t.Fatalf("production chain initialized ffmpeg tools: %v", err)
	}
}

func TestV3RealChainRejectsNonFrontalImageBeforeAnyJobOrModelCall(t *testing.T) {
	chain := newRealChain(t)
	chain.generation.RejectFaces(contracts.CodeImageNotFrontal)
	local, err := chain.server.v3.Create(context.Background(), *chain.createDraft(t, "非正脸拒绝"))
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.server.v3.Run(context.Background(), local.ID); err != nil {
		t.Fatalf("rejected image run: %v", err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if local.Status != contracts.JobFailed || local.RemoteID != "" || local.LastError == nil || local.LastError.Code != string(contracts.CodeImageNotFrontal) {
		t.Fatalf("non-frontal image was not failed closed: %+v", local)
	}
	if calls := chain.upstreams.Calls(); len(calls) != 0 {
		t.Fatalf("invalid image reached an upstream: %+v", calls)
	}
	if dispatches := chain.generation.Dispatches(); len(dispatches) != 0 {
		t.Fatalf("invalid image created remote jobs: %+v", dispatches)
	}
}

func TestV3RealChainDeepSeekFailureNeverSubmitsMiniMax(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "文本微调失败")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	chain.upstreams.SetDeepSeekStatus(500)
	var remote *contracts.Job
	for attempt := 0; attempt < 4; attempt++ {
		chain.generation.Advance(time.Second)
		if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
			t.Fatalf("process failed refinement: %v", err)
		}
		remote = chain.generation.Job(context.Background(), local.RemoteID)
		if remote != nil && remote.Status == contracts.JobFailed {
			break
		}
	}
	if remote == nil || remote.Status != contracts.JobFailed {
		t.Fatalf("DeepSeek failure did not reach a bounded failure: %+v", remote)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 0 {
		t.Fatalf("DeepSeek failure submitted MiniMax %d times", got)
	}
	if err := chain.server.v3.Run(context.Background(), localID); err != nil {
		t.Fatalf("publish refinement failure locally: %v", err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), localID)
	if err != nil || local.Status != contracts.JobFailed || len(local.Artifacts) != 0 {
		t.Fatalf("local refinement failure mismatch: local=%+v err=%v", local, err)
	}
}

func TestV3RealChainUnknownSubmitNeedsReviewWithoutResubmission(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "提交结果未知")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	chain.upstreams.SetMiniMaxSubmitStatus(0)
	if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
		t.Fatalf("process unknown submit: %v", err)
	}
	remote := chain.generation.Job(context.Background(), local.RemoteID)
	if remote == nil || remote.Status != contracts.JobNeedsReview || remote.SubmissionState != contracts.SubmissionUnknown {
		t.Fatalf("unknown submit was not held for review: %+v", remote)
	}
	chain.generation.RebuildWorker(t)
	chain.upstreams.SetMiniMaxSubmitStatus(200)
	chain.generation.Advance(24 * time.Hour)
	if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
		t.Fatalf("reprocess needs-review task: %v", err)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 1 {
		t.Fatalf("unknown submit was retried %d times, want exactly one attempt", got)
	}
	if err := chain.server.v3.Run(context.Background(), localID); err != nil {
		t.Fatal(err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), localID)
	if err != nil || local.Status != contracts.JobNeedsReview {
		t.Fatalf("local task did not preserve needs_review: local=%+v err=%v", local, err)
	}
}

func TestV3RealChainCancelUsesRemoteTerminalState(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "取消任务")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
		t.Fatalf("submit task before cancellation: %v", err)
	}
	chain.upstreams.SetMiniMaxTaskStatus("cancelled")
	if _, err := chain.server.v3.Cancel(context.Background(), localID); err != nil {
		t.Fatalf("request real remote cancellation: %v", err)
	}
	chain.generation.Advance(time.Second)
	if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
		t.Fatalf("process real remote cancellation: %v", err)
	}
	if err := chain.server.v3.Run(context.Background(), localID); err != nil {
		t.Fatalf("refresh cancelled task: %v", err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), localID)
	remote := chain.generation.Job(context.Background(), local.RemoteID)
	if err != nil || local.Status != contracts.JobCancelled || remote == nil || remote.Status != contracts.JobCancelled || len(local.Artifacts) != 0 {
		t.Fatalf("cancellation mismatch: local=%+v remote=%+v err=%v", local, remote, err)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 1 {
		t.Fatalf("cancel flow submitted %d times, want 1", got)
	}
	if got := chain.upstreams.Count("minimax", "content"); got != 0 {
		t.Fatalf("cancel flow downloaded %d videos", got)
	}
}

func TestV3RealChainRestartRecoveryDoesNotRepeatAcceptedSubmission(t *testing.T) {
	chain := newRealChain(t)
	localID := chain.createRemote(t, "重启恢复")
	local, err := chain.server.v3Store.Get(context.Background(), localID)
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.generation.Process(context.Background(), local.RemoteID); err != nil {
		t.Fatalf("accept task before restart: %v", err)
	}
	remote := chain.generation.Job(context.Background(), local.RemoteID)
	if remote == nil || remote.Status != contracts.JobRunning || remote.SubmissionState != contracts.SubmissionAccepted {
		t.Fatalf("task was not accepted before restart: %+v", remote)
	}
	chain.generation.RebuildWorker(t)
	chain.upstreams.SetMiniMaxTaskStatus("succeeded")
	chain.restartEngine(t)
	chain.driveWorkerOnPoll(localID)
	chain.server.startV3Recovery()
	deadline := time.Now().Add(10 * time.Second)
	for {
		local, err = chain.server.v3Store.Get(context.Background(), localID)
		if err != nil {
			t.Fatal(err)
		}
		if local.Status == contracts.JobSucceeded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart recovery did not finish: %+v", local)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := chain.upstreams.Count("deepseek", "refine"); got != 1 {
		t.Fatalf("restart repeated DeepSeek %d times, want 1", got)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 1 {
		t.Fatalf("restart repeated MiniMax submit %d times, want 1", got)
	}
	if len(local.Artifacts) != 1 || local.Artifacts[0].State != "delivered" {
		t.Fatalf("restart did not deliver the existing submission: %+v", local.Artifacts)
	}
}
