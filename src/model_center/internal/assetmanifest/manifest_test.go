package assetmanifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testManifest(root string) Manifest {
	return Manifest{
		Schema:      1,
		GeneratedAt: "2026-11-10T00:00:00Z",
		Root:        root,
		Entries: []Entry{
			{AssetID: "voices", Role: "asset", Path: filepath.Join(root, "voices", "voice.json"), Bytes: 2},
			{ModelID: "whisper-asr", Role: "weight", Path: filepath.Join(root, "models", "whisper-asr", "ggml-small.bin"), Bytes: 1, SHA256: strings.Repeat("a", 64)},
		},
	}
}

func writeRaw(t *testing.T, dir, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeJSON(t *testing.T, dir, name string, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return writeRaw(t, dir, name, raw)
}

func TestDefaultPath(t *testing.T) {
	if got, want := DefaultPath(`C:\Users\fixture`), filepath.Join(`C:\Users\fixture`, "assets_manifest.json"); got != want {
		t.Fatalf("DefaultPath=%q want=%q", got, want)
	}
}

func TestLoadWriteRoundTripDualIDAndAtomicReplace(t *testing.T) {
	root := filepath.Join(t.TempDir(), "共享 资源 😀")
	original := testManifest(root)
	path := filepath.Join(t.TempDir(), "nested", "assets_manifest.json")
	if err := Write(path, original); err != nil {
		t.Fatal(err)
	}
	loaded, raw, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Schema != 1 || loaded.Root != original.Root || len(loaded.Entries) != 2 {
		t.Fatalf("round trip=%+v", loaded)
	}
	for i := range original.Entries {
		if loaded.Entries[i] != original.Entries[i] {
			t.Fatalf("entry %d=%+v want %+v", i, loaded.Entries[i], original.Entries[i])
		}
	}
	if len(raw) == 0 || !strings.HasSuffix(string(raw), "\n") {
		t.Fatalf("raw manifest=%q", raw)
	}
	if Revision(raw) == 0 || Revision(raw) != Revision(append([]byte(nil), raw...)) {
		t.Fatal("revision is not stable")
	}
	if Revision(raw) == Revision(append(raw, '\n')) {
		t.Fatal("revision must change with bytes")
	}
	original.Entries[0].Bytes = 9
	if err := Write(path, original); err != nil {
		t.Fatal(err)
	}
	reloaded, _, err := Load(path)
	if err != nil || reloaded.Entries[0].Bytes != 9 {
		t.Fatalf("atomic replacement failed: %+v %v", reloaded.Entries, err)
	}
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".assets-manifest-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary files left: %v %v", matches, err)
	}
}

func TestWriteRejectsInvalidSchemaAndSize(t *testing.T) {
	dir := t.TempDir()
	if err := Write(filepath.Join(dir, "bad.json"), Manifest{Schema: 2, Entries: []Entry{}}); err == nil {
		t.Fatal("invalid schema accepted")
	}
	if err := WriteBytes(filepath.Join(dir, "too-large.json"), []byte(strings.Repeat(" ", MaxBytes+1))); err == nil {
		t.Fatal("oversized manifest accepted")
	}
}

func TestLoadRejectsInvalidManifest(t *testing.T) {
	root := t.TempDir()
	dir := t.TempDir()
	valid := testManifest(root)
	validRaw, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	linkTarget := writeRaw(t, dir, "link-target.json", validRaw)
	linkPath := filepath.Join(dir, "link.json")
	linkErr := os.Symlink(linkTarget, linkPath)
	if linkErr != nil {
		linkPath = ""
	}
	tooLarge := writeRaw(t, dir, "too-large.json", []byte(strings.Repeat(" ", MaxBytes+1)))
	badEntry := func(index int, mutate func(*Entry)) Manifest {
		m := valid
		m.Entries = append([]Entry(nil), valid.Entries...)
		mutate(&m.Entries[index])
		return m
	}
	cases := []struct {
		name string
		path string
	}{
		{"missing", filepath.Join(dir, "missing.json")},
		{"directory", dir},
		{"empty", writeRaw(t, dir, "empty.json", nil)},
		{"oversized", tooLarge},
		{"invalid-json", writeRaw(t, dir, "invalid.json", []byte("{"))},
		{"schema-zero", writeJSON(t, dir, "schema-zero.json", Manifest{Schema: 0, Root: root, Entries: valid.Entries})},
		{"schema-two", writeJSON(t, dir, "schema-two.json", Manifest{Schema: 2, Root: root, Entries: valid.Entries})},
		{"no-entries", writeJSON(t, dir, "no-entries.json", Manifest{Schema: 1, Root: root})},
		{"empty-root", writeJSON(t, dir, "empty-root.json", Manifest{Schema: 1, Entries: valid.Entries})},
		{"relative-root", writeJSON(t, dir, "relative-root.json", Manifest{Schema: 1, Root: "assets", Entries: valid.Entries})},
		{"empty-model", writeJSON(t, dir, "empty-model.json", badEntry(1, func(e *Entry) { e.ModelID = "" }))},
		{"upper-model", writeJSON(t, dir, "upper-model.json", badEntry(1, func(e *Entry) { e.ModelID = "Whisper" }))},
		{"underscore-model", writeJSON(t, dir, "underscore-model.json", badEntry(1, func(e *Entry) { e.ModelID = "whisper_asr" }))},
		{"long-model", writeJSON(t, dir, "long-model.json", badEntry(1, func(e *Entry) { e.ModelID = strings.Repeat("a", 65) }))},
		{"asset-model-id", writeJSON(t, dir, "asset-model-id.json", badEntry(0, func(e *Entry) { e.ModelID = "whisper-asr" }))},
		{"weight-asset-id", writeJSON(t, dir, "weight-asset-id.json", badEntry(1, func(e *Entry) { e.AssetID = "voices" }))},
		{"unknown-asset", writeJSON(t, dir, "unknown-asset.json", badEntry(0, func(e *Entry) { e.AssetID = "unknown" }))},
		{"missing-role", writeJSON(t, dir, "missing-role.json", badEntry(0, func(e *Entry) { e.Role = "" }))},
		{"unknown-role", writeJSON(t, dir, "unknown-role.json", badEntry(0, func(e *Entry) { e.Role = "other" }))},
		{"empty-path", writeJSON(t, dir, "empty-path.json", badEntry(1, func(e *Entry) { e.Path = "" }))},
		{"relative-path", writeJSON(t, dir, "relative-path.json", badEntry(1, func(e *Entry) { e.Path = "models/whisper-asr/model.bin" }))},
		{"unclean-path", writeJSON(t, dir, "unclean-path.json", badEntry(1, func(e *Entry) {
			e.Path = filepath.Join(root, "models", "whisper-asr") + string(os.PathSeparator) + "x" + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "y"
		}))},
		{"outside-root", writeJSON(t, dir, "outside-root.json", badEntry(0, func(e *Entry) { e.Path = filepath.Join(filepath.Dir(root), "outside.bin") }))},
		{"root-prefix-sibling", writeJSON(t, dir, "root-prefix-sibling.json", badEntry(0, func(e *Entry) { e.Path = root + "-sibling" + string(os.PathSeparator) + "voice.json" }))},
		{"weight-outside-models", writeJSON(t, dir, "weight-outside-models.json", badEntry(1, func(e *Entry) { e.Path = filepath.Join(root, "other", "ggml-small.bin") }))},
		{"weight-at-models-root", writeJSON(t, dir, "weight-at-models-root.json", badEntry(1, func(e *Entry) { e.Path = filepath.Join(root, "models") }))},
		{"negative-bytes", writeJSON(t, dir, "negative-bytes.json", badEntry(1, func(e *Entry) { e.Bytes = -1 }))},
		{"bad-hash", writeJSON(t, dir, "bad-hash.json", badEntry(1, func(e *Entry) { e.SHA256 = "zz" }))},
		{"short-hash", writeJSON(t, dir, "short-hash.json", badEntry(1, func(e *Entry) { e.SHA256 = strings.Repeat("a", 63) }))},
	}
	if linkPath != "" {
		cases = append(cases, struct {
			name string
			path string
		}{"symlink", linkPath})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := Load(tc.path); err == nil {
				t.Fatal("invalid manifest accepted")
			}
		})
	}
}

func TestSHA256ByPath(t *testing.T) {
	hashA := strings.ToUpper(strings.Repeat("a", 64))
	hashB := strings.Repeat("b", 64)
	m := Manifest{Entries: []Entry{
		{Path: `C:\Weights\A.bin`, SHA256: hashA},
		{Path: `C:\Weights\B.bin`, SHA256: hashB},
		{Path: `C:\Weights\C.bin`},
		{Path: ``, SHA256: hashB},
	}}
	index := SHA256ByPath(m)
	if len(index) != 2 {
		t.Fatalf("index=%v", index)
	}
	if got := index[strings.ToLower(`C:\Weights\A.bin`)]; got != strings.ToLower(hashA) {
		t.Fatalf("hash A=%q", got)
	}
	if got := index[strings.ToLower(`C:\Weights\B.bin`)]; got != strings.ToLower(hashB) {
		t.Fatalf("hash B=%q", got)
	}
}
