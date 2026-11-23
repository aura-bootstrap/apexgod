package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aura-bootstrap/fengshen_model_center/internal/assetmanifest"
)

// resolveStateDir anchors center runtime state to the client install dir:
// explicit flag, then FENGSHEN_STATE_DIR, then the exe's grandparent.
func resolveStateDir(override string) string {
	if override != "" {
		if abs, err := filepath.Abs(override); err == nil {
			return abs
		}
	}
	if env := strings.TrimSpace(os.Getenv("FENGSHEN_STATE_DIR")); env != "" {
		if abs, err := filepath.Abs(env); err == nil {
			return abs
		}
	}
	if exe, err := os.Executable(); err == nil {
		state := filepath.Dir(filepath.Dir(exe))
		// Installed layout: <client>\bin\model-center\bin\exe; the engine exe
		// two levels up marks the client install root.
		if _, err := os.Stat(filepath.Join(state, "..", "..", "fengshen-engine.exe")); err == nil {
			if abs, err := filepath.Abs(filepath.Join(state, "..", "..")); err == nil {
				return abs
			}
		}
		return state
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// stateDirExplicit reports whether the operator pinned the state dir for a
// sandbox or per-instance isolation.
func stateDirExplicit(override string) bool {
	return override != "" || strings.TrimSpace(os.Getenv("FENGSHEN_STATE_DIR")) != ""
}

// resolveManifestPath is the only manifest locator for both startup and the
// maintenance writer. The environment override wins, followed by an explicit
// state dir, then exactly one channel config root. There are no mirrors or
// legacy manifest fallbacks.
func resolveManifestPath(stateDir string, explicit bool, channel string) string {
	if env := strings.TrimSpace(os.Getenv("FENGSHEN_ASSETS_MANIFEST")); env != "" {
		if abs, err := filepath.Abs(env); err == nil {
			return abs
		}
		return env
	}
	if explicit {
		return assetmanifest.DefaultPath(stateDir)
	}
	if channel == "" {
		channel = "user"
	}
	if home, err := os.UserHomeDir(); err == nil {
		return assetmanifest.DefaultPath(filepath.Join(home, ".fengshen", "slicer", channel))
	}
	return assetmanifest.DefaultPath(stateDir)
}

// migrateLegacyState moves only historical runtime data. Resource locations
// are never migrated or inferred by the center runtime.
func migrateLegacyState(stateDir, dataDir string) {
	if base, err := os.UserConfigDir(); err == nil {
		legacyParent := filepath.Join(base, "FengshenSlicer")
		moveDirIfAbsent(filepath.Join(legacyParent, "model-center"), dataDir)
		moveDirIfAbsent(filepath.Join(legacyParent, "model-center-integration"), filepath.Join(stateDir, "model-center-integration"))
		_ = os.Remove(legacyParent)
	}
}

// moveDirIfAbsent relocates a legacy directory; os.Rename fails across
// volumes (e.g. C:\Users -> W:\ install), so fall back to a recursive copy.
func moveDirIfAbsent(src, dst string) {
	if _, err := os.Stat(src); err != nil {
		return
	}
	if _, err := os.Stat(dst); err == nil {
		_ = os.RemoveAll(src)
		return
	}
	if err := os.Rename(src, dst); err == nil {
		return
	}
	if err := copyDir(src, dst); err != nil {
		return
	}
	_ = os.RemoveAll(src)
}

func copyDir(src, dst string) error {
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
