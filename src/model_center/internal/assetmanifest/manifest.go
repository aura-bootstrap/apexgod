// Package assetmanifest owns the unified assets_manifest.json document. Asset
// and model-weight entries share one absolute assets root and strict path
// boundaries; consumers select entries by role.
package assetmanifest

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxBytes   = 4 << 20
	MaxEntries = 100000
)

var assetIDs = map[string]bool{
	"voices":                   true,
	"fonts":                    true,
	"runtime_bins":             true,
	"template_fusion_assets":   true,
	"template_fusion_metadata": true,
}

type Entry struct {
	AssetID string `json:"asset_id,omitempty"`
	ModelID string `json:"model_id,omitempty"`
	Role    string `json:"role"`
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

func (e Entry) FilePath() string { return e.Path }

type Manifest struct {
	Schema      int     `json:"schema"`
	GeneratedAt string  `json:"generated_at,omitempty"`
	Root        string  `json:"root"`
	Entries     []Entry `json:"entries"`
}

func DefaultPath(stateDir string) string {
	return filepath.Join(stateDir, "assets_manifest.json")
}

func Load(path string) (Manifest, []byte, error) {
	var m Manifest
	info, err := os.Lstat(path)
	if err != nil {
		return m, nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() <= 0 || info.Size() > MaxBytes {
		return m, nil, errors.New("assets_manifest_invalid: 文件不是普通文件或超出大小限制")
	}
	f, err := os.Open(path)
	if err != nil {
		return m, nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return m, nil, err
	}
	if len(raw) > MaxBytes {
		return m, raw, errors.New("assets_manifest_invalid: 超出大小限制")
	}
	if err = json.Unmarshal(raw, &m); err != nil {
		return m, raw, fmt.Errorf("assets_manifest_invalid: %w", err)
	}
	if err = Validate(m); err != nil {
		return m, raw, err
	}
	return m, raw, nil
}

// Validate rejects malformed entries and every path outside the declared root.
// Weight entries have the additional mandatory root/models boundary.
func Validate(m Manifest) error {
	if m.Schema != 1 || len(m.Entries) == 0 || len(m.Entries) > MaxEntries {
		return errors.New("assets_manifest_invalid: schema 或条目数量无效")
	}
	if m.Root == "" || !filepath.IsAbs(m.Root) || filepath.Clean(m.Root) != m.Root {
		return errors.New("assets_manifest_invalid: root 必须是 clean 绝对路径")
	}
	weightRoot := filepath.Join(m.Root, "models")
	for i, e := range m.Entries {
		valid := e.Path != "" && filepath.IsAbs(e.Path) && filepath.Clean(e.Path) == e.Path && e.Bytes >= 0 && withinRoot(m.Root, e.Path)
		switch e.Role {
		case "asset":
			valid = valid && assetIDs[e.AssetID] && e.ModelID == ""
		case "weight":
			valid = valid && validModelID(e.ModelID) && e.AssetID == "" && withinRoot(weightRoot, e.Path)
		default:
			valid = false
		}
		if !valid {
			return fmt.Errorf("assets_manifest_invalid: 第 %d 条无效或越出资源边界", i+1)
		}
		if e.SHA256 != "" {
			if b, err := hex.DecodeString(e.SHA256); err != nil || len(b) != sha256.Size {
				return fmt.Errorf("assets_manifest_invalid: 第 %d 条摘要无效", i+1)
			}
		}
	}
	return nil
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

func Revision(raw []byte) uint64 {
	sum := sha256.Sum256(raw)
	v := binary.BigEndian.Uint64(sum[:8])
	if v == 0 {
		v = 1
	}
	return v
}

func Write(path string, m Manifest) error {
	if err := Validate(m); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return WriteBytes(path, raw)
}

// WriteBytes atomically replaces one manifest without mirror or fallback writes.
func WriteBytes(path string, raw []byte) error {
	if len(raw) > MaxBytes {
		return errors.New("assets_manifest_invalid: 超出大小限制")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".assets-manifest-*")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func validModelID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// SHA256ByPath indexes declared hashes for optional generator reuse.
func SHA256ByPath(m Manifest) map[string]string {
	out := map[string]string{}
	for _, e := range m.Entries {
		if e.Path == "" || e.SHA256 == "" {
			continue
		}
		out[strings.ToLower(filepath.Clean(e.Path))] = strings.ToLower(e.SHA256)
	}
	return out
}
