package userapp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/store"
)

// legacyHighlightSnapshot 复刻删除前的执行档字节:whisper 路径、scoring 与
// local_vision 子域都还在。稳定拒绝码必须来自身份探测,而不是严格解码的
// json unknown field —— 后者对用户不可读。
func legacyHighlightSnapshot(t *testing.T, chain, identity, route string) string {
	t.Helper()
	execution := map[string]any{
		"local": map[string]any{
			"subtitle_enabled": true, "scene_threshold": 0.3,
			"whisper_cli_path": "C:/whisper/main.exe", "whisper_model_path": "C:/models/ggml-large.bin",
			"vad_model_path": "C:/models/silero_vad.onnx", "whisper_threads": 4,
			"transcript_cache_dir": "C:/cache/transcripts",
		},
		"scoring":      map[string]any{"provider": "local", "base_url": "http://127.0.0.1:8080/v1", "model": "qwen2.5"},
		"local_vision": map[string]any{"enabled": true, "provider": "volcano"},
	}
	if identity != "" {
		execution["model_execution"] = identity
	}
	if route != "" {
		execution["score_route"] = route
	}
	if chain != "" {
		execution["analysis_chain"] = chain
		execution["audio_feature_schema"] = "audio_features_v1"
		execution["prompt_version"] = "audio_text_prompt_v1"
	}
	raw, err := json.Marshal(execution)
	if err != nil {
		t.Fatal(err)
	}
	base, err := config.MarshalTaskSnapshot(config.DefaultLocal(), store.TaskModeHighlight, 2)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(base, &object); err != nil {
		t.Fatal(err)
	}
	object["highlight_execution"] = raw
	snapshot, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return string(snapshot)
}

func TestUserLegacyHighlightSnapshotFailsClosedWithoutRewriting(t *testing.T) {
	for _, tc := range []struct{ name, chain, execution, route string }{
		{"legacy visual", "", "local", "loopback"},
		{"local audio text", "audio_text_v1", "local", "loopback"},
		{"cloud highlight api", "audio_text_v1", "cloud", "highlight_api"},
		{"cloud direct", "audio_text_v1", "cloud", "direct"},
		{"missing identity", "audio_text_v1", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := legacyHighlightSnapshot(t, tc.chain, tc.execution, tc.route)
			var object map[string]json.RawMessage
			if err := json.Unmarshal([]byte(params), &object); err != nil {
				t.Fatal(err)
			}
			if _, err := config.DecodeHighlightExecution(object["highlight_execution"]); err == nil {
				t.Fatal("历史执行档不应再通过严格解码")
			}
			err := validateHighlightTaskStart(params)
			if !errors.Is(err, ErrHighlightLegacySnapshotUnsupported) {
				t.Fatalf("got %v; want highlight_legacy_snapshot_unsupported", err)
			}
			if !strings.Contains(err.Error(), highlightLegacySnapshotMessage) {
				t.Fatalf("拒绝提示不可读: %v", err)
			}

			s := newHighlightTaskTestServer(t)
			id, err := s.taskDB.CreateTask(&store.Task{
				Name: "legacy", Mode: store.TaskModeHighlight, Target: 2,
				ParamsJSON: params, WorkDir: t.TempDir(),
			})
			if err != nil {
				t.Fatal(err)
			}
			tk, err := s.taskDB.GetTask(id)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.startTaskRun(tk); !errors.Is(err, ErrHighlightLegacySnapshotUnsupported) {
				t.Fatalf("启动闸门未拒绝历史档: %v", err)
			}
			stored, err := s.taskDB.GetTask(id)
			if err != nil {
				t.Fatal(err)
			}
			if stored.ParamsJSON != params {
				t.Fatal("旧快照字节被改写:拒绝路径必须保持原始证据可查")
			}
		})
	}
}

func TestUserCenterHighlightSnapshotPassesStartGate(t *testing.T) {
	frozen := centerResumeSnapshot(t, domain.AnalysisChainAudioTextV1)
	local := config.DefaultLocal()
	base, err := config.MarshalTaskSnapshot(local, store.TaskModeHighlight, 2)
	if err != nil {
		t.Fatal(err)
	}
	params, err := config.WithCenterHighlightExecution(string(base), frozen)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateHighlightTaskStart(params); err != nil {
		t.Fatalf("中心 schema2 快照被启动闸门拒绝: %v", err)
	}
	// 互斥关系不变:两把执行键同时存在一律拒绝,不做隐式升级。
	mixed := strings.Replace(params, `"highlight_center_execution":`, `"highlight_execution":{}, "highlight_center_execution":`, 1)
	if _, err := config.CenterHighlightExecutionFromTask(mixed); !errors.Is(err, domain.ErrCenterExecutionInvalid) {
		t.Fatalf("混键快照应拒绝: %v", err)
	}
	if _, err := config.HighlightExecutionFromTask(params); !errors.Is(err, domain.ErrCenterExecutionInvalid) {
		t.Fatalf("旧读取入口不得接受中心键: %v", err)
	}
}
