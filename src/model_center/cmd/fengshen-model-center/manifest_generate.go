package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/aura-bootstrap/fengshen_model_center/internal/assetmanifest"
)

var ordinaryAssets = []struct {
	id  string
	rel string
}{
	{id: "voices", rel: "voices"},
	{id: "fonts", rel: "fonts"},
	{id: "runtime_bins", rel: filepath.Join("runtime_bins", "ffmpeg")},
	{id: "template_fusion_assets", rel: filepath.Join("templates", "template_fusion_assets")},
	{id: "template_fusion_metadata", rel: filepath.Join("templates", "template_fusion_metadata")},
}

// writeAssetsManifest enumerates ordinary resources and recognized model
// weights below one assets root, atomically writes one unified manifest, then
// reloads it to prove the persisted document and channel invariants.
func writeAssetsManifest(assetsRoot, target, channel string) error {
	if channel != "user" && channel != "dev" && channel != "admin" {
		return fmt.Errorf("生成统一清单必须指定 channel=user|dev|admin")
	}
	if assetsRoot == "" {
		return fmt.Errorf("assets_root 不能为空")
	}
	root, err := filepath.Abs(assetsRoot)
	if err != nil {
		return fmt.Errorf("assets_root 无效: %w", err)
	}
	root = filepath.Clean(root)
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return fmt.Errorf("assets_root 不存在或不是目录: %s", root)
	}

	entries := make([]assetmanifest.Entry, 0)
	assetCounts := map[string]int{}
	for _, asset := range ordinaryAssets {
		dir := filepath.Join(root, asset.rel)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return fmt.Errorf("普通资源目录不可用 %s: %s", asset.id, dir)
		}
		err := filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			if len(entries) >= assetmanifest.MaxEntries {
				return fmt.Errorf("统一清单条目超过上限 %d", assetmanifest.MaxEntries)
			}
			entries = append(entries, assetmanifest.Entry{AssetID: asset.id, Role: "asset", Path: path, Bytes: info.Size()})
			assetCounts[asset.id]++
			return nil
		})
		if err != nil {
			return fmt.Errorf("枚举普通资源 %s 失败: %w", asset.id, err)
		}
		if assetCounts[asset.id] == 0 {
			return fmt.Errorf("普通资源分类为空: %s", asset.id)
		}
	}

	weightCount := 0
	modelsRoot := filepath.Join(root, "models")
	if info, statErr := os.Stat(modelsRoot); statErr == nil && info.IsDir() {
		err = filepath.WalkDir(modelsRoot, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			for _, model := range catalog() {
				if !recognizes(model, path) {
					continue
				}
				info, err := d.Info()
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() || info.Size() <= 0 {
					return nil
				}
				if len(entries) >= assetmanifest.MaxEntries {
					return fmt.Errorf("统一清单条目超过上限 %d", assetmanifest.MaxEntries)
				}
				entries = append(entries, assetmanifest.Entry{ModelID: model.ID, Role: "weight", Path: path, Bytes: info.Size()})
				weightCount++
				return nil
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("枚举模型权重失败: %w", err)
		}
	} else if channel != "admin" {
		return fmt.Errorf("模型权重目录不可用: %s", modelsRoot)
	}
	if channel != "admin" && weightCount == 0 {
		return fmt.Errorf("user/dev 统一清单必须至少包含一个可识别权重: %s", modelsRoot)
	}

	manifest := assetmanifest.Manifest{Schema: 1, GeneratedAt: time.Now().UTC().Format(time.RFC3339), Root: root, Entries: entries}
	if err := assetmanifest.Write(target, manifest); err != nil {
		return fmt.Errorf("写入统一清单失败: %w", err)
	}
	loaded, _, err := assetmanifest.Load(target)
	if err != nil {
		return fmt.Errorf("重新加载统一清单失败: %w", err)
	}
	loadedAssets := map[string]int{}
	loadedWeights := 0
	for _, entry := range loaded.Entries {
		switch entry.Role {
		case "asset":
			loadedAssets[entry.AssetID]++
		case "weight":
			loadedWeights++
		}
	}
	for _, asset := range ordinaryAssets {
		if loadedAssets[asset.id] == 0 {
			return fmt.Errorf("统一清单重新校验缺少资源分类: %s", asset.id)
		}
	}
	if channel != "admin" && loadedWeights == 0 {
		return fmt.Errorf("统一清单重新校验缺少权重")
	}
	fmt.Fprintf(os.Stderr, "已写入 %s（%s 条，%s 字节）\n", target, strconv.Itoa(len(loaded.Entries)), strconv.FormatInt(totalBytes(loaded.Entries), 10))
	return nil
}

func totalBytes(entries []assetmanifest.Entry) int64 {
	var n int64
	for _, e := range entries {
		n += e.Bytes
	}
	return n
}
