// Package dataroot 解析三端本地配置/日志根目录(~/.apexgod/<channel>),
// 并提供旧落点→新根的启动期 best-effort 迁移。
//
// 2026-11-14 拍板:所有配置/凭据/身份/UI 偏好/资产索引/日志迁往用户主目录
// ~/.apexgod/<channel>;任务库/工作区/产出仍留 exeDir，共享只读资源位于
// ~/.apexgod/assets。配置类不回落 exeDir。沙盒多副本靠 APEXGOD_DATA_DIR per-instance 隔离。
package dataroot

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"apexgod/engine/internal/channel"
)

// DataDirEnv 覆盖整个渠道数据根(沙盒 per-instance 隔离用)。
const DataDirEnv = "APEXGOD_DATA_DIR"

// ConfigRoot 解析渠道配置根: APEXGOD_DATA_DIR > ~/.apexgod/<ch>。
// 成功时确保目录存在(0700)。调用方在启动期解析一次并缓存。
func ConfigRoot(ch channel.ID) (string, error) {
	if override := strings.TrimSpace(os.Getenv(DataDirEnv)); override != "" {
		root, err := filepath.Abs(override)
		if err != nil {
			return "", err
		}
		return root, os.MkdirAll(root, 0o700)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(home, ".apexgod", string(ch))
	return root, os.MkdirAll(root, 0o700)
}

// LogsRoot 返回渠道日志根 <configRoot>/logs(确保存在)。
func LogsRoot(ch channel.ID) (string, error) {
	root, err := ConfigRoot(ch)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "logs")
	return dir, os.MkdirAll(dir, 0o700)
}

// MoveIfAbsent 把 src(文件或目录)搬到 dst:dst 已存在则删 src;否则 rename,
// 跨卷失败回退递归 copy(0600)+remove。best-effort:src 不存在视为成功。
func MoveIfAbsent(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return os.RemoveAll(src)
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if info.IsDir() {
		if err := copyTree(src, dst); err != nil {
			return err
		}
		return os.RemoveAll(src)
	}
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		return err
	}
	return os.Remove(src)
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o600)
	})
}

func migrateV2UserCredentials(root, legacyDir string) error {
	currentKey := filepath.Join(root, "cardkey.json")
	if _, err := os.Stat(currentKey); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	key, err := os.ReadFile(filepath.Join(legacyDir, "cardkey.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	identity, err := os.ReadFile(filepath.Join(legacyDir, "device_identity.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}

	currentIdentity := filepath.Join(root, "device_identity.json")
	if previous, err := os.ReadFile(currentIdentity); err == nil {
		backup := currentIdentity + ".v2-migration-backup"
		if err := writeMigrationFile(backup, previous); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := writeMigrationFile(currentIdentity, identity); err != nil {
		return err
	}
	return writeMigrationFile(currentKey, key)
}

func writeMigrationFile(path string, data []byte) error {
	tmp := path + ".v2-migration.tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// Migrate 启动期把旧落点的配置/日志搬进新根(best-effort,逐项忽略错误)。
// exeDir=安装目录;v3Root=该渠道 V3 数据根(user: exeDir\v3-data,dev: exeDir\v3,admin: "")。
// 来源:① exeDir/v3Root 当前落点 ② ~/.apexgod 顶层遗留 ③ admin %APPDATA%\ApexgodCardAdmin
// ④ user %LOCALAPPDATA%\Programs\Apexgod(V2 独立安装目录,只复制授权双文件)
// ⑤ user 旧配置根 ~/.apexgod/slicer/user、~/.fengshen/slicer/user(仅一机一码成对复制,源文件保留)。
// 注意 ~/.apexgod 既是遗留源又是新根父目录——只搬文件,绝不删父目录。
func Migrate(ch channel.ID, exeDir, v3Root string) {
	root, err := ConfigRoot(ch)
	if err != nil {
		return
	}
	move := func(src, name string) { _ = MoveIfAbsent(src, filepath.Join(root, name)) }

	// ① exeDir 当前落点(各渠道共有 + 专属)
	for _, name := range []string{"config.json", "ui_settings.json", "assets_manifest.json", "highlight-config.json"} {
		move(filepath.Join(exeDir, name), name)
	}
	move(filepath.Join(exeDir, "highlight-secrets"), "highlight-secrets")
	move(filepath.Join(exeDir, "logs"), "logs")
	switch ch {
	case channel.User:
		for _, name := range []string{"cardkey.json", "device_identity.json", "license.json"} {
			move(filepath.Join(exeDir, name), name)
		}
	case channel.Dev:
		move(filepath.Join(exeDir, "development.key"), "development.key")
	case channel.Admin:
		for _, name := range []string{"remember.json", "remember-sandbox.json"} {
			move(filepath.Join(exeDir, name), name)
		}
	}

	// ① v3Root 中的配置 cache 与 dev 凭据(dev 的 generation-config/identity/license/repository 在 dataRoot)
	if v3Root != "" {
		// V3 配置 cache 落 configRoot/v3/(与 V2 根 config.json 区分,避免同名互踩)
		_ = MoveIfAbsent(filepath.Join(v3Root, "config.json"), filepath.Join(root, "v3", "config.json"))
		_ = MoveIfAbsent(filepath.Join(v3Root, "templates.json"), filepath.Join(root, "v3", "templates.json"))
		for _, name := range []string{"ui_settings.json", "highlight-config.json"} {
			move(filepath.Join(v3Root, name), name)
		}
		move(filepath.Join(v3Root, "highlight-secrets"), "highlight-secrets")
		move(filepath.Join(v3Root, "logs"), "logs")
		if ch == channel.Dev {
			for _, name := range []string{"generation-config.json", "device_identity.json", "license.json", "repository.json"} {
				move(filepath.Join(v3Root, name), name)
			}
		}
	}

	// ② ~/.apexgod 顶层遗留(pre-11-13):仅 assets_manifest.json 属配置;不删父目录。
	if home, err := os.UserHomeDir(); err == nil {
		legacy := filepath.Join(home, ".apexgod")
		move(filepath.Join(legacy, "assets_manifest.json"), "assets_manifest.json")
	}

	if ch == channel.User {
		// 一机一码成对迁移:新根无 cardkey 时从旧配置根复制(旧文件保留)。
		// 源优先级:① 去 slicer 层级前的 ~/.apexgod/slicer/user ② 改名前的 ~/.fengshen/slicer/user。
		if home, err := os.UserHomeDir(); err == nil {
			for _, legacyRoot := range []string{
				filepath.Join(home, ".apexgod", "slicer", "user"),
				filepath.Join(home, ".fengshen", "slicer", "user"),
			} {
				_ = migrateV2UserCredentials(root, legacyRoot)
			}
		}
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			legacyDir := filepath.Join(local, "Programs", "Apexgod")
			_ = migrateV2UserCredentials(root, legacyDir)
		}
	}

	// ③ admin %APPDATA%\ApexgodCardAdmin 遗留 remember。
	if ch == channel.Admin {
		if base, err := os.UserConfigDir(); err == nil {
			legacyDir := filepath.Join(base, "ApexgodCardAdmin")
			for _, name := range []string{"remember.json", "remember-sandbox.json"} {
				move(filepath.Join(legacyDir, name), name)
			}
			_ = os.Remove(legacyDir) // 仅删空遗留目录,非 ~/.apexgod
		}
	}
}
