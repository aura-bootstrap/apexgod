package cardkey

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestDecodeDevelopmentKey(t *testing.T) {
	if key, err := decodeDevelopmentKey(testDevelopmentKey); err != nil || len(key) != 32 {
		t.Fatalf("base64(32) want 32 bytes nil err, got len=%d err=%v", len(key), err)
	}
	raw := strings.Repeat("k", 32)
	if key, err := decodeDevelopmentKey(raw); err != nil || string(key) != raw {
		t.Fatalf("raw 32 want verbatim, got %q err=%v", string(key), err)
	}
	if key, err := decodeDevelopmentKey(""); err != nil || key != nil {
		t.Fatalf("empty want (nil,nil) got key=%v err=%v", key, err)
	}
	if _, err := decodeDevelopmentKey("short"); err == nil {
		t.Fatal("short key must be rejected")
	}
}

func TestLocalV3GuardFetchV3ReadsLocalConfig(t *testing.T) {
	dir := t.TempDir()
	want := sampleLocalGenerationConfig()
	if err := SaveLocalGenerationConfig(dir, want); err != nil {
		t.Fatalf("save: %v", err)
	}
	guard, err := NewLocalV3Guard(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("new guard: %v", err)
	}
	config, ref, err := guard.FetchV3(context.Background(), "3.4.0")
	if err != nil {
		t.Fatalf("FetchV3: %v", err)
	}
	if config == nil || config.ContractVersion != V3ContractVersion {
		t.Fatalf("config not projected: %+v", config)
	}
	if len(config.Resolutions) != len(want.Resolutions) {
		t.Fatalf("resolutions mismatch: %v", config.Resolutions)
	}
	if ref == nil || ref.Track != V3ConfigTrack || ref.ContractVersion != V3ContractVersion {
		t.Fatalf("ref malformed: %+v", ref)
	}
	if ref.ParamVersion != want.Version {
		t.Fatalf("ref param_version=%d want local version %d", ref.ParamVersion, want.Version)
	}
}

func TestLocalV3GuardFetchV3MissingFileUsesDefault(t *testing.T) {
	dir := t.TempDir()
	guard, err := NewLocalV3Guard(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("new guard: %v", err)
	}
	config, ref, err := guard.FetchV3(context.Background(), "3.4.0")
	if err != nil {
		t.Fatalf("FetchV3 on empty dir: %v", err)
	}
	if config == nil || ref == nil || ref.ParamVersion != 1 {
		t.Fatalf("default config want param_version 1, got config=%v ref=%+v", config != nil, ref)
	}
}

func TestLocalV3GuardGenerationEnvelopeSignsLocally(t *testing.T) {
	dir := t.TempDir()
	identity, err := LoadOrCreateDeviceIdentity(dir)
	if err != nil {
		t.Fatalf("device identity: %v", err)
	}
	guard, err := NewLocalV3Guard(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("new guard: %v", err)
	}
	ref := &V3ConfigRef{Track: V3ConfigTrack, ParamVersion: 3, ContractVersion: V3ContractVersion}
	// 无远端服务器在跑:信封须纯本地 HMAC 签出(离线可签)。
	raw, err := guard.GenerationEnvelope(context.Background(), "3.4.0", ref)
	if err != nil {
		t.Fatalf("GenerationEnvelope: %v", err)
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("envelope not valid JSON: %v", err)
	}
	if env.Action != "development-v3" {
		t.Fatalf("action=%q want development-v3", env.Action)
	}
	if env.Auth.DevelopmentID != identity.DeviceID {
		t.Fatalf("development_id=%q want %q", env.Auth.DevelopmentID, identity.DeviceID)
	}
	if env.Auth.DevelopmentSignature == "" || env.Auth.Nonce == "" || env.Auth.TS <= 0 {
		t.Fatalf("signature/nonce/ts must be populated: %+v", env.Auth)
	}
	if len(env.TaskInfo) == 0 {
		t.Fatal("task_info must be embedded in envelope")
	}
}

func TestLocalV3GuardEnvelopeRequiresCredential(t *testing.T) {
	dir := t.TempDir()
	guard, err := NewLocalV3Guard(dir, "")
	if err != nil {
		t.Fatalf("new guard without key: %v", err)
	}
	if guard.HasCredential() {
		t.Fatal("guard without key must report no credential")
	}
	ref := &V3ConfigRef{Track: V3ConfigTrack, ParamVersion: 1, ContractVersion: V3ContractVersion}
	_, err = guard.GenerationEnvelope(context.Background(), "3.4.0", ref)
	if err == nil || !strings.Contains(err.Error(), "开发生成凭证未配置") {
		t.Fatalf("envelope without key want credential error got %v", err)
	}
	// 只读生成参数不需要凭证:FetchV3 仍应成功。
	if _, _, err := guard.FetchV3(context.Background(), "3.4.0"); err != nil {
		t.Fatalf("FetchV3 without key should still succeed: %v", err)
	}
}

func TestLocalV3GuardEnvelopeRejectsBadRef(t *testing.T) {
	dir := t.TempDir()
	guard, err := NewLocalV3Guard(dir, testDevelopmentKey)
	if err != nil {
		t.Fatalf("new guard: %v", err)
	}
	if _, err := guard.GenerationEnvelope(context.Background(), "3.4.0", nil); !errors.Is(err, ErrV3Config) {
		t.Fatalf("nil ref want ErrV3Config got %v", err)
	}
	bad := &V3ConfigRef{Track: "v2", ParamVersion: 1, ContractVersion: V3ContractVersion}
	if _, err := guard.GenerationEnvelope(context.Background(), "3.4.0", bad); !errors.Is(err, ErrV3Config) {
		t.Fatalf("wrong-track ref want ErrV3Config got %v", err)
	}
}
