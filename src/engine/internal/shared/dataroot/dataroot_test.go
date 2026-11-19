package dataroot

import (
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/channel"
)

func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
}

func TestConfigRootDefault(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv(DataDirEnv, "")
	root, err := ConfigRoot(channel.User)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".fengshen", "slicer", "user")
	if root != want {
		t.Fatalf("root=%q want=%q", root, want)
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		t.Fatalf("目录未创建: %v", err)
	}
}

func TestConfigRootEnvOverride(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	override := filepath.Join(t.TempDir(), "sandbox")
	t.Setenv(DataDirEnv, override)
	root, err := ConfigRoot(channel.Dev)
	if err != nil {
		t.Fatal(err)
	}
	if root != override {
		t.Fatalf("env 未生效: root=%q want=%q", root, override)
	}
}

func TestConfigRootChannelsIsolated(t *testing.T) {
	setHome(t, t.TempDir())
	t.Setenv(DataDirEnv, "")
	u, _ := ConfigRoot(channel.User)
	d, _ := ConfigRoot(channel.Dev)
	a, _ := ConfigRoot(channel.Admin)
	if u == d || d == a || u == a {
		t.Fatalf("三端根未隔离: %q %q %q", u, d, a)
	}
}

func TestLogsRoot(t *testing.T) {
	setHome(t, t.TempDir())
	t.Setenv(DataDirEnv, "")
	root, _ := ConfigRoot(channel.User)
	logs, err := LogsRoot(channel.User)
	if err != nil {
		t.Fatal(err)
	}
	if logs != filepath.Join(root, "logs") {
		t.Fatalf("logs=%q want=%q", logs, filepath.Join(root, "logs"))
	}
	if st, err := os.Stat(logs); err != nil || !st.IsDir() {
		t.Fatalf("logs 目录未创建: %v", err)
	}
}

func TestMoveIfAbsentSrcMissing(t *testing.T) {
	dir := t.TempDir()
	if err := MoveIfAbsent(filepath.Join(dir, "nope"), filepath.Join(dir, "dst")); err != nil {
		t.Fatal(err)
	}
}

func TestMoveIfAbsentRename(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.json")
	dst := filepath.Join(dir, "sub", "dst.json")
	os.WriteFile(src, []byte("hello"), 0o600)
	if err := MoveIfAbsent(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("源未删除")
	}
	raw, _ := os.ReadFile(dst)
	if string(raw) != "hello" {
		t.Fatalf("内容丢失: %q", raw)
	}
}

func TestMoveIfAbsentDstExistsRemovesSrc(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.json")
	dst := filepath.Join(dir, "dst.json")
	os.WriteFile(src, []byte("old"), 0o600)
	os.WriteFile(dst, []byte("new"), 0o600)
	if err := MoveIfAbsent(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("源未删除")
	}
	raw, _ := os.ReadFile(dst)
	if string(raw) != "new" {
		t.Fatalf("目标被覆盖: %q", raw)
	}
}

func TestMoveIfAbsentDir(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "secrets")
	os.MkdirAll(filepath.Join(src, "nested"), 0o700)
	os.WriteFile(filepath.Join(src, "a.bin"), []byte("a"), 0o600)
	os.WriteFile(filepath.Join(src, "nested", "b.bin"), []byte("b"), 0o600)
	dst := filepath.Join(dir, "out", "secrets")
	if err := MoveIfAbsent(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("源目录未删除")
	}
	if raw, _ := os.ReadFile(filepath.Join(dst, "nested", "b.bin")); string(raw) != "b" {
		t.Fatalf("嵌套文件丢失: %q", raw)
	}
}

func writeV2CredentialPair(t *testing.T, dir, key, identity string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cardkey.json"), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "device_identity.json"), []byte(identity), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != want {
		t.Fatalf("%s=%q want %q", path, raw, want)
	}
}

func TestMigrateV2UserCredentialsCopiesPairAndPreservesSource(t *testing.T) {
	root := filepath.Join(t.TempDir(), "user")
	legacy := t.TempDir()
	writeV2CredentialPair(t, legacy, "v2-key", "v2-identity")

	if err := migrateV2UserCredentials(root, legacy); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, filepath.Join(root, "cardkey.json"), "v2-key")
	assertFileContent(t, filepath.Join(root, "device_identity.json"), "v2-identity")
	assertFileContent(t, filepath.Join(legacy, "cardkey.json"), "v2-key")
	assertFileContent(t, filepath.Join(legacy, "device_identity.json"), "v2-identity")

	writeV2CredentialPair(t, legacy, "changed-key", "changed-identity")
	if err := migrateV2UserCredentials(root, legacy); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, filepath.Join(root, "cardkey.json"), "v2-key")
	assertFileContent(t, filepath.Join(root, "device_identity.json"), "v2-identity")
}

func TestMigrateV2UserCredentialsPreservesCurrentKey(t *testing.T) {
	root := t.TempDir()
	legacy := t.TempDir()
	writeV2CredentialPair(t, root, "current-key", "current-identity")
	writeV2CredentialPair(t, legacy, "v2-key", "v2-identity")

	if err := migrateV2UserCredentials(root, legacy); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, filepath.Join(root, "cardkey.json"), "current-key")
	assertFileContent(t, filepath.Join(root, "device_identity.json"), "current-identity")
	if _, err := os.Stat(filepath.Join(root, "device_identity.json.v2-migration-backup")); !os.IsNotExist(err) {
		t.Fatal("当前授权存在时不得生成迁移备份")
	}
}

func TestMigrateV2UserCredentialsRequiresCompletePair(t *testing.T) {
	for _, missing := range []string{"cardkey.json", "device_identity.json"} {
		t.Run(missing, func(t *testing.T) {
			root := t.TempDir()
			legacy := t.TempDir()
			writeV2CredentialPair(t, legacy, "v2-key", "v2-identity")
			if err := os.Remove(filepath.Join(legacy, missing)); err != nil {
				t.Fatal(err)
			}

			if err := migrateV2UserCredentials(root, legacy); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"cardkey.json", "device_identity.json"} {
				if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
					t.Fatalf("不完整 V2 授权不得迁移 %s", name)
				}
			}
		})
	}
}

func TestMigrateV2UserCredentialsBacksUpCurrentIdentity(t *testing.T) {
	root := t.TempDir()
	legacy := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "device_identity.json"), []byte("current-identity"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeV2CredentialPair(t, legacy, "v2-key", "v2-identity")

	if err := migrateV2UserCredentials(root, legacy); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, filepath.Join(root, "device_identity.json.v2-migration-backup"), "current-identity")
	assertFileContent(t, filepath.Join(root, "cardkey.json"), "v2-key")
	assertFileContent(t, filepath.Join(root, "device_identity.json"), "v2-identity")
}

func TestMigrateUserReadsV2InstallDirAndHonorsDataRoot(t *testing.T) {
	setHome(t, t.TempDir())
	localAppData := t.TempDir()
	root := filepath.Join(t.TempDir(), "sandbox-root")
	t.Setenv(DataDirEnv, root)
	t.Setenv("LOCALAPPDATA", localAppData)
	legacy := filepath.Join(localAppData, "Programs", "FengshenSlicer")
	writeV2CredentialPair(t, legacy, "v2-key", "v2-identity")

	Migrate(channel.User, t.TempDir(), "")

	assertFileContent(t, filepath.Join(root, "cardkey.json"), "v2-key")
	assertFileContent(t, filepath.Join(root, "device_identity.json"), "v2-identity")
	assertFileContent(t, filepath.Join(legacy, "cardkey.json"), "v2-key")
	assertFileContent(t, filepath.Join(legacy, "device_identity.json"), "v2-identity")
}

func TestMigratePreservesFengshenParent(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	t.Setenv(DataDirEnv, "")
	exeDir := t.TempDir()
	// 当前落点种子
	os.WriteFile(filepath.Join(exeDir, "config.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(exeDir, "cardkey.json"), []byte("{}"), 0o600)
	os.MkdirAll(filepath.Join(exeDir, "logs"), 0o700)
	os.WriteFile(filepath.Join(exeDir, "logs", "app.log"), []byte("x"), 0o600)
	// ~/.fengshen 顶层遗留
	legacy := filepath.Join(home, ".fengshen")
	os.MkdirAll(legacy, 0o700)
	os.WriteFile(filepath.Join(legacy, "assets_manifest.json"), []byte("{}"), 0o600)

	Migrate(channel.User, exeDir, "")

	root := filepath.Join(legacy, "slicer", "user")
	for _, name := range []string{"config.json", "cardkey.json", "assets_manifest.json", "logs/app.log"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("未迁入 %s: %v", name, err)
		}
	}
	// 父目录 ~/.fengshen 必须保留(装着新根)
	if st, err := os.Stat(legacy); err != nil || !st.IsDir() {
		t.Fatalf("~/.fengshen 父目录被误删: %v", err)
	}
	// exeDir 源已清除
	if _, err := os.Stat(filepath.Join(exeDir, "config.json")); !os.IsNotExist(err) {
		t.Fatal("exeDir 源未清除")
	}
}

func TestMigrateAdminAppDataLegacy(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	appdata := filepath.Join(home, "AppData", "Roaming")
	t.Setenv("APPDATA", appdata)
	t.Setenv(DataDirEnv, "")
	legacyDir := filepath.Join(appdata, "FengshenCardAdmin")
	os.MkdirAll(legacyDir, 0o700)
	os.WriteFile(filepath.Join(legacyDir, "remember.json"), []byte(`{"token":"t"}`), 0o600)
	exeDir := t.TempDir()

	Migrate(channel.Admin, exeDir, "")

	root := filepath.Join(home, ".fengshen", "slicer", "admin")
	if _, err := os.Stat(filepath.Join(root, "remember.json")); err != nil {
		t.Fatalf("remember 未迁入: %v", err)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatal("APPDATA 遗留目录未清除")
	}
}
