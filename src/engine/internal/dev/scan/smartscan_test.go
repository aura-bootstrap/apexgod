package scan

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseEpisode(t *testing.T) {
	cases := []struct {
		name       string
		wantNum    int
		wantPrefix string
		wantSuffix string
	}{
		{"第1集.mp4", 1, "第", "集.mp4"},
		{"捕蟹王第三季-第01集.mp4", 1, "捕蟹王第三季-第", "集.mp4"},
		{"剧名 第 12 话.mkv", 12, "剧名 第 ", " 话.mkv"},
		{"showEP01.mp4", 1, "showEP", ".mp4"}, // 兜底规则:最后一组数字
		{"show EP02.mp4", 2, "show EP", ".mp4"},
		{"剧集[03].mp4", 3, "剧集[", "].mp4"},
		{"name-07.mp4", 7, "name-", ".mp4"},
		{"name_08.mp4", 8, "name_", ".mp4"},
		{"第0集.mp4", 0, "", ""}, // 0 集拒绝
		{"海报.jpg", 0, "", ""},  // 非视频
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

func TestSmartScanSkipsOutputWorkDirs(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"重生_第001集.mp4", "重生_第002集.mp4", "重生_第003集.mp4"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	// 默认输出目录:历史成片集数再多也不得成为候选。
	out := filepath.Join(dir, "切片")
	os.MkdirAll(out, 0o755)
	for _, f := range []string{"重生-8-001.mp4", "重生-8-002.mp4", "重生-8-003.mp4", "重生-8-004.mp4"} {
		os.WriteFile(filepath.Join(out, f), []byte("x"), 0o644)
	}
	// 自定义输出目录名:靠高光工作产物标记识别。
	custom := filepath.Join(dir, "我的输出")
	os.MkdirAll(custom, 0o755)
	os.WriteFile(filepath.Join(custom, "highlights.json"), []byte("{}"), 0o644)
	for _, f := range []string{"重生-9-001.mp4", "重生-9-002.mp4"} {
		os.WriteFile(filepath.Join(custom, f), []byte("x"), 0o644)
	}
	// 普通子目录里的素材仍应识别。
	sub := filepath.Join(dir, "素材补充")
	os.MkdirAll(sub, 0o755)
	for _, f := range []string{"番外-01.mp4", "番外-02.mp4"} {
		os.WriteFile(filepath.Join(sub, f), []byte("x"), 0o644)
	}

	cands, err := SmartScan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 {
		t.Fatalf("want 2 candidates(源素材 + 番外), got %d: %+v", len(cands), cands)
	}
	top := cands[0]
	if top.Count != 3 || top.Regex != `^重生_第(\d+)集\.mp4$` {
		t.Fatalf("top candidate = %+v", top)
	}
	for _, c := range cands {
		for _, s := range c.Samples {
			if filepath.Ext(s) == ".mp4" && (len(s) >= 5 && (s[:5] == "重生-8-" || s[:5] == "重生-9-")) {
				t.Fatalf("历史成片混入候选: %+v", c)
			}
		}
	}
	// 源素材根目录本身叫「切片」时不得跳过根。
	rootOut := filepath.Join(t.TempDir(), "切片")
	os.MkdirAll(rootOut, 0o755)
	for _, f := range []string{"剧-01.mp4", "剧-02.mp4"} {
		os.WriteFile(filepath.Join(rootOut, f), []byte("x"), 0o644)
	}
	rootCands, err := SmartScan(rootOut)
	if err != nil || len(rootCands) != 1 {
		t.Fatalf("根目录名为切片时仍应扫描: %+v %v", rootCands, err)
	}
}

func TestSmartScan(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"捕蟹王-第1集.mp4", "捕蟹王-第2集.mp4", "捕蟹王-第3集.mp4",
		"另一部剧 EP01.mp4", "另一部剧 EP02.mp4",
		"单集.mp4", // 单集成组被拒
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
