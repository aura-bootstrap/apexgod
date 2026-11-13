// Package assetclient resolves the machine-wide static assets installed by
// installer/setup_assets_root.ps1. The manifest sits beside the engine exe
// (client install dir); the payload lives outside the client installation so
// all channels share one copy.
package assetclient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ManifestEnv overrides the manifest path for tests and sandboxes.
const ManifestEnv = "FENGSHEN_ASSETS_MANIFEST"

var required = []string{"voices", "fonts", "template_fusion_metadata", "template_fusion_assets", "runtime_bins"}

// Entry is one installed file. The shape mirrors model_manifest.json.
type Entry struct {
	AssetID string `json:"asset_id"`
	Role    string `json:"role"`
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes"`
}

// Manifest is the on-disk document written by setup_assets_root.ps1.
type Manifest struct {
	Schema      int     `json:"schema"`
	GeneratedAt string  `json:"generated_at"`
	Root        string  `json:"root"`
	Entries     []Entry `json:"entries"`
}

// Assets is the resolved directory set the engines consume at runtime.
type Assets struct {
	Root              string
	VoicesDir         string
	FontsDir          string
	FusionMetadataDir string
	FusionDir         string
	RuntimeBinDir     string
}

// DefaultManifestPath returns <exeDir>\assets_manifest.json.
func DefaultManifestPath(exeDir string) (string, error) {
	if override := strings.TrimSpace(os.Getenv(ManifestEnv)); override != "" {
		return filepath.Abs(override)
	}
	return filepath.Abs(filepath.Join(exeDir, "assets_manifest.json"))
}

// Load reads and validates a manifest, then confirms every category directory
// exists under its root.
func Load(path string) (Assets, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Assets{}, fmt.Errorf("assets_manifest: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var manifest Manifest
	if err = decoder.Decode(&manifest); err != nil {
		return Assets{}, fmt.Errorf("assets_manifest: %w", err)
	}
	if manifest.Schema != 1 {
		return Assets{}, fmt.Errorf("assets_manifest: unsupported schema %d", manifest.Schema)
	}
	if !filepath.IsAbs(manifest.Root) {
		return Assets{}, fmt.Errorf("assets_manifest: root must be absolute")
	}
	root := filepath.Clean(manifest.Root)
	seen := make(map[string]bool, len(required))
	for _, entry := range manifest.Entries {
		if strings.TrimSpace(entry.AssetID) == "" || strings.TrimSpace(entry.Path) == "" || entry.Bytes < 0 {
			return Assets{}, fmt.Errorf("assets_manifest: invalid entry %+v", entry)
		}
		if !filepath.IsAbs(entry.Path) {
			return Assets{}, fmt.Errorf("assets_manifest: entry path must be absolute: %s", entry.Path)
		}
		relative, relErr := filepath.Rel(root, entry.Path)
		if relErr != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return Assets{}, fmt.Errorf("assets_manifest: entry escapes root: %s", entry.Path)
		}
		seen[entry.AssetID] = true
	}
	for _, id := range required {
		if !seen[id] {
			return Assets{}, fmt.Errorf("assets_manifest: category %q has no entries", id)
		}
	}
	assets := Assets{
		Root:              root,
		VoicesDir:         filepath.Join(root, "voices"),
		FontsDir:          filepath.Join(root, "fonts"),
		FusionMetadataDir: filepath.Join(root, "template_fusion_metadata"),
		FusionDir:         filepath.Join(root, "template_fusion_assets"),
		RuntimeBinDir:     filepath.Join(root, "runtime_bins"),
	}
	if err = assets.Validate(); err != nil {
		return Assets{}, err
	}
	return assets, nil
}

// LoadDefault reads the manifest beside the engine exe or from ManifestEnv.
func LoadDefault(exeDir string) (Assets, error) {
	path, err := DefaultManifestPath(exeDir)
	if err != nil {
		return Assets{}, err
	}
	return Load(path)
}

// MigrateLegacy moves a pre-existing user-profile manifest beside the engine
// exe (best-effort) and removes the legacy dir once empty.
func MigrateLegacy(exeDir string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	legacyDir := filepath.Join(home, ".fengshen")
	src := filepath.Join(legacyDir, "assets_manifest.json")
	dst := filepath.Join(exeDir, "assets_manifest.json")
	if _, err := os.Stat(src); err == nil {
		if _, err := os.Stat(dst); err == nil {
			_ = os.Remove(src)
		} else {
			_ = moveFile(src, dst)
		}
	}
	_ = os.Remove(legacyDir)
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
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

// Validate confirms every resolved category directory exists.
func (a Assets) Validate() error {
	for _, item := range []struct{ id, dir string }{
		{"voices", a.VoicesDir}, {"fonts", a.FontsDir}, {"template_fusion_metadata", a.FusionMetadataDir},
		{"template_fusion_assets", a.FusionDir}, {"runtime_bins", a.RuntimeBinDir},
	} {
		info, err := os.Stat(item.dir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("assets_manifest: category %q is missing: %s", item.id, item.dir)
		}
	}
	return nil
}

// Fallback keeps the historical exeDir layout for engines started without an
// installed manifest (tests and unpacked development builds).
func Fallback(exeDir string) Assets {
	exeDir = filepath.Clean(exeDir)
	fusion := filepath.Join(exeDir, "data", "template_fusion")
	return Assets{
		Root:              exeDir,
		VoicesDir:         filepath.Join(exeDir, "voices"),
		FontsDir:          filepath.Join(exeDir, "fonts"),
		FusionMetadataDir: fusion,
		FusionDir:         fusion,
		RuntimeBinDir:     filepath.Join(exeDir, "bin"),
	}
}