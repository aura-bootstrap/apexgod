package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// 已整域删除的 scoring/local_vision/whisper 路径子域只存在于只读 legacy wire。
// 升级前落盘的 config.json 仍带这些键,解码必须裁剪后接受,而不是整份回退出厂
// 默认并每秒备份一次原文件。
func TestDecodeLocalDropsDeletedHighlightModelSubdomains(t *testing.T) {
	cfg := Default()
	cfg.HighlightModel = &HighlightConfig{
		Version: 7,
		Local:   HighlightLocalCfg{SubtitleEnabled: true, SceneThreshold: 0.4},
	}
	raw, err := MarshalLocal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	injected := injectLegacyHighlightModelKeys(t, raw)

	got, err := DecodeLocal(injected)
	if err != nil {
		t.Fatalf("旧投影应裁剪后解码成功: %v", err)
	}
	if !reflect.DeepEqual(got.HighlightModel, cfg.HighlightModel) {
		t.Fatalf("裁剪不得改变存活字段:\nwant=%+v\ngot=%+v", cfg.HighlightModel, got.HighlightModel)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, injected, 0o644); err != nil {
		t.Fatal(err)
	}
	_, rep, err := LoadWithReport(path)
	if err != nil {
		t.Fatalf("LoadWithReport 不应报不可恢复: %v", err)
	}
	if rep.BackupPath != "" {
		t.Fatalf("旧投影不应触发备份回退: %s", rep.BackupPath)
	}
}

func injectLegacyHighlightModelKeys(t *testing.T, raw []byte) []byte {
	t.Helper()
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	var highlight map[string]json.RawMessage
	if err := json.Unmarshal(object["highlight"], &highlight); err != nil {
		t.Fatal(err)
	}
	var model map[string]json.RawMessage
	if err := json.Unmarshal(highlight["model"], &model); err != nil {
		t.Fatal(err)
	}
	model["scoring"] = json.RawMessage(`{"provider":"openai","base_url":"http://127.0.0.1:9/v1","model":"gpt","timeout_sec":120,"vision_enabled":true}`)
	model["local_vision"] = json.RawMessage(`{"enabled":true,"base_url":"http://127.0.0.1:9/v1","model":"v","timeout_sec":60,"secret_revision":"r1"}`)
	var local map[string]json.RawMessage
	if err := json.Unmarshal(model["local"], &local); err != nil {
		t.Fatal(err)
	}
	local["transcript_cache_dir"] = json.RawMessage(`"W:\\old\\cache"`)
	local["whisper_cli_path"] = json.RawMessage(`"W:\\old\\whisper.exe"`)
	local["whisper_model_path"] = json.RawMessage(`"W:\\old\\ggml.bin"`)
	local["vad_model_path"] = json.RawMessage(`"W:\\old\\vad.bin"`)
	local["whisper_threads"] = json.RawMessage(`8`)
	model["local"], _ = json.Marshal(local)
	highlight["model"], _ = json.Marshal(model)
	object["highlight"], _ = json.Marshal(highlight)
	out, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return out
}