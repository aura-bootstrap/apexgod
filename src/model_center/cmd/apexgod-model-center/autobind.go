package main

import (
	"context"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/aura-bootstrap/apexgod_model_center/internal/components"
	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
	"github.com/aura-bootstrap/apexgod_model_center/internal/upstream/highlight/domain"
)

// autoBindStartup binds missing or stale execution scenes to delivered
// components once at startup. Fresh bindings are never overwritten; every
// failure is logged and skipped so startup is never blocked.
func (m *Manager) autoBindStartup(ctx context.Context) {
	m.mu.Lock()
	revision := m.registrySnap.Revision
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return
	}
	operation, err := m.StartScan(ctx, revision)
	if err != nil {
		log.Printf("自动绑定跳过: 启动扫描失败: %v", err)
		return
	}
	for {
		if err := ctx.Err(); err != nil {
			return
		}
		done, err := m.Operation(operation.ID)
		if err != nil {
			log.Printf("自动绑定跳过: 扫描操作丢失: %v", err)
			return
		}
		if done.Status == "completed" {
			break
		}
		if done.Status != "running" && done.Status != "cancelling" {
			log.Printf("自动绑定跳过: 启动扫描终态 %s", done.Status)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	for _, scene := range integration.RuntimeScenes() {
		if err := ctx.Err(); err != nil {
			return
		}
		if err := m.autoBindScene(ctx, scene.ID); err != nil {
			log.Printf("自动绑定 %s 跳过: %v", scene.ID, err)
		}
	}
}

func (m *Manager) bindingFreshLocked(scene string, observed []components.Evidence) bool {
	snapshot := m.bindingStore.Snapshot()
	binding, ok := snapshot.Bindings[scene]
	if !ok || snapshot.Error != "" || !m.bindingCurrentLocked(binding) {
		return false
	}
	state, _ := componentCapability(binding, observed)
	return state == integration.CapabilityAvailable
}

func (m *Manager) autoBindScene(ctx context.Context, scene string) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	inventory := m.inventories[m.current]
	stale := inventory == nil || inventory.Stale
	m.mu.Unlock()
	if stale {
		return nil
	}
	// Components() takes componentMu before mu; it must run outside mu.
	observed := m.Components()
	m.mu.Lock()
	if m.closed || m.bindingFreshLocked(scene, observed) {
		m.mu.Unlock()
		return nil
	}
	snapshot := m.bindingStore.Snapshot()
	binding, bound := snapshot.Bindings[scene]
	bindingCurrent := bound && snapshot.Error == "" && m.bindingCurrentLocked(binding)
	m.mu.Unlock()
	if bindingCurrent {
		for i, evidence := range observed {
			if evidence.ComponentID != binding.Component.ID || evidence.Version != binding.Component.Version {
				continue
			}
			verified, err := m.components.Verify(ctx, binding.Component.ID, binding.Component.Version)
			if err != nil {
				return err
			}
			observed[i] = verified
			break
		}
	}
	m.mu.Lock()
	if m.closed || m.bindingFreshLocked(scene, observed) {
		m.mu.Unlock()
		return nil
	}
	inventory = m.inventories[m.current]
	if inventory == nil || inventory.Stale {
		m.mu.Unlock()
		return nil
	}
	component, ok := autoBindComponent(scene, observed)
	if !ok {
		m.mu.Unlock()
		return nil
	}
	files := m.autoBindFilesLocked(inventory, scene, component)
	m.mu.Unlock()
	if len(files) == 0 {
		return nil
	}
	evidence, err := m.components.Verify(ctx, component.ID, component.Version)
	if err != nil || evidence.Manifest == nil || evidence.Integrity != "matched" || evidence.FilesState != "complete" || evidence.Platform != "matched" || evidence.StartupTest != "passed" || !contains(evidence.Manifest.Protocols, component.Protocol) {
		return err
	}
	component.ManifestSHA256 = evidence.ManifestSHA256
	m.mu.Lock()
	if m.closed || m.bindingFreshLocked(scene, observed) {
		m.mu.Unlock()
		return nil
	}
	request := BindingSelection{
		ExpectedRevision: m.bindingStore.Snapshot().Revision,
		InventoryID:      m.current,
		Files:            files,
		Component:        component,
		Device:           "cpu",
	}
	if component.ID == "vsr-runner" {
		if strings.Contains(component.Version, "cuda") {
			request.Device = "cuda"
		}
	} else if strings.Contains(component.Version, "vulkan") {
		request.Device = "vulkan"
	}
	// dialect-hook:core-autobind-gpu-device
	if dialectGPUScenes[scene] {
		request.Device = "cuda"
	}
	// dialect-hook:end:core-autobind-gpu-device
	m.mu.Unlock()
	if m.autoBindBeforePut != nil {
		m.autoBindBeforePut()
	}
	_, err = m.PutBinding(ctx, scene, request)
	return err
}

func autoBindProtocol(id string) string {
	return autoBindSceneProtocol("", id)
}

func autoBindSceneProtocol(scene, id string) string {
	if scene == "subtitle.rewrite" && id == "llama-runtime" {
		return domain.CenterSubtitleRewriteProtocol
	}
	if scene == "subtitle.remove" && id == "vsr-runner" {
		return integration.SubtitleRemoveProtocol
	}
	// dialect-hook:core-autobind-protocol
	if p, ok := dialectSceneProtocols[scene]; ok {
		return p
	}
	// dialect-hook:end:core-autobind-protocol
	switch id {
	case "whisper-batch":
		return domain.CenterWhisperBatchProtocol
	case "whisper-stream":
		return domain.CenterWhisperStreamProtocol
	case "llama-runtime":
		return domain.CenterLlamaProtocol
	case "demucs-runner":
		return integration.DemucsCLIProtocol
	case "seedvc-runner":
		return integration.SeedVCCLIProtocol
	case "haar-consumer":
		return "haar/v1"
	default:
		return ""
	}
}

// autoBindComponent selects from already-observed evidence. Candidates must
// carry delivery and startup evidence; the full hash verification happens
// later outside the manager lock.
func autoBindComponent(scene string, observed []components.Evidence) (integration.ExecutionComponentRef, bool) {
	definition, ok := integration.RuntimeScene(scene)
	if !ok {
		return integration.ExecutionComponentRef{}, false
	}
	var candidates []components.Evidence
	for _, evidence := range observed {
		if !contains(definition.Components, evidence.ComponentID) || evidence.Manifest == nil ||
			evidence.FilesState != "complete" || evidence.Platform != "matched" || evidence.StartupTest != "passed" {
			continue
		}
		protocol := autoBindSceneProtocol(scene, evidence.ComponentID)
		if protocol == "" || !contains(evidence.Manifest.Protocols, protocol) {
			continue
		}
		candidates = append(candidates, evidence)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if scene == "highlight.transcribe" && a.ComponentID != b.ComponentID {
			return a.ComponentID == "whisper-stream"
		}
		av, bv := strings.Contains(a.Version, "vulkan"), strings.Contains(b.Version, "vulkan")
		if av != bv {
			return av
		}
		return a.Version < b.Version
	})
	if len(candidates) == 0 {
		return integration.ExecutionComponentRef{}, false
	}
	best := candidates[0]
	return integration.ExecutionComponentRef{ID: best.ComponentID, Version: best.Version, Protocol: autoBindSceneProtocol(scene, best.ComponentID)}, true
}

var autoBindPreferred = map[string]string{
	"whisper-asr":  "ggml-large-v3-turbo.bin",
	"local-text":   "qwen2.5-1.5b-instruct-q4_k_m.gguf",
	"local-vision": "SmolVLM-500M-Instruct-Q8_0.gguf",
}

// autoBindFilesLocked requires mu. Selection only reads inventory metadata;
// PutBinding revalidates every file identity before persisting.
func (m *Manager) autoBindFilesLocked(inventory *Inventory, scene string, component integration.ExecutionComponentRef) []BindingFileSelection {
	definition, ok := integration.RuntimeScene(scene)
	if !ok {
		return nil
	}
	states := map[string]*ModelState{}
	for i := range inventory.Models {
		states[inventory.Models[i].ID] = &inventory.Models[i]
	}
	var out []BindingFileSelection
	appendModel := func(id string) bool {
		files := autoBindModelFiles(states[id], autoBindPreferred[id])
		if len(files) == 0 {
			return false
		}
		out = append(out, files...)
		return true
	}
	if len(definition.AlternativeModels) > 0 {
		matched := false
		for _, alternative := range definition.AlternativeModels {
			var group []BindingFileSelection
			complete := true
			for _, id := range alternative {
				files := autoBindModelFiles(states[id], autoBindPreferred[id])
				if len(files) == 0 {
					complete = false
					break
				}
				group = append(group, files...)
			}
			if complete {
				out, matched = group, true
				break
			}
		}
		if !matched {
			return nil
		}
	} else {
		for _, id := range definition.RequiredModels {
			if !appendModel(id) {
				return nil
			}
		}
	}
	if scene == "highlight.transcribe" && integration.WhisperVADSupported(component) {
		if files := autoBindModelFiles(states["whisper-vad"], ""); len(files) > 0 {
			out = append(out, files...)
		}
	}
	if scene == "subtitle.remove" {
		for _, id := range definition.OptionalModels {
			if files := autoBindModelFiles(states[id], ""); len(files) > 0 {
				out = append(out, files...)
			}
		}
	}
	return out
}

func autoBindModelFiles(state *ModelState, preferred string) []BindingFileSelection {
	if state == nil {
		return nil
	}
	alternatives := [][]string{}
	if len(state.Components) > 0 {
		alternatives = append(alternatives, state.Components)
	}
	alternatives = append(alternatives, state.ComponentAlternatives...)
	if repo, parts := demucsHFComponents(state.Model); repo != "" {
		alternatives = append(alternatives, parts)
	}
	if preferred != "" {
		sort.SliceStable(alternatives, func(i, j int) bool {
			return contains(alternatives[i], preferred) && !contains(alternatives[j], preferred)
		})
	}
	groups := map[string][]*ModelFile{}
	for _, file := range state.files {
		if file.Evidence != "recognized_by_rule" || file.size <= 0 || file.Identity == "" {
			continue
		}
		groups[file.Group] = append(groups[file.Group], file)
	}
	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, patterns := range alternatives {
			if files := autoBindMatchAlternative(groups[name], patterns, state.Model, name); len(files) > 0 {
				out := make([]BindingFileSelection, 0, len(files))
				for _, file := range files {
					out = append(out, BindingFileSelection{ModelID: state.ID, FileID: file.ID})
				}
				return out
			}
		}
	}
	return nil
}

func autoBindMatchAlternative(files []*ModelFile, patterns []string, model Model, group string) []*ModelFile {
	if len(patterns) == 0 {
		return nil
	}
	used := map[int]bool{}
	var out []*ModelFile
	for _, pattern := range patterns {
		matched := false
		for i, file := range files {
			if modelComponentMatch(model, group, file.Path, pattern) && !used[i] {
				used[i], matched = true, true
				out = append(out, file)
				break
			}
		}
		if !matched {
			return nil
		}
	}
	return out
}
