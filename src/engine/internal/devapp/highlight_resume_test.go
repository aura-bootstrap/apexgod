package devapp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/store"
)

// legacyDevHighlightArchive 复刻删除前的开发版执行档字节:whisper 路径、scoring
// 与 local_vision 子域都还在。稳定拒绝码必须来自身份探测,而不是严格解码报错。
func legacyDevHighlightArchive(t *testing.T, chain, identity, route string) json.RawMessage {
	t.Helper()
	archive := map[string]any{
		"version": 3,
		"local": map[string]any{
			"subtitle_enabled": true, "scene_threshold": 0.3,
			"whisper_cli_path": "C:/whisper/main.exe", "whisper_model_path": "C:/models/ggml-large.bin",
			"vad_model_path": "C:/models/silero_vad.onnx", "whisper_threads": 4,
			"transcript_cache_dir": "C:/cache/transcripts",
		},
		"scoring":         map[string]any{"provider": "local", "base_url": "http://127.0.0.1:8080/v1", "model": "qwen2.5"},
		"local_vision":    map[string]any{"enabled": true, "provider": "volcano"},
		"secret_revision": "",
	}
	if identity != "" {
		archive["model_execution"] = identity
	}
	if route != "" {
		archive["score_route"] = route
	}
	if chain != "" {
		archive["analysis_chain"] = chain
		archive["audio_feature_schema"] = "audio_features_v1"
		archive["prompt_version"] = "audio_text_prompt_v1"
	}
	raw, err := json.Marshal(archive)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func legacyDevHighlightParams(t *testing.T, chain, identity, route string) string {
	t.Helper()
	base, err := config.MarshalLocal(config.DefaultLocal())
	if err != nil {
		t.Fatal(err)
	}
	params, err := config.WithHighlightExecution(base, legacyDevHighlightArchive(t, chain, identity, route))
	if err != nil {
		t.Fatal(err)
	}
	params, err = config.WithTaskMode(params, "highlight")
	if err != nil {
		t.Fatal(err)
	}
	return string(params)
}

func TestDevLegacyHighlightSnapshotFailsClosedWithoutRewriting(t *testing.T) {
	for _, tc := range []struct{ name, chain, identity, route string }{
		{"legacy visual", "", "local", "loopback"},
		{"local audio text", "audio_text_v1", "local", "loopback"},
		{"cloud direct", "audio_text_v1", "cloud", "direct"},
		{"cloud highlight api", "audio_text_v1", "cloud", "highlight_api"},
		{"missing identity", "audio_text_v1", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := legacyDevHighlightArchive(t, tc.chain, tc.identity, tc.route)
			before := string(archive)
			s := &server{}
			err := s.validateHighlightTaskStart(&config.Config{Highlight: archive})
			if !errors.Is(err, ErrHighlightLegacySnapshotUnsupported) {
				t.Fatalf("got %v; want highlight_legacy_snapshot_unsupported", err)
			}
			if !strings.Contains(err.Error(), highlightLegacySnapshotMessage) {
				t.Fatalf("拒绝提示不可读: %v", err)
			}
			if string(archive) != before {
				t.Fatal("身份探测改写了执行档字节")
			}
			if s.highlightConfig != nil || s.highlightSecrets != nil {
				t.Fatal("拒绝路径触碰了秘密管理器")
			}

			params := legacyDevHighlightParams(t, tc.chain, tc.identity, tc.route)
			srv := newHighlightTestServer(t)
			id, err := srv.taskDB.CreateTask(&store.Task{
				Name: "legacy", Mode: store.TaskModeHighlight, Target: 2,
				ParamsJSON: params, WorkDir: t.TempDir(),
			})
			if err != nil {
				t.Fatal(err)
			}
			tk, err := srv.taskDB.GetTask(id)
			if err != nil {
				t.Fatal(err)
			}
			if err := srv.startTaskRun(tk); !errors.Is(err, ErrHighlightLegacySnapshotUnsupported) {
				t.Fatalf("启动闸门未拒绝历史档: %v", err)
			}
			stored, err := srv.taskDB.GetTask(id)
			if err != nil {
				t.Fatal(err)
			}
			if stored.ParamsJSON != params {
				t.Fatal("旧快照字节被改写:拒绝路径必须保持原始证据可查")
			}
		})
	}
}
