package deps

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"fengshen-slicer/engine/assetclient"
)

type fakeSubtitleRunner struct {
	output []byte
	err    error
	args   []string
}

func (f *fakeSubtitleRunner) Run(context.Context, []string, string) error { return nil }
func (f *fakeSubtitleRunner) ProbeDuration(context.Context, string) (float64, error) {
	return 0, nil
}
func (f *fakeSubtitleRunner) Output(_ context.Context, args []string) ([]byte, error) {
	f.args = append([]string(nil), args...)
	return f.output, f.err
}

func TestLibASSProbeUsesSharedCapabilityCheck(t *testing.T) {
	runner := &fakeSubtitleRunner{output: []byte("Filters:\n ... ass V->V Render ASS subtitles\n")}
	result := libassRunnerProbe(runner, "test")(context.Background())
	if result.Status != StatusPass {
		t.Fatalf("ass 视频滤镜应通过: %+v", result)
	}
	if !reflect.DeepEqual(runner.args, []string{"-hide_banner", "-filters"}) {
		t.Fatalf("滤镜检查参数错误: %v", runner.args)
	}

	for name, runner := range map[string]*fakeSubtitleRunner{
		"missing filter": {output: []byte(" ... drawtext V->V Draw text\n")},
		"command error":  {err: errors.New("not executable")},
	} {
		t.Run(name, func(t *testing.T) {
			result := libassRunnerProbe(runner, "test")(context.Background())
			if result.Status != StatusFail || strings.TrimSpace(result.Detail) == "" {
				t.Fatalf("libass 不可用必须明确失败: %+v", result)
			}
		})
	}
	if got := libassProbe(nil)(context.Background()); got.Status != StatusFail {
		t.Fatalf("空运行器必须失败: %+v", got)
	}
}

func TestSubtitleFontsProbeResolvesInstalledDefault(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位字幕依赖测试源文件")
	}
	sourceDir := filepath.Join(filepath.Dir(source), "..", "..", "..", "..", "..", "assets", "fonts")
	root := t.TempDir()
	categories := []string{"voices", "fonts", filepath.Join("templates", "template_fusion_metadata"), filepath.Join("templates", "template_fusion_assets"), "runtime_bins"}
	assetIDs := []string{"voices", "fonts", "template_fusion_metadata", "template_fusion_assets", "runtime_bins"}
	entries := make([]assetclient.Entry, 0, len(categories))
	for i, category := range categories {
		path := filepath.Join(root, category)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, assetclient.Entry{AssetID: assetIDs[i], Role: "asset", Path: path})
	}
	for _, name := range []string{"manifest.json", "SourceHanSansCN-Regular.otf"} {
		data, err := os.ReadFile(filepath.Join(sourceDir, name))
		if err != nil {
			t.Fatalf("读取测试字体资源 %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(root, "fonts", name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runtimeManifest := filepath.Join(root, "assets_manifest.json")
	raw, err := json.Marshal(assetclient.Manifest{Schema: 1, Root: root, Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtimeManifest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	assets, err := assetclient.Load(runtimeManifest)
	if err != nil {
		t.Fatalf("运行时资源清单应解析: %v", err)
	}
	result := subtitleFontsProbe(assets, nil)(context.Background())
	if result.Status != StatusPass || !strings.Contains(result.Detail, "SourceHanSansCN-Regular.otf") {
		t.Fatalf("运行时 assets_manifest 到默认字体的链路应通过: %+v", result)
	}
}

func TestSubtitleFontsProbeRejectsUnavailableResources(t *testing.T) {
	for _, tc := range []struct {
		name        string
		assets      assetclient.Assets
		manifestErr error
	}{
		{name: "manifest error", manifestErr: errors.New("missing assets_manifest.json")},
		{name: "missing font directory"},
		{name: "missing font manifest", assets: assetclient.Assets{FontsDir: t.TempDir()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := subtitleFontsProbe(tc.assets, tc.manifestErr)(context.Background())
			if result.Status != StatusFail || strings.TrimSpace(result.Detail) == "" {
				t.Fatalf("字幕字体不可用不能被降级掩盖: %+v", result)
			}
		})
	}
}

func TestProductionRegistryRegistersSubtitleChecks(t *testing.T) {
	registry := NewProductionRegistry(Env{})
	for _, id := range []string{IDLibASS, IDSubtitleFonts} {
		if _, ok := registry.Lookup(id); !ok {
			t.Fatalf("生产注册表缺少字幕依赖项 %s", id)
		}
	}
}
