package userapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/contracts"
	generationtest "fengshen-slicer/generation_server/testsupport"
	"fengshen-slicer/engine/internal/user/v3store"
)

const liveAcceptanceEnableEnv = "FENGSHEN_V3_LIVE_TEST"

type liveAcceptanceConfig struct {
	deepSeekURL string
	deepSeekKey string
	miniMaxURL  string
	miniMaxKey  string
	imagePath   string
}

func loadLiveAcceptanceConfig(t *testing.T) liveAcceptanceConfig {
	t.Helper()
	enabled := strings.TrimSpace(os.Getenv(liveAcceptanceEnableEnv))
	if enabled == "" {
		t.Skip("LIVE NOT EXECUTED: set FENGSHEN_V3_LIVE_TEST=1 with both provider URLs, key files and a frontal image")
	}
	if enabled != "1" {
		t.Fatal("LIVE FAILED: FENGSHEN_V3_LIVE_TEST must be exactly 1 when set")
	}
	values := make(map[string]string, 5)
	missing := make([]string, 0, 5)
	for _, name := range []string{
		"FENGSHEN_V3_LIVE_DEEPSEEK_URL",
		"FENGSHEN_V3_LIVE_DEEPSEEK_KEY_FILE",
		"FENGSHEN_V3_LIVE_MINIMAX_URL",
		"FENGSHEN_V3_LIVE_MINIMAX_KEY_FILE",
		"FENGSHEN_V3_LIVE_IMAGE",
	} {
		values[name] = strings.TrimSpace(os.Getenv(name))
		if values[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) != 0 {
		t.Fatalf("LIVE FAILED: missing required configuration: %s", strings.Join(missing, ", "))
	}
	readKey := func(name string) string {
		data, err := os.ReadFile(values[name])
		if err != nil {
			t.Fatalf("LIVE FAILED: could not read key file configured by %s", name)
		}
		key := strings.TrimSpace(string(data))
		if key == "" {
			t.Fatalf("LIVE FAILED: key file configured by %s is empty", name)
		}
		return key
	}
	return liveAcceptanceConfig{
		deepSeekURL: values["FENGSHEN_V3_LIVE_DEEPSEEK_URL"],
		deepSeekKey: readKey("FENGSHEN_V3_LIVE_DEEPSEEK_KEY_FILE"),
		miniMaxURL:  values["FENGSHEN_V3_LIVE_MINIMAX_URL"],
		miniMaxKey:  readKey("FENGSHEN_V3_LIVE_MINIMAX_KEY_FILE"),
		imagePath:   values["FENGSHEN_V3_LIVE_IMAGE"],
	}
}

func assertLiveTreeNoKeys(t *testing.T, root string, keys ...string) {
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
		for index, key := range keys {
			if key != "" && bytes.Contains(data, []byte(key)) {
				t.Fatalf("LIVE FAILED: provider key %d persisted in client file %s", index+1, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestV3LiveProviderChainAcceptance(t *testing.T) {
	config := loadLiveAcceptanceConfig(t)
	imagePNG, err := os.ReadFile(config.imagePath)
	if err != nil || len(imagePNG) == 0 {
		t.Fatal("LIVE FAILED: frontal image could not be read or is empty")
	}
	imageDigest := sha256.Sum256(imagePNG)
	upstreams := generationtest.NewLiveUpstreams(t, config.deepSeekURL, config.miniMaxURL)
	chain := newRealChainWithUpstreams(t, upstreams, config.deepSeekKey, config.miniMaxKey)
	if !chain.upstreams.Live() {
		t.Fatal("LIVE FAILED: fake upstreams cannot satisfy live acceptance")
	}
	chain.imagePath = config.imagePath
	chain.imagePNG = imagePNG
	chain.imageSHA = hex.EncodeToString(imageDigest[:])
	draft := chain.createDraft(t, "真实 Provider 验收")
	draft.Resolution = "480p"
	draft.DurationSeconds = 4
	draft.Ratio = "adaptive"

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	local, err := chain.server.v3.Create(ctx, *draft)
	if err != nil {
		t.Fatalf("LIVE FAILED: create local task: %v", err)
	}
	chain.server.v3.Sleep = func(ctx context.Context, _ time.Duration) error {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		job, err := chain.server.v3Store.Get(ctx, local.ID)
		if err != nil {
			return err
		}
		chain.generation.Advance(5 * time.Second)
		return chain.generation.Process(ctx, job.RemoteID)
	}
	if err := chain.server.v3.Run(ctx, local.ID); err != nil {
		t.Fatalf("LIVE FAILED: provider chain did not complete: %v", err)
	}
	local, err = chain.server.v3Store.Get(context.Background(), local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if local.Status != contracts.JobSucceeded || local.RemoteID == "" || local.ImageState != v3store.ImageValidated || len(local.Artifacts) != 1 {
		t.Fatalf("LIVE FAILED: local status=%s image=%s artifacts=%d", local.Status, local.ImageState, len(local.Artifacts))
	}
	remote := chain.generation.Job(context.Background(), local.RemoteID)
	if remote == nil || remote.Status != contracts.JobSucceeded || remote.Refinement == nil || remote.ProviderRef == "" || len(remote.Artifacts) != 1 {
		t.Fatal("LIVE FAILED: remote job did not persist refinement and one private artifact")
	}
	wantTemplate := contracts.TextTemplate{
		ID: "portrait-template", Version: 7, Name: "正脸模板", VisualRequirement: "原始画面需求",
		CameraRequirement: "原始运镜需求", DialogueText: "原始人物台词",
	}
	if remote.ExecutionSnapshot.Template != wantTemplate {
		t.Fatal("LIVE FAILED: template snapshot differs from the authorized template")
	}
	if remote.Refinement.FinalPrompt.CameraRequirement != wantTemplate.CameraRequirement ||
		remote.Refinement.RefinedVisual == "" || remote.Refinement.RefinedDialogue == "" {
		t.Fatal("LIVE FAILED: refined fields or original camera requirement were not persisted")
	}
	deepSeekCalls := chain.upstreams.DeepSeekSubmissions()
	if len(deepSeekCalls) != 1 || deepSeekCalls[0].VisualRequirement != wantTemplate.VisualRequirement ||
		deepSeekCalls[0].DialogueText != wantTemplate.DialogueText {
		t.Fatal("LIVE FAILED: DeepSeek did not receive exactly the template visual and dialogue fields")
	}
	miniMaxCalls := chain.upstreams.MiniMaxSubmissions()
	if len(miniMaxCalls) != 1 || !bytes.Equal(miniMaxCalls[0].ImagePNG, imagePNG) ||
		miniMaxCalls[0].Prompt != remote.Refinement.FinalPrompt.Text || miniMaxCalls[0].Model != contracts.MiniMaxModel ||
		miniMaxCalls[0].Duration != 4 || miniMaxCalls[0].Resolution != "480p" || miniMaxCalls[0].Ratio != "adaptive" {
		t.Fatal("LIVE FAILED: MiniMax request did not contain the original image, complete prompt and native output options")
	}
	if got := chain.upstreams.Count("deepseek", "refine"); got != 1 {
		t.Fatalf("LIVE FAILED: DeepSeek calls=%d", got)
	}
	if got := chain.upstreams.Count("minimax", "submit"); got != 1 {
		t.Fatalf("LIVE FAILED: MiniMax submissions=%d", got)
	}
	if chain.upstreams.Count("minimax", "status") == 0 || chain.upstreams.Count("minimax", "content") == 0 {
		t.Fatal("LIVE FAILED: MiniMax status or content endpoint was not called")
	}
	calls := chain.upstreams.Calls()
	if len(calls) < 4 || calls[0].Provider != "deepseek" || calls[0].Operation != "refine" ||
		calls[1].Provider != "minimax" || calls[1].Operation != "submit" {
		t.Fatal("LIVE FAILED: DeepSeek did not complete before MiniMax submission")
	}
	artifact := local.Artifacts[0]
	video, err := os.ReadFile(artifact.DeliveryPath)
	if err != nil || len(video) == 0 {
		t.Fatal("LIVE FAILED: delivered video could not be read or is empty")
	}
	videoDigest := sha256.Sum256(video)
	videoSHA := hex.EncodeToString(videoDigest[:])
	if artifact.State != "delivered" || artifact.DeliverySHA != videoSHA || artifact.DeliverySize != int64(len(video)) ||
		remote.Artifacts[0].SHA256 != videoSHA {
		t.Fatal("LIVE FAILED: private artifact and delivered video hashes differ")
	}
	chain.closeEngine()
	assertLiveTreeNoKeys(t, chain.root, config.deepSeekKey, config.miniMaxKey)
	assertLiveTreeNoKeys(t, chain.outputDir, config.deepSeekKey, config.miniMaxKey)
	t.Logf("LIVE EXECUTED: real DeepSeek refinement, MiniMax-H3 generation, private download and %d-byte local delivery passed", len(video))
}
