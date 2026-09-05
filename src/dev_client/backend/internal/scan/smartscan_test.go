package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseEpisode(t *testing.T) {
	cases := []struct {
		name         string
		wantNum      int
		wantPrefix   string
		wantSuffix   string
	}{
		{"第1集.mp4", 1, "第", "集.mp4"},
		{"捕蟹王第三季-第01集.mp4", 1, "捕蟹王第三季-第", "集.mp4"},
		{"剧名 第 12 话.mkv", 12, "剧名 第 ", " 话.mkv"},
		{"showEP01.mp4", 1, "showEP", ".mp4"}, // 兜底规则:最后一组数字
		{"show EP02.mp4", 2, "show EP", ".mp4"},
		{"剧集[03].mp4", 3, "剧集[", "].mp4"},
		{"name-07.mp4", 7, "name-", ".mp4"},
		{"name_08.mp4", 8, "name_", ".mp4"},
		{"第0集.mp4", 0, "", ""},          // 0 集拒绝
		{"海报.jpg", 0, "", ""},           // 非视频
		{"readme.txt", 0, "", ""},
		{"无数字.mp4", 0, "", ""},
	}
	for _, c := range cases {
		num, pre, suf, ok := parseEpisode(c.name)
		if c.wantNum == 0 {
			if ok {
				t.Fatalf("%s should not parse (got %d %q %q)", c.name, num, pre, suf)
			}
			continue
		}
		if !ok {
			t.Fatalf("%s should parse", c.name)
		}
		if c.wantPrefix == "" && c.wantNum == 0 {
			continue
		}
		if num != c.wantNum || (c.wantPrefix != "" && (pre != c.wantPrefix || suf != c.wantSuffix)) {
			t.Fatalf("%s => num=%d pre=%q suf=%q, want %d %q %q",
				c.name, num, pre, suf, c.wantNum, c.wantPrefix, c.wantSuffix)
		}
	}
}

func TestSmartScan(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"捕蟹王-第1集.mp4", "捕蟹王-第2集.mp4", "捕蟹王-第3集.mp4",
		"另一部剧 EP01.mp4", "另一部剧 EP02.mp4",
		"单集.mp4",        // 单集成组被拒
		"海报.jpg",
	}
	for _, f := range files {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	// 子目录里的同一部剧应并入?——不同目录独立成组
	sub := filepath.Join(dir, "sub")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "捕蟹王-第1集.mp4"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(sub, "捕蟹王-第2集.mp4"), []byte("x"), 0o644)

	cands, err := SmartScan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 3 {
		t.Fatalf("want 3 candidates(捕蟹王x2目录 + 另一部剧), got %d: %+v", len(cands), cands)
	}
	top := cands[0]
	if top.Count != 3 || top.Name != "捕蟹王" {
		t.Fatalf("top candidate = %+v", top)
	}
	if top.Regex != `^捕蟹王-第(\d+)集\.mp4$` {
		t.Fatalf("regex = %q", top.Regex)
	}
	if len(top.Samples) != 3 || top.Samples[0] != "捕蟹王-第1集.mp4" {
		t.Fatalf("samples = %v", top.Samples)
	}
	// 验证生成的正则真的匹配回去
	eps, err := Episodes(dir, top.Regex)
	if err != nil || len(eps) != 3 {
		t.Fatalf("regex should match 3 episodes: %v %v", eps, err)
	}
}
