// Package assetclient resolves the per-user static assets installed by
// installer/setup_assets_root.ps1. The manifest sits in the user-dir config root
// (~/.fengshen/slicer/<channel>); the shared payload lives at
// ~/.fengshen/slicer/assets so all channels share one copy.
package assetclient

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ManifestEnv overrides the manifest path for tests and sandboxes.
const ManifestEnv = "FENGSHEN_ASSETS_MANIFEST"

var required = []string{"voices", "fonts", "template_fusion_metadata", "template_fusion_assets", "runtime_bins"}

// Entry is one installed asset or model weight in the unified manifest.
type Entry struct {
	AssetID string `json:"asset_id,omitempty"`
	ModelID string `json:"model_id,omitempty"`
	Role    string `json:"role"`
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes"`
	SHA256  string `json:"sha256,omitempty"`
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
	ModelsDir         string
	VoicesDir         string
	FontsDir          string
	FusionMetadataDir string
	FusionDir         string
	RuntimeBinDir     string
	FFmpegBinDir      string
}

// DefaultManifestPath returns <root>\assets_manifest.json (root=配置根).
func DefaultManifestPath(root string) (string, error) {
	if override := strings.TrimSpace(os.Getenv(ManifestEnv)); override != "" {
		return filepath.Abs(override)
	}
	return filepath.Abs(filepath.Join(root, "assets_manifest.json"))
}

func pathWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func knownAssetID(id string) bool {
	for _, candidate := range required {
		if id == candidate {
			return true
		}
	}
	return false
}

func validModelID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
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
	if !filepath.IsAbs(manifest.Root) || filepath.Clean(manifest.Root) != manifest.Root {
		return Assets{}, fmt.Errorf("assets_manifest: root must be absolute and clean")
	}
	root := filepath.Clean(manifest.Root)
	modelsDir := filepath.Join(root, "models")
	seen := make(map[string]bool, len(required))
	for i, entry := range manifest.Entries {
		if entry.Path == "" || !filepath.IsAbs(entry.Path) || filepath.Clean(entry.Path) != entry.Path || entry.Bytes < 0 {
			return Assets{}, fmt.Errorf("assets_manifest: invalid entry %d path or bytes", i+1)
		}
		if !pathWithin(root, entry.Path) {
			return Assets{}, fmt.Errorf("assets_manifest: entry escapes root: %s", entry.Path)
		}
		if entry.SHA256 != "" {
			digest, digestErr := hex.DecodeString(entry.SHA256)
			if digestErr != nil || len(digest) != 32 {
				return Assets{}, fmt.Errorf("assets_manifest: invalid entry %d sha256", i+1)
			}
		}
		switch entry.Role {
		case "asset":
			if !knownAssetID(entry.AssetID) || entry.ModelID != "" {
				return Assets{}, fmt.Errorf("assets_manifest: invalid asset entry %d", i+1)
			}
			seen[entry.AssetID] = true
		case "weight":
			if !validModelID(entry.ModelID) || entry.AssetID != "" {
				return Assets{}, fmt.Errorf("assets_manifest: invalid weight entry %d", i+1)
			}
			if !pathWithin(modelsDir, entry.Path) {
				return Assets{}, fmt.Errorf("assets_manifest: weight escapes models root: %s", entry.Path)
			}
		default:
			return Assets{}, fmt.Errorf("assets_manifest: invalid entry %d role %q", i+1, entry.Role)
		}
	}
	for _, id := range required {
		if !seen[id] {
			return Assets{}, fmt.Errorf("assets_manifest: category %q has no entries", id)
		}
	}
	assets := Assets{
		Root:              root,
		ModelsDir:         modelsDir,
		VoicesDir:         filepath.Join(root, "voices"),
		FontsDir:          filepath.Join(root, "fonts"),
		FusionMetadataDir: filepath.Join(root, "templates", "template_fusion_metadata"),
		FusionDir:         filepath.Join(root, "templates", "template_fusion_assets"),
		RuntimeBinDir:     filepath.Join(root, "runtime_bins"),
		FFmpegBinDir:      filepath.Join(root, "runtime_bins", "ffmpeg"),
	}
	if err = assets.Validate(); err != nil {
		return Assets{}, err
	}
	return assets, nil
}

// LoadDefault reads the manifest from the config root or from ManifestEnv.
func LoadDefault(root string) (Assets, error) {
	path, err := DefaultManifestPath(root)
	if err != nil {
		return Assets{}, err
	}
	return Load(path)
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
// installed manifest (tests and unpacked development builds). It covers only
// ordinary portable resources; ModelsDir stays empty rather than reviving an
// installed model-root fallback.
func Fallback(exeDir string) Assets {
	exeDir = filepath.Clean(exeDir)
	fusion := filepath.Join(exeDir, "data", "template_fusion")
	bin := filepath.Join(exeDir, "bin")
	return Assets{
		Root:              exeDir,
		VoicesDir:         filepath.Join(exeDir, "voices"),
		FontsDir:          filepath.Join(exeDir, "fonts"),
		FusionMetadataDir: fusion,
		FusionDir:         fusion,
		RuntimeBinDir:     bin,
		FFmpegBinDir:      bin,
	}
}