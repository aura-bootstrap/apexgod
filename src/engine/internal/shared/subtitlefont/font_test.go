package subtitlefont

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/shared/textimg"
)

const testSystemFont = `C:\Windows\Fonts\msyh.ttc`

func installTestFont(t *testing.T, digest string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	data, err := os.ReadFile(testSystemFont)
	if err != nil {
		t.Fatalf("测试字体不可用: %v", err)
	}
	fontsDir := filepath.Join(dir, "fonts")
	if err := os.Mkdir(fontsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fontsDir, "test.ttc"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if digest == "actual" {
		sum := sha256.Sum256(data)
		digest = hex.EncodeToString(sum[:])
	}
	manifest := map[string]any{"fonts": []map[string]any{{
		"id": "test.ttc", "file": "test.ttc", "sha256": digest, "subfont": 0,
	}}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return manifestPath, fontsDir
}

func TestResolveVerifiesDigestAndLoadsTTC(t *testing.T) {
	manifest, fonts := installTestFont(t, "actual")
	asset, err := Resolve(manifest, fonts, "test.ttc")
	if err != nil {
		t.Fatal(err)
	}
	if asset.Font == nil || asset.Family == "" || len(asset.SHA256) != 64 {
		t.Fatalf("字体解析不完整: %+v", asset)
	}
	if err := RequireGlyphs(asset, []string{"简体繁體 ABC 123"}); err != nil {
		t.Fatal(err)
	}
}

func TestResolveFamilyFileUsesInternalOpenTypeNames(t *testing.T) {
	manifest, fonts := installTestFont(t, "actual")
	asset, err := Resolve(manifest, fonts, "test.ttc")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	path, err := ResolveFamilyFile(fonts, asset.Family)
	if err != nil || filepath.Base(path) != "test.ttc" {
		t.Fatalf("按内部字体族解析 = %q, %v (family %q)", path, err, asset.Family)
	}
	if _, err := ResolveFamilyFile(fonts, "不存在的字体族"); err == nil {
		t.Fatal("未知字体族未失败")
	}
}

func TestResolveRejectsDigestTraversalAndUnknownID(t *testing.T) {
	manifest, fonts := installTestFont(t, strings.Repeat("0", 64))
	if _, err := Resolve(manifest, fonts, "test.ttc"); err == nil || !strings.Contains(err.Error(), "摘要") {
		t.Fatalf("摘要不符必须失败: %v", err)
	}
	for _, id := range []string{"missing.ttc", "../test.ttc", ""} {
		if _, err := Resolve(manifest, fonts, id); err == nil {
			t.Fatalf("非法或未知字体 %q 未失败", id)
		}
	}
}

func TestResolveRejectsMissingSizeMismatchAndCorruption(t *testing.T) {
	t.Run("缺失", func(t *testing.T) {
		manifest, fonts := installTestFont(t, "actual")
		if err := os.Remove(filepath.Join(fonts, "test.ttc")); err != nil {
			t.Fatal(err)
		}
		if _, err := Resolve(manifest, fonts, "test.ttc"); err == nil || !strings.Contains(err.Error(), "文件缺失") {
			t.Fatalf("字体缺失必须失败: %v", err)
		}
	})
	t.Run("大小不符", func(t *testing.T) {
		manifest, fonts := installTestFont(t, "actual")
		data, err := os.ReadFile(filepath.Join(fonts, "test.ttc"))
		if err != nil {
			t.Fatal(err)
		}
		var doc manifestDocument
		raw, err := os.ReadFile(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		doc.Fonts[0].Bytes = int64(len(data) + 1)
		raw, err = json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Resolve(manifest, fonts, "test.ttc"); err == nil || !strings.Contains(err.Error(), "大小不符") {
			t.Fatalf("字体大小不符必须失败: %v", err)
		}
	})
	t.Run("内容损坏", func(t *testing.T) {
		manifest, fonts := installTestFont(t, "actual")
		data := []byte("not-an-opentype-font")
		digest := sha256.Sum256(data)
		raw, err := json.Marshal(manifestDocument{Fonts: []manifestEntry{{
			ID: "test.ttc", File: "test.ttc", SHA256: hex.EncodeToString(digest[:]), Bytes: int64(len(data)),
		}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fonts, "test.ttc"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Resolve(manifest, fonts, "test.ttc"); err == nil || !strings.Contains(err.Error(), "无法加载") {
			t.Fatalf("损坏字体必须失败: %v", err)
		}
	})
}

func TestRequireGlyphsReportsMissingRunes(t *testing.T) {
	manifest, fonts := installTestFont(t, "actual")
	asset, err := Resolve(manifest, fonts, "test.ttc")
	if err != nil {
		t.Fatal(err)
	}
	err = RequireGlyphs(asset, []string{"正常文本\uE000", "\uE001\uE000"})
	if err == nil || !strings.Contains(err.Error(), "\uE000") || !strings.Contains(err.Error(), "\uE001") {
		t.Fatalf("缺字集合报告不完整: %v", err)
	}
}

func TestMissingGlyphsIsDeterministic(t *testing.T) {
	manifest, fonts := installTestFont(t, "actual")
	asset, err := Resolve(manifest, fonts, "test.ttc")
	if err != nil {
		t.Fatal(err)
	}
	missing := MissingGlyphs(asset, "AB\uE000A\uE000")
	if len(missing) != 1 || missing[0] != '\uE000' {
		t.Fatalf("缺字结果错误: %U", missing)
	}
}

func TestLayoutWrapsAndRejectsOverflow(t *testing.T) {
	face, err := textimg.LoadFace(testSystemFont, 32)
	if err != nil {
		t.Fatal(err)
	}
	defer face.Close()
	layout, err := LayoutText(face, "第一行需要自动换行\nsecond line", 180, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(layout.Lines) < 3 || layout.Width > 180 || layout.LineHeight <= 0 {
		t.Fatalf("排版结果错误: %+v", layout)
	}
	if _, err := LayoutText(face, "一二三四五六七八九十", 60, 1); err == nil {
		t.Fatal("超过行数上限未失败")
	}
}

func TestListAndAutomaticLayout(t *testing.T) {
	manifest, fonts := installTestFont(t, "actual")
	infos, err := List(manifest)
	if err != nil || len(infos) != 1 || infos[0].ID != "test.ttc" {
		t.Fatalf("字体清单错误: %+v %v", infos, err)
	}
	asset, err := Resolve(manifest, fonts, "test.ttc")
	if err != nil {
		t.Fatal(err)
	}
	style := DefaultStyle()
	style.FontID = asset.ID
	style.FontSize = 0
	layout, err := LayoutSubtitle(asset, "自动字号与保留区测试", 1280, 720, style, []ReservedArea{{Top: 620, Bottom: 720}})
	if err != nil {
		t.Fatal(err)
	}
	if style.EffectiveSize(1280, 720) <= 0 || layout.Bottom >= 620 {
		t.Fatalf("自动布局侵入保留区: %+v", layout)
	}
}

func TestSimplifiedAndTraditionalRasterization(t *testing.T) {
	for _, text := range []string{"简体字幕测试", "繁體字幕測試"} {
		path := filepath.Join(t.TempDir(), "glyph.png")
		w, h, err := textimg.Render(text, 42, textimg.ParseColor("white"), testSystemFont, path, false, 1)
		if err != nil || w <= 12 || h <= 12 {
			t.Fatalf("栅格化 %q 失败: %d %d %v", text, w, h, err)
		}
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(file)
		_ = file.Close()
		if err != nil {
			t.Fatal(err)
		}
		nonTransparent := 0
		for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
			for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
				_, _, _, alpha := img.At(x, y).RGBA()
				if alpha > 0 {
					nonTransparent++
				}
			}
		}
		if nonTransparent < 100 {
			t.Fatalf("栅格化 %q 没有足够墨迹: %d", text, nonTransparent)
		}
	}
}

func TestBundledFontSimplifiedTraditionalGolden(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位字体测试源文件")
	}
	fontPath := filepath.Join(filepath.Dir(source), "..", "..", "..", "..", "..", "assets", "fonts", "SourceHanSansCN-Regular.otf")
	golden := map[string]string{
		"简体字幕测试": "0c7aeee50edbf8ae4d62ff3a3c7fae2e77015c5b17f6ab6068c1a791b6c619e3",
		"繁體字幕測試": "43dce4867a8803f6edd45d85594a0f503f6da20777fb886f119e3f7c6d560aa4",
	}
	for text, expected := range golden {
		path := filepath.Join(t.TempDir(), "golden.png")
		width, height, err := textimg.Render(text, 42, textimg.ParseColor("white"), fontPath, path, false, 1)
		if err != nil || width <= 12 || height <= 12 {
			t.Fatalf("随包字体栅格化 %q 失败: %d %d %v", text, width, height, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Errorf("随包字体黄金图像 %q 不符: got %s want %s", text, actual, expected)
		}
	}
}

func TestBundledFontsResolve(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位字体测试源文件")
	}
	fontsDir := filepath.Join(filepath.Dir(source), "..", "..", "..", "..", "..", "assets", "fonts")
	manifestPath := filepath.Join(fontsDir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc manifestDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	legacyFamilies := map[string]string{
		"OPPOSans-R.ttf":     "OPPOSans R",
		"OPPOSans-B.ttf":     "OPPOSans B",
		"杨任东竹石体-Regular.ttf": "YRDZST",
	}
	for _, entry := range doc.Fonts {
		t.Run(entry.File, func(t *testing.T) {
			asset, err := Resolve(manifestPath, fontsDir, entry.File)
			if err != nil {
				t.Fatal(err)
			}
			if asset.Family == "" || asset.Font == nil {
				t.Fatalf("字体解析不完整: %+v", asset)
			}
			if expected := legacyFamilies[entry.File]; expected != "" && asset.Family != expected {
				t.Fatalf("legacy 字族 = %q，应为 %q", asset.Family, expected)
			}
			resolved, err := ResolveFaceFile(fontsDir, asset.Family, asset.Bold)
			if err != nil || filepath.Base(resolved) != entry.File {
				t.Fatalf("字体自身回解 = %q, %v (family %q bold %v)", resolved, err, asset.Family, asset.Bold)
			}
			if err := RequireGlyphs(asset, []string{"简体字幕测试 ABC 123"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStyleValidation(t *testing.T) {
	style := DefaultStyle()
	if err := style.Validate(); err != nil {
		t.Fatal(err)
	}
	style.MaxLines = 0
	if err := style.Validate(); err == nil {
		t.Fatal("非法行数未失败")
	}
	style = DefaultStyle()
	style.FontID = "../font.ttf"
	if err := style.Validate(); err == nil {
		t.Fatal("路径穿越字体 ID 未失败")
	}
}
