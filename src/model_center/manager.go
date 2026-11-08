package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type ModelFile struct {
	Path string `json:"path"`
	Size int64 `json:"size"`
	Modified time.Time `json:"modified"`
}

type ModelState struct {
	Model
	Status string `json:"status"`
	Path string `json:"path"`
	Files []ModelFile `json:"files"`
	Bytes int64 `json:"bytes"`
	Copies int `json:"copies"`
	Error string `json:"error,omitempty"`
}

type Inventory struct {
	Models []ModelState `json:"models"`
	Roots []string `json:"roots"`
	ScannedAt time.Time `json:"scanned_at"`
	WeightBytes int64 `json:"weight_bytes"`
	CacheBytes int64 `json:"cache_bytes"`
	Warnings []string `json:"warnings"`
	ProjectRoot string `json:"project_root"`
}

type Manager struct {
	root string
	store string
	roots []string
	mu sync.RWMutex
	paths map[string]string
}

func NewManager(root, store string, roots []string) (*Manager, error) {
	m := &Manager{root: root, store: store, roots: roots, paths: map[string]string{}}
	data, err := os.ReadFile(store)
	if err != nil && !errors.Is(err, os.ErrNotExist) { return nil, err }
	if err == nil {
		if err := json.Unmarshal(data, &m.paths); err != nil { return nil, fmt.Errorf("模型路径登记文件无效: %w", err) }
		if m.paths == nil { m.paths = map[string]string{} }
	}
	return m, nil
}

func findModel(id string) (Model, bool) {
	for _, model := range catalog() {
		if model.ID == id { return model, true }
	}
	return Model{}, false
}

func (m *Manager) Register(id, path string) error {
	if _, ok := findModel(id); !ok { return errors.New("未知模型") }
	path = strings.TrimSpace(path)
	if path != "" {
		if !filepath.IsAbs(path) { return errors.New("请填写本机绝对路径") }
		var err error
		path, err = filepath.EvalSymlinks(path)
		if err != nil { return errors.New("路径不存在或无法访问") }
		info, err := os.Stat(path)
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) { return errors.New("请选择普通模型文件或模型目录") }
		if !info.IsDir() && !isWeight(path) { return errors.New("请选择支持的模型权重文件") }
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := make(map[string]string, len(m.paths)+1)
	for k, v := range m.paths { next[k] = v }
	if path == "" { delete(next, id) } else { next[id] = path }
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil { return err }
	if err := os.MkdirAll(filepath.Dir(m.store), 0700); err != nil { return err }
	file, err := os.CreateTemp(filepath.Dir(m.store), "paths-*.tmp")
	if err != nil { return err }
	name := file.Name()
	defer os.Remove(name)
	if _, err = file.Write(data); err != nil { file.Close(); return err }
	if err = file.Close(); err != nil { return err }
	if err = os.Rename(name, m.store); err != nil { return err }
	m.paths = next
	return nil
}

func isWeight(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bin", ".gguf", ".ggml", ".pth", ".pt", ".th", ".safetensors", ".onnx", ".xml": return true
	}
	return false
}

func walkFiles(ctx context.Context, path string, visit func(ModelFile)) error {
	count := 0
	return filepath.WalkDir(path, func(path string, entry fs.DirEntry, err error) error {
		if err != nil { return err }
		if err := ctx.Err(); err != nil { return err }
		count++
		if count > 100000 { return errors.New("文件数量超过 100000，请登记更精确的模型目录") }
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == ".locks" { return filepath.SkipDir }
			return nil
		}
		info, err := os.Stat(path)
		if err != nil { return err }
		if info.Mode().IsRegular() { visit(ModelFile{Path: path, Size: info.Size(), Modified: info.ModTime()}) }
		return nil
	})
}

func matches(model Model, file ModelFile) bool {
	path := strings.ToLower(filepath.ToSlash(file.Path))
	if model.ID == "seed-whisper" && !strings.Contains(path, "models--openai--whisper-small/") { return false }
	if model.ID == "bigvgan" && !strings.Contains(path, "models--nvidia--bigvgan_v2_22khz_80band_256x/") { return false }
	for _, pattern := range model.Patterns {
		if ok, _ := filepath.Match(pattern, filepath.Base(file.Path)); ok { return true }
	}
	return false
}

func (m *Manager) Scan(ctx context.Context) (Inventory, error) {
	m.mu.RLock()
	paths := make(map[string]string, len(m.paths))
	for k, v := range m.paths { paths[k] = v }
	m.mu.RUnlock()
	inv := Inventory{ScannedAt: time.Now(), ProjectRoot: m.root, Roots: append([]string{}, m.roots...), Models: []ModelState{}, Warnings: []string{}}
	var discovered []ModelFile
	seenFiles := map[string]bool{}
	for _, root := range m.roots {
		if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) { continue }
		err := walkFiles(ctx, root, func(file ModelFile) {
			key := filepath.Clean(file.Path)
			if seenFiles[key] { return }; seenFiles[key] = true
			inv.CacheBytes += file.Size
			if isWeight(file.Path) { discovered = append(discovered, file) }
		})
		if ctx.Err() != nil { return Inventory{}, ctx.Err() }
		if err != nil { inv.Warnings = append(inv.Warnings, root+": "+err.Error()) }
	}
	counted := map[string]bool{}
	for _, model := range catalog() {
		state := ModelState{Model: model, Status: "missing", Path: paths[model.ID], Files: []ModelFile{}}
		var candidates []ModelFile
		if state.Path != "" {
			err := walkFiles(ctx, state.Path, func(file ModelFile) { if isWeight(file.Path) { candidates = append(candidates, file) } })
			if err != nil { state.Error = err.Error(); state.Status = "unavailable" }
		} else if model.Embedded != "" {
			path := filepath.Join(m.root, model.Embedded)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				candidates = append(candidates, ModelFile{Path: path, Size: info.Size(), Modified: info.ModTime()})
			}
		} else {
			for _, file := range discovered { if matches(model, file) { candidates = append(candidates, file) } }
		}
		if ctx.Err() != nil { return Inventory{}, ctx.Err() }
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].Path < candidates[j].Path })
		unique := map[string]bool{}
		for _, file := range candidates {
			key := filepath.Base(file.Path)
			if unique[key] && state.Path == "" { state.Copies++; continue }
			unique[key] = true
			state.Files = append(state.Files, file)
			state.Bytes += file.Size
			if !counted[file.Path] { inv.WeightBytes += file.Size; counted[file.Path] = true }
		}
		if len(state.Files) > 0 && state.Error == "" {
			state.Status = "found"
			if state.Bytes == 0 { state.Status = "unavailable"; state.Error = "模型文件为空" }
			if model.ID == "demucs-ft" && !completeDemucsFT(state.Files) { state.Status = "partial" }
		}
		inv.Models = append(inv.Models, state)
	}
	return inv, nil
}

func completeDemucsFT(files []ModelFile) bool {
	for _, prefix := range []string{"f7e0c4bc-", "d12395a8-", "92cfc3b6-", "04573f0d-"} {
		found := false
		for _, file := range files { if strings.HasPrefix(filepath.Base(file.Path), prefix) && file.Size > 0 { found = true } }
		if !found { return false }
	}
	return true
}

type FileHash struct {
	Path string `json:"path"`
	SHA256 string `json:"sha256"`
	Size int64 `json:"size"`
}

func (m *Manager) Verify(ctx context.Context, id string) ([]FileHash, error) {
	if _, ok := findModel(id); !ok { return nil, errors.New("未知模型") }
	inv, err := m.Scan(ctx)
	if err != nil { return nil, err }
	var files []ModelFile
	for _, state := range inv.Models { if state.ID == id { files = state.Files } }
	if len(files) == 0 { return nil, errors.New("未发现可校验的模型文件") }
	result := []FileHash{}
	buffer := make([]byte, 1024*1024)
	for _, file := range files {
		f, err := os.Open(file.Path)
		if err != nil { return nil, err }
		before, err := f.Stat()
		if err != nil { f.Close(); return nil, err }
		hash := sha256.New()
		var size int64
		for {
			if err = ctx.Err(); err != nil { break }
			var n int
			n, err = f.Read(buffer)
			if n > 0 { hash.Write(buffer[:n]); size += int64(n) }
			if err != nil { break }
		}
		after, statErr := f.Stat()
		f.Close()
		if err != nil && !errors.Is(err, io.EOF) { return nil, err }
		if statErr != nil { return nil, statErr }
		if size != before.Size() || size != after.Size() || !before.ModTime().Equal(after.ModTime()) { return nil, errors.New("校验期间模型文件发生变化，请重新扫描") }
		result = append(result, FileHash{Path: file.Path, Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))})
	}
	return result, nil
}
