package highlight

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func localTestConfig() Config {
	config := DefaultConfig()
	config.Scoring.Model = "qwen2.5:3b"
	return config
}

func TestLocalConfigAllowsEmptyKeyWithoutSecretStore(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), nil)
	saved, set, err := manager.Save(ctx, localTestConfig(), "")
	if err != nil || set || saved.SecretRevision != "" || saved.Version != 1 {
		t.Fatalf("local empty-key save: %+v set=%v err=%v", saved, set, err)
	}
	loaded, set, err := manager.Load(ctx)
	if err != nil || set || loaded.Scoring.Provider != ProviderLocal {
		t.Fatalf("local empty-key load: %+v set=%v err=%v", loaded, set, err)
	}
	snapshot, err := manager.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := manager.ResolveSecret(ctx, snapshot)
	if err != nil || len(plaintext) != 0 {
		t.Fatalf("empty local secret: %q %v", plaintext, err)
	}
	if err := snapshot.Ref().Validate(); err != nil {
		t.Fatalf("empty local revision must be valid: %v", err)
	}
}

func TestLocalSecretRevisionIsImmutableAcrossLaterEdits(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	first, set, err := manager.Save(ctx, localTestConfig(), "sk-local-first")
	if err != nil || !set || first.SecretRevision == "" {
		t.Fatalf("first local save: %+v set=%v err=%v", first, set, err)
	}
	updated := localTestConfig()
	updated.Scoring.Model = "qwen2.5:7b"
	second, set, err := manager.Save(ctx, updated, "")
	if err != nil || !set || second.SecretRevision != first.SecretRevision {
		t.Fatalf("blank key changed local revision: %+v set=%v err=%v", second, set, err)
	}
	third, _, err := manager.Save(ctx, updated, "sk-local-replacement")
	if err != nil || third.SecretRevision == first.SecretRevision {
		t.Fatalf("replacement did not create revision: %+v err=%v", third, err)
	}
	plaintext, err := manager.ResolveSecret(ctx, first)
	if err != nil || string(plaintext) != "sk-local-first" {
		t.Fatalf("old snapshot secret changed: %q %v", plaintext, err)
	}
	clear(plaintext)
}

func TestPublicConfigHashExcludesSecretsAndMachinePaths(t *testing.T) {
	config := localTestConfig()
	config.Version = 4
	baseline := config.Ref().SHA256
	config.SecretRevision = "sr_private_revision"
	config.Local.TranscriptCacheDir = `C:\private\cache`
	config.Local.WhisperCLIPath = `C:\private\whisper.exe`
	config.Local.WhisperModelPath = `C:\private\model.bin`
	config.Local.VADModelPath = `C:\private\vad.bin`
	if got := config.Ref().SHA256; got != baseline {
		t.Fatalf("secret or local path changed public hash: %s != %s", got, baseline)
	}
	config.Scoring.Model = "qwen2.5:7b"
	if got := config.Ref().SHA256; got == baseline {
		t.Fatal("public model change did not change hash")
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"api_key", "sk-local", "SecretARN", "SecretVersionID"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("public config leaked %q: %s", forbidden, encoded)
		}
	}
}

func TestDefaultLocalDoesNotMigrateExplicitLegacyCloudConfig(t *testing.T) {
	ctx := context.Background()
	manager := NewConfigManager(t.TempDir(), NewMemorySecretStore())
	loaded, set, err := manager.Load(ctx)
	if err != nil || set || loaded.Version != 0 || loaded.ModelExecution != "local" || loaded.Scoring.Provider != ProviderLocal {
		t.Fatalf("missing config defaults: %+v set=%v err=%v", loaded, set, err)
	}
	if _, err := manager.Snapshot(ctx); err == nil {
		t.Fatal("unsaved local default produced a task snapshot")
	}

	legacy := legacyConfigDefaults()
	legacy.Version = 7
	legacy.Scoring.Model = "ep-existing-cloud"
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}
	delete(object, "model_execution")
	delete(object, "score_route")
	raw, err = json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, err = manager.Load(ctx)
	if err != nil || loaded.Scoring.Provider != ProviderVolcano || !loaded.Scoring.VisionEnabled || loaded.ModelExecution != "cloud" || loaded.ScoreRoute != "direct" {
		t.Fatalf("legacy cloud selection was migrated: %+v err=%v", loaded, err)
	}
	if _, err := manager.Snapshot(ctx); err == nil {
		t.Fatal("legacy visual config was accepted for a new task")
	}
	if _, _, err := manager.Save(ctx, loaded, "sk-cloud"); err == nil {
		t.Fatal("legacy config was silently saved as a new task")
	}
	// 云端音频文本档只以历史档案形式存在:直接落盘构造,保存入口已收敛本地。
	explicit := validTestConfig()
	explicit.Version = 8
	explicit.Scoring.Model = "ep-existing-cloud"
	raw, err = json.Marshal(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	saved, _, err := manager.Load(ctx)
	if err != nil || saved.ModelExecution != "cloud" || saved.ScoreRoute != "direct" || saved.Scoring.VisionEnabled {
		t.Fatalf("explicit cloud audio-text archive: %+v err=%v", saved, err)
	}
}

func TestProviderSwitchDoesNotReuseSecretAcrossDestinations(t *testing.T) {
	ctx := context.Background()
	secrets := NewMemorySecretStore()
	manager := NewConfigManager(t.TempDir(), secrets)
	// 云端档由历史落盘构造:保存入口不再接受云端 Provider。
	cloud := validTestConfig()
	cloud.Version = 1
	cloud.SecretRevision = "rev-cloud-destination"
	if err := secrets.Put(ctx, cloud.SecretRevision, []byte("sk-cloud-destination")); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cloud)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manager.Path(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	local, set, err := manager.Save(ctx, localTestConfig(), "")
	if err != nil || set || local.SecretRevision != "" {
		t.Fatalf("cloud secret reused for loopback: %+v set=%v err=%v", local, set, err)
	}
}

func TestWhisperPathsMustBeComplete(t *testing.T) {
	config := localTestConfig()
	config.Local.WhisperCLIPath = `W:\tools\whisper-cli.exe`
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "须同时填写") {
		t.Fatalf("单独 CLI 路径未被拒绝: %v", err)
	}
	config.Local.WhisperModelPath = `W:\models\ggml-small.bin`
	if err := config.Validate(); err != nil {
		t.Fatalf("完整 Whisper 路径不应被拒绝: %v", err)
	}
	config.Local.WhisperCLIPath = ""
	config.Local.WhisperModelPath = ""
	config.Local.VADModelPath = `W:\models\ggml-silero.bin`
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "配置 VAD 前") {
		t.Fatalf("无 Whisper 的 VAD 路径未被拒绝: %v", err)
	}
}
