package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/aura-bootstrap/apexgod_model_center/internal/components"
	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
)

// Component fixtures record admission claims only; they are never executed.
func autoBindComponentFixture(t *testing.T, m *Manager, id, version string, modelRefs []string) {
	t.Helper()
	autoBindComponentFixtureBody(t, m, id, version, modelRefs, "autobind fixture; never executed: "+id+"/"+version)
}

func autoBindComponentFixtureBody(t *testing.T, m *Manager, id, version string, modelRefs []string, body string) {
	t.Helper()
	dir := components.ComponentDirectory(m.componentRoot, id, version)
	protocols := []string{autoBindProtocol(id)}
	if id == "vsr-runner" {
		protocols = []string{autoBindSceneProtocol("subtitle.remove", id)}
	}
	if id == "llama-runtime" {
		protocols = append(protocols, autoBindSceneProtocol("subtitle.rewrite", id))
	}
	if id == "whisper-stream" {
		protocols = append(protocols, "--apexgod-stream-v1")
	}
	manifest := components.Manifest{
		Schema: 1, ComponentID: id, Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH,
		EntryType: "executable", Entry: "bin/runner.exe", Packaging: "native",
		Protocols: protocols, ModelRefs: modelRefs, StartupReportRef: "startup.json",
	}
	put(t, filepath.Join(dir, "bin", "runner.exe"), body)
	sum := sha256.Sum256([]byte(body))
	manifest.Files = []components.File{{Path: "bin/runner.exe", Bytes: strconv.Itoa(len(body)), SHA256: hex.EncodeToString(sum[:])}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "manifest.json"), string(raw))
	sum = sha256.Sum256(raw)
	zero := 0
	report := components.StartupReport{
		Schema: 1, ComponentID: id, Version: version, ManifestSHA256: hex.EncodeToString(sum[:]),
		StartupTest: "passed", CleanEnvironment: "not_verified", ProtocolEvidence: "declared_not_tested", Inference: "not_tested",
		MetadataOnly: &components.MetadataOnlyEvidence{Arguments: []string{"--component-info"}, ExitCode: &zero, CheckedAt: time.Now().UTC(), NoModelLoad: true, NoNetwork: true, NoCompilation: true},
	}
	raw, err = json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "startup.json"), string(raw))
}

func autoBindWeightFixtures(t *testing.T, m *Manager) {
	t.Helper()
	put(t, filepath.Join(m.root, "models", "ggml-small.bin"), "small alternative")
	put(t, filepath.Join(m.root, "models", "ggml-large-v3-turbo.bin"), "turbo preferred")
	put(t, filepath.Join(m.root, "models", "ggml-silero-v5.1.2.bin"), "vad")
	put(t, filepath.Join(m.root, "models", "qwen2.5-1.5b-instruct-q4_k_m.gguf"), "text preferred")
	vision := filepath.Join(m.root, "models", "models--ggml-org--SmolVLM-500M-Instruct-GGUF", "snapshots", "rev-a")
	put(t, filepath.Join(vision, "SmolVLM-500M-Instruct-Q8_0.gguf"), "vision model")
	put(t, filepath.Join(vision, "mmproj-SmolVLM-500M-Instruct-f16.gguf"), "vision projector")
	put(t, filepath.Join(m.root, "external", "haar", "haarcascade_frontalface_default.xml"), "frontal")
	put(t, filepath.Join(m.root, "external", "haar", "haarcascade_profileface.xml"), "profile")
}

func autoBindDeliveredComponents(t *testing.T, m *Manager) {
	t.Helper()
	autoBindComponentFixture(t, m, "whisper-stream", "4979e04-stream-v2-vulkan", []string{"whisper-asr", "whisper-vad"})
	autoBindComponentFixture(t, m, "llama-runtime", "b12182-apexgod3-vulkan", []string{"local-text", "local-vision"})
	autoBindComponentFixture(t, m, "haar-consumer", "1", []string{"haar-frontal", "haar-profile"})
}

func autoBindBoundPaths(t *testing.T, m *Manager, scene, modelID string) []string {
	t.Helper()
	view := m.BindingSnapshot()
	binding, ok := view.Bindings[scene]
	if !ok {
		t.Fatalf("scene %s not bound", scene)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inventory := m.inventories[binding.InventoryID]
	if inventory == nil {
		t.Fatalf("binding inventory lost: %s", binding.InventoryID)
	}
	var out []string
	for _, selection := range binding.Files {
		if selection.ModelID != modelID {
			continue
		}
		for _, state := range inventory.Models {
			if state.ID != modelID {
				continue
			}
			for _, file := range state.files {
				if file.ID == selection.FileID {
					out = append(out, filepath.Base(file.Path))
				}
			}
		}
	}
	return out
}

func TestAutoBindFreshInstallBindsDeliveredScenes(t *testing.T) {
	m := fixtureManager(t)
	autoBindWeightFixtures(t, m)
	autoBindDeliveredComponents(t, m)
	m.autoBindStartup(context.Background())
	view := m.BindingSnapshot()
	if view.Error != "" || view.Revision != 6 || len(view.Bindings) != 6 {
		t.Fatalf("fresh install snapshot: %+v", view)
	}
	transcribe := view.Bindings["highlight.transcribe"]
	if transcribe.Component.ID != "whisper-stream" || transcribe.Device != "vulkan" || len(transcribe.Files) != 2 {
		t.Fatalf("transcribe binding: %+v", transcribe)
	}
	if paths := autoBindBoundPaths(t, m, "highlight.transcribe", "whisper-asr"); len(paths) != 1 || paths[0] != "ggml-large-v3-turbo.bin" {
		t.Fatalf("whisper preference not honored: %v", paths)
	}
	if paths := autoBindBoundPaths(t, m, "highlight.transcribe", "whisper-vad"); len(paths) != 1 {
		t.Fatalf("stream VAD not attached: %v", paths)
	}
	score := view.Bindings["highlight.score"]
	if score.Component.ID != "llama-runtime" || score.Device != "vulkan" || len(score.Files) != 1 {
		t.Fatalf("score binding: %+v", score)
	}
	if paths := autoBindBoundPaths(t, m, "highlight.score", "local-text"); len(paths) != 1 || paths[0] != "qwen2.5-1.5b-instruct-q4_k_m.gguf" {
		t.Fatalf("text preference not honored: %v", paths)
	}
	rewrite := view.Bindings["subtitle.rewrite"]
	if rewrite.Component.ID != "llama-runtime" || rewrite.Component.Protocol != "subtitle_rewrite/v1" || len(rewrite.Files) != 1 {
		t.Fatalf("rewrite binding: %+v", rewrite)
	}
	vision := view.Bindings["highlight.vision"]
	if len(vision.Files) != 2 {
		t.Fatalf("vision pair incomplete: %+v", vision)
	}
	if paths := autoBindBoundPaths(t, m, "highlight.vision", "local-vision"); len(paths) != 2 {
		t.Fatalf("vision paths: %v", paths)
	}
	face := view.Bindings["image.face"]
	if face.Component.ID != "haar-consumer" || face.Device != "cpu" || len(face.Files) != 2 {
		t.Fatalf("face binding: %+v", face)
	}
	for _, scene := range []string{"timbre.separate", "timbre.convert"} {
		if _, ok := view.Bindings[scene]; ok {
			t.Fatalf("undelivered scene bound: %s", scene)
		}
	}
	for _, binding := range view.Bindings {
		if binding.Component.ManifestSHA256 == "" || binding.Ref.SHA256 == "" {
			t.Fatalf("binding without verified identity: %+v", binding)
		}
	}
}

func TestAutoBindKeepsFreshBindings(t *testing.T) {
	m := fixtureManager(t)
	autoBindWeightFixtures(t, m)
	autoBindDeliveredComponents(t, m)
	m.autoBindStartup(context.Background())
	before := m.BindingSnapshot()
	m.autoBindStartup(context.Background())
	after := m.BindingSnapshot()
	if after.Revision != before.Revision || after.Error != "" {
		t.Fatalf("fresh bindings rewritten: %+v -> %+v", before, after)
	}
	for scene, binding := range before.Bindings {
		if after.Bindings[scene].Ref != binding.Ref {
			t.Fatalf("scene %s overwritten: %+v -> %+v", scene, binding, after.Bindings[scene])
		}
	}
}

func TestAutoBindRebindsStaleSceneOnly(t *testing.T) {
	m := fixtureManager(t)
	autoBindWeightFixtures(t, m)
	autoBindDeliveredComponents(t, m)
	m.autoBindStartup(context.Background())
	before := m.BindingSnapshot()
	put(t, filepath.Join(m.root, "models", "qwen2.5-1.5b-instruct-q4_k_m.gguf"), "changed text weight identity")
	m.autoBindStartup(context.Background())
	after := m.BindingSnapshot()
	if after.Error != "" || after.Revision != before.Revision+3 {
		t.Fatalf("stale rebind revision: %+v -> %+v", before, after)
	}
	for _, scene := range []string{"highlight.score", "subtitle.rewrite", "dialect.rewrite"} {
		if after.Bindings[scene].Ref == before.Bindings[scene].Ref {
			t.Fatalf("stale %s binding not refreshed", scene)
		}
	}
	for _, scene := range []string{"highlight.transcribe", "highlight.vision", "image.face"} {
		if after.Bindings[scene].Ref != before.Bindings[scene].Ref {
			t.Fatalf("fresh scene %s rewritten", scene)
		}
	}
}

func TestAutoBindRebindsUpdatedComponentOnly(t *testing.T) {
	m := fixtureManager(t)
	autoBindWeightFixtures(t, m)
	autoBindDeliveredComponents(t, m)
	m.autoBindStartup(context.Background())
	before := m.BindingSnapshot()
	autoBindComponentFixtureBody(t, m, "whisper-stream", "4979e04-stream-v2-vulkan", []string{"whisper-asr", "whisper-vad"}, "updated same-version stream fixture")
	m.autoBindStartup(context.Background())
	after := m.BindingSnapshot()
	if after.Error != "" || after.Revision != before.Revision+1 {
		t.Fatalf("updated component rebind revision: %+v -> %+v", before, after)
	}
	if after.Bindings["highlight.transcribe"].Ref == before.Bindings["highlight.transcribe"].Ref || after.Bindings["highlight.transcribe"].Component.ManifestSHA256 == before.Bindings["highlight.transcribe"].Component.ManifestSHA256 {
		t.Fatal("updated stream component not rebound")
	}
	for _, scene := range []string{"highlight.score", "highlight.vision", "subtitle.rewrite", "image.face"} {
		if after.Bindings[scene].Ref != before.Bindings[scene].Ref {
			t.Fatalf("fresh scene %s rewritten", scene)
		}
	}
	m.autoBindStartup(context.Background())
	if stable := m.BindingSnapshot(); stable.Revision != after.Revision {
		t.Fatalf("refreshed binding not stable: %+v -> %+v", after, stable)
	}
}

func TestAutoBindSkipsWithoutAdmissionEvidence(t *testing.T) {
	for _, mode := range []string{"no-components", "incomplete-files"} {
		t.Run(mode, func(t *testing.T) {
			m := fixtureManager(t)
			autoBindWeightFixtures(t, m)
			if mode == "incomplete-files" {
				autoBindDeliveredComponents(t, m)
				entry := filepath.Join(components.ComponentDirectory(m.componentRoot, "whisper-stream", "4979e04-stream-v2-vulkan"), "bin", "runner.exe")
				if err := os.Remove(entry); err != nil {
					t.Fatal(err)
				}
				llama := filepath.Join(components.ComponentDirectory(m.componentRoot, "llama-runtime", "b12182-apexgod3-vulkan"), "bin", "runner.exe")
				if err := os.Remove(llama); err != nil {
					t.Fatal(err)
				}
				haar := filepath.Join(components.ComponentDirectory(m.componentRoot, "haar-consumer", "1"), "bin", "runner.exe")
				if err := os.Remove(haar); err != nil {
					t.Fatal(err)
				}
			}
			m.autoBindStartup(context.Background())
			view := m.BindingSnapshot()
			if view.Error != "" || view.Revision != 0 || len(view.Bindings) != 0 {
				t.Fatalf("bound without admission evidence: %+v", view)
			}
		})
	}
}

func TestAutoBindBatchWithoutVADSupportOmitsVAD(t *testing.T) {
	m := fixtureManager(t)
	autoBindWeightFixtures(t, m)
	autoBindComponentFixture(t, m, "whisper-batch", "4979e04-batch-v1", []string{"whisper-asr"})
	m.autoBindStartup(context.Background())
	view := m.BindingSnapshot()
	transcribe, ok := view.Bindings["highlight.transcribe"]
	if !ok || transcribe.Component.ID != "whisper-batch" || transcribe.Device != "cpu" {
		t.Fatalf("batch binding: %+v", view)
	}
	if len(transcribe.Files) != 1 || transcribe.Files[0].ModelID != "whisper-asr" {
		t.Fatalf("unsupported VAD attached: %+v", transcribe)
	}
}

func TestAutoBindVSRDeviceFromNativeVersion(t *testing.T) {
	for _, tc := range []struct{ version, device string }{
		{"vsr-1.4.0-native-v1", "cpu"},
		{"vsr-1.4.0-native-v1-cuda", "cuda"},
	} {
		t.Run(tc.device, func(t *testing.T) {
			m := fixtureManager(t)
			put(t, filepath.Join(m.root, "models", "sttn-auto.ts"), "native TorchScript weight")
			autoBindComponentFixture(t, m, "vsr-runner", tc.version, []string{"vsr-sttn-auto"})
			m.autoBindStartup(context.Background())
			view := m.BindingSnapshot()
			binding, ok := view.Bindings["subtitle.remove"]
			if !ok || binding.Component.ID != "vsr-runner" || binding.Component.Version != tc.version || binding.Component.Protocol != integration.SubtitleRemoveProtocol || binding.Device != tc.device || len(binding.Files) != 1 {
				t.Fatalf("VSR binding: %+v", view)
			}
		})
	}
}

func TestAutoBindAlternativeModelGroup(t *testing.T) {
	m := fixtureManager(t)
	for _, name := range []string{"f7e0c4bc-a.th", "d12395a8-a.th", "92cfc3b6-a.th", "04573f0d-a.th"} {
		put(t, filepath.Join(m.root, "models", name), "ft weight")
	}
	autoBindComponentFixture(t, m, "demucs-runner", "1", []string{"demucs", "demucs-ft"})
	m.autoBindStartup(context.Background())
	view := m.BindingSnapshot()
	separate, ok := view.Bindings["timbre.separate"]
	if !ok || separate.Component.ID != "demucs-runner" || len(separate.Files) != 4 {
		t.Fatalf("alternative group binding: %+v", view)
	}
	for _, file := range separate.Files {
		if file.ModelID != "demucs-ft" {
			t.Fatalf("wrong alternative selected: %+v", separate)
		}
	}
}

func TestAutoBindRevisionConflictFailsSafe(t *testing.T) {
	m := fixtureManager(t)
	autoBindWeightFixtures(t, m)
	autoBindDeliveredComponents(t, m)
	fired := false
	m.autoBindBeforePut = func() {
		if fired {
			return
		}
		fired = true
		// An external writer commits image.face while the transcribe request
		// is already built, advancing the store revision under autobind.
		evidence, err := m.components.Verify(context.Background(), "haar-consumer", "1")
		if err != nil {
			t.Error(err)
			return
		}
		m.mu.Lock()
		request := BindingSelection{
			ExpectedRevision: m.bindingStore.Snapshot().Revision,
			InventoryID:      m.current,
			Component:        integration.ExecutionComponentRef{ID: "haar-consumer", Version: "1", ManifestSHA256: evidence.ManifestSHA256, Protocol: autoBindProtocol("haar-consumer")},
			Device:           "cpu",
		}
		for _, state := range m.inventories[m.current].Models {
			if state.ID == "haar-frontal" || state.ID == "haar-profile" {
				for _, file := range state.files {
					request.Files = append(request.Files, BindingFileSelection{ModelID: state.ID, FileID: file.ID})
				}
			}
		}
		m.mu.Unlock()
		if _, err := m.PutBinding(context.Background(), "image.face", request); err != nil {
			t.Error(err)
		}
	}
	m.autoBindStartup(context.Background())
	view := m.BindingSnapshot()
	if view.Error != "" {
		t.Fatalf("conflict corrupted store: %+v", view)
	}
	if _, ok := view.Bindings["highlight.transcribe"]; ok {
		t.Fatal("conflicting write overwrote the external commit")
	}
	if view.Bindings["image.face"].Ref.Revision != 1 {
		t.Fatalf("external commit lost: %+v", view.Bindings["image.face"])
	}
	if _, ok := view.Bindings["highlight.score"]; !ok {
		t.Fatal("later scenes stopped after a safe conflict")
	}
	m.autoBindStartup(context.Background())
	recovered := m.BindingSnapshot()
	if _, ok := recovered.Bindings["highlight.transcribe"]; !ok || recovered.Error != "" {
		t.Fatalf("conflict not recoverable on next startup: %+v", recovered)
	}
}
