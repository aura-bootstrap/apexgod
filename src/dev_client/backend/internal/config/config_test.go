package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	a := Default()
	if err := a.Save(p); err != nil {
		t.Fatal(err)
	}
	b, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("round trip mismatch:\n%+v\n%+v", a, b)
	}
}

func TestConcurrencyPersistsAndMigratesLegacyWorkers(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	cfg := Default()
	cfg.Concurrency = ConcurrencyCfg{
		TaskWorkers: 9, VersionWorkers: 8,
		FFmpegDecoderThreads: 7, FFmpegFilterThreads: 6,
		FFmpegFilterComplexThreads: 5, FFmpegEncoderThreads: 4,
	}
	if err := cfg.Save(p); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Concurrency != cfg.Concurrency {
		t.Fatalf("concurrency = %+v, want %+v", loaded.Concurrency, cfg.Concurrency)
	}
	if err := os.WriteFile(p, []byte(`{"workers":4}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	want := DefaultConcurrency()
	want.TaskWorkers = 4
	if loaded.Concurrency != want {
		t.Fatalf("旧配置迁移 = %+v, want %+v", loaded.Concurrency, want)
	}
}

func TestLoadCorruptFallsBack(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	os.WriteFile(p, []byte("{oops"), 0o644)
	cfg, err := Load(p)
	if err == nil {
		t.Fatal("expected error for corrupt json")
	}
	if cfg == nil || cfg.Project == "" {
		t.Fatal("should fall back to default config")
	}
}

func TestLoadMissingFieldsGetDefaults(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	os.WriteFile(p, []byte(`{"project":"测试项目","concat":{"target_length":1200}}`), 0o644)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Project != "测试项目" {
		t.Fatalf("project = %q", cfg.Project)
	}
	// 内部版:文件里的 concat 段照读(全参数本地落盘)
	if cfg.Concat.TargetLength != 1200 {
		t.Fatalf("target_length 应从文件读取,实际 %v", cfg.Concat.TargetLength)
	}
	if cfg.Clip.Mode != "full" || cfg.Encode.Codec != "h264_nvenc" {
		t.Fatal("缺字段应补默认")
	}
}

func TestValidate(t *testing.T) {
	// full() = 本地默认(内部版 Default() 已含全量核心参数,与参考配方一致)
	full := func() *Config { return Default() }
	ok := full()
	if errs := ok.Validate(); len(errs) != 0 {
		t.Fatalf("default config should be valid: %v", errs)
	}
	bad := full()
	bad.EpisodeRegex = `^第\d+集\.mp4$` // 无捕获组
	if errs := bad.Validate(); len(errs) == 0 {
		t.Fatal("regex without capture group should fail")
	}
	bad2 := full()
	bad2.EpisodeRegex = `([`
	if errs := bad2.Validate(); len(errs) == 0 {
		t.Fatal("uncompilable regex should fail")
	}
	bad3 := full()
	bad3.Concat.TargetLength = 500 // >0 且 < target_max 720
	if errs := bad3.Validate(); len(errs) == 0 {
		t.Fatal("target_length < target_max should fail")
	}
	bad3.Concat.TargetLength = 0 // 0 合法（拼全剧）
	if errs := bad3.Validate(); len(errs) != 0 {
		t.Fatalf("target_length=0 should be valid: %v", errs)
	}
	bad4 := full()
	bad4.Params.BarTopAlpha = RangeF{0.6, 0.3}
	if errs := bad4.Validate(); len(errs) == 0 {
		t.Fatal("min>max should fail")
	}
	bad5 := full()
	bad5.Clip.Mode = "bogus"
	if errs := bad5.Validate(); len(errs) == 0 {
		t.Fatal("bad clip mode should fail")
	}
	// 声明时长:默认 10800~25200(伪装 3~7 小时);min>max 报错;上限过大报错
	d := full()
	if d.Params.DeclaredDuration != (RangeF{10800, 25200}) {
		t.Fatalf("declared_duration 默认应为 10800~25200: %v", d.Params.DeclaredDuration)
	}
	d.Params.DeclaredDuration = RangeF{60, 180}
	if errs := d.Validate(); len(errs) != 0 {
		t.Fatalf("declared_duration 60~180 should be valid: %v", errs)
	}
	d.Params.DeclaredDuration = RangeF{180, 60}
	if errs := d.Validate(); len(errs) == 0 {
		t.Fatal("declared_duration min>max should fail")
	}
	d.Params.DeclaredDuration = RangeF{60, 99999}
	if errs := d.Validate(); len(errs) == 0 {
		t.Fatal("declared_duration 上限过大 should fail")
	}
	// 噪点强度:默认 1~3;min>max 报错;上限硬顶 8;{0,0} 合法(全局关闭)
	n := full()
	if n.Params.NoiseStrength != (RangeF{1, 3}) {
		t.Fatalf("noise_strength 默认应为 1~3: %v", n.Params.NoiseStrength)
	}
	n.Params.NoiseStrength = RangeF{5, 2}
	if errs := n.Validate(); len(errs) == 0 {
		t.Fatal("noise_strength min>max should fail")
	}
	n.Params.NoiseStrength = RangeF{1, 9}
	if errs := n.Validate(); len(errs) == 0 {
		t.Fatal("noise_strength 超硬顶 8 should fail")
	}
	n.Params.NoiseStrength = RangeF{0, 0}
	if errs := n.Validate(); len(errs) != 0 {
		t.Fatalf("noise_strength {0,0} 关闭应合法: %v", errs)
	}
	// 噪点三成分:默认 1~4/0.10~0.16/1e-4~3e-4;{0,0} 合法(内置默认兜底);越界报错
	if n.Params.NoiseTemporalBucket != (RangeF{1, 4}) ||
		n.Params.NoiseLowfreqShare != (RangeF{0.10, 0.16}) ||
		n.Params.NoiseHotDensity != (RangeF{0.0001, 0.0003}) {
		t.Fatalf("三成分默认应为 1~4/0.10~0.16/1e-4~3e-4: %v %v %v",
			n.Params.NoiseTemporalBucket, n.Params.NoiseLowfreqShare, n.Params.NoiseHotDensity)
	}
	n.Params.NoiseTemporalBucket = RangeF{0, 0}
	n.Params.NoiseLowfreqShare = RangeF{0, 0}
	n.Params.NoiseHotDensity = RangeF{0, 0}
	if errs := n.Validate(); len(errs) != 0 {
		t.Fatalf("三成分 {0,0} 兜底应合法: %v", errs)
	}
	n.Params.NoiseTemporalBucket = RangeF{1, 9}
	if errs := n.Validate(); len(errs) == 0 {
		t.Fatal("noise_temporal_bucket 超硬顶 8 should fail")
	}
	n.Params.NoiseTemporalBucket = RangeF{3, 1}
	if errs := n.Validate(); len(errs) == 0 {
		t.Fatal("noise_temporal_bucket min>max should fail")
	}
	n.Params.NoiseTemporalBucket = RangeF{1, 4}
	n.Params.NoiseLowfreqShare = RangeF{0, 0.6}
	if errs := n.Validate(); len(errs) == 0 {
		t.Fatal("noise_lowfreq_share 超 0.5 should fail")
	}
	n.Params.NoiseLowfreqShare = RangeF{0.10, 0.16}
	n.Params.NoiseHotDensity = RangeF{0, 0.002}
	if errs := n.Validate(); len(errs) == 0 {
		t.Fatal("noise_hot_density 超 0.001 should fail")
	}
	n.Params.NoiseHotDensity = RangeF{0.0001, 0.0003}
	if errs := n.Validate(); len(errs) != 0 {
		t.Fatalf("恢复合法值后应通过: %v", errs)
	}
	// 三组核心参数全零(如手工清空)时跳过核心校验:非核心字段仍照常校验
	bare := Default()
	bare.Concat = ConcatCfg{}
	bare.Clip = ClipCfg{}
	bare.Params = ParamsCfg{}
	if !bare.CoreEmpty() {
		t.Fatal("清零后 CoreEmpty 应为真")
	}
	if errs := bare.Validate(); len(errs) != 0 {
		t.Fatalf("空核配置应通过校验(核心组跳过): %v", errs)
	}
	bare.SrcDir = ""
	if errs := bare.Validate(); len(errs) == 0 {
		t.Fatal("空核时 src_dir 为空仍应报错")
	}
}

func TestRenderOutName(t *testing.T) {
	cases := []struct {
		tmpl   string
		prefix string
		task   string
		seq    int
		want   string
	}{
		{"捕蟹王-{prefix}{seq:03d}.mp4", "xx", "7", 7, "捕蟹王-xx007.mp4"},
		{"{prefix}-{seq}.mp4", "yy", "7", 42, "yy-42.mp4"},
		{"plain.mp4", "zz", "7", 1, "plain.mp4"},
		{"v{seq:02d}-{prefix}-{seq:04d}", "ab", "7", 3, "v03-ab-0003"},
		// {task}=批次号(任务 ID):默认模板形态 <项目名>-{task}-{seq:03d}.mp4
		{"捕蟹王-{task}-{seq:03d}.mp4", "", "36", 1, "捕蟹王-36-001.mp4"},
		{"{task}-{seq}.mp4", "", "125", 9, "125-9.mp4"},
		{"a{task}b{task}c", "", "3", 1, "a3b3c"},        // 多处 {task} 全部替换
		{"捕蟹王-{seq:03d}.mp4", "", "", 5, "捕蟹王-005.mp4"}, // 旧模板无 {task} 不受影响
	}
	for _, c := range cases {
		got, err := RenderOutName(c.tmpl, c.prefix, c.task, c.seq)
		if err != nil {
			t.Fatalf("%s: %v", c.tmpl, err)
		}
		if got != c.want {
			t.Fatalf("%s => %q, want %q", c.tmpl, got, c.want)
		}
	}
	if _, err := RenderOutName("{unknown}", "x", "1", 1); err == nil {
		t.Fatal("unknown placeholder should error")
	}
	if _, err := RenderOutName("{seq:0xd}", "x", "1", 1); err == nil {
		t.Fatal("bad width should error")
	}
}

func TestOutNameFromProject(t *testing.T) {
	cases := []struct{ in, want string }{
		{"捕蟹王", "捕蟹王-{task}-{seq:03d}.mp4"},
		{"第1季：终章", "第1季：终章-{task}-{seq:03d}.mp4"},                  // 全角冒号是合法文件名字符,保留
		{`a/b\c:d*e?f"g<h>i|j`, "abcdefghij-{task}-{seq:03d}.mp4"}, // 半角非法字符剔除
		{"  spaced  ", "spaced-{task}-{seq:03d}.mp4"},              // 首尾空格修剪
		{"..", "切片-{task}-{seq:03d}.mp4"},                          // 修剪后为空 -> 兜底
		{"", "切片-{task}-{seq:03d}.mp4"},                            // 空项目名兜底
	}
	for _, c := range cases {
		if got := OutNameFromProject(c.in); got != c.want {
			t.Fatalf("OutNameFromProject(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// 任务 7.5:MergeCore 覆盖优先级 —— core 三组整体替换 local,其余字段原样保留
func TestMergeCorePriority(t *testing.T) {
	local := Default()
	local.Project = "本地项目"
	local.Concurrency.TaskWorkers = 7
	// 模拟残留(正常路径为零值):core 必须整体覆盖,不是逐字段合并
	local.Concat.TargetLength = 12345
	core := DefaultCoreProfile()
	core.Concat.TargetLength = 1500
	m := MergeCore(local, core)
	if m.Concat.TargetLength != 1500 || m.Clip.Mode != "full" {
		t.Fatalf("core 未覆盖: %+v", m.Concat)
	}
	if m.Project != "本地项目" || m.Concurrency.TaskWorkers != 7 || m.Encode.Codec != "h264_nvenc" {
		t.Fatal("非秘方字段应原样保留")
	}
	// 不改动入参(值拷贝)
	if local.Concat.TargetLength != 12345 {
		t.Fatal("MergeCore 不应改动 local 入参")
	}
}

// 内部版:Default() 自带全量核心参数(与参考配方一致),CoreEmpty 为假
func TestDefaultHasCore(t *testing.T) {
	d := Default()
	if d.CoreEmpty() {
		t.Fatal("Default() 应含全量核心参数")
	}
	if d.Clip.TargetMin != 600 || d.Clip.TargetMax != 720 ||
		d.Params.DeclaredDuration != (RangeF{10800, 25200}) {
		t.Fatal("Default() 核心参数应等于参考配方默认值")
	}
	if reflect.ValueOf(*DefaultCoreProfile()).IsZero() {
		t.Fatal("DefaultCoreProfile() 不应全零")
	}
}

// 旧色带字段(band_enable/bar_alpha/bar_height)迁移为上下独立字段,幂等
func TestMigrateLegacyBandParams(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"params":{"band_enable":false,"bar_alpha":{"min":0.2,"max":0.4},"bar_height":{"min":20,"max":30}}}`), 0o644)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Params.BandTopEnable || cfg.Params.BandBottomEnable {
		t.Fatal("band_enable=false 应迁移为上下开关均 false")
	}
	if cfg.Params.BarTopAlpha != (RangeF{0.2, 0.4}) || cfg.Params.BarBottomAlpha != (RangeF{0.2, 0.4}) {
		t.Fatalf("bar_alpha 应迁移为上下同值: %+v %+v", cfg.Params.BarTopAlpha, cfg.Params.BarBottomAlpha)
	}
	if cfg.Params.BarTopHeight != (RangeF{20, 30}) || cfg.Params.BarBottomHeight != (RangeF{20, 30}) {
		t.Fatalf("bar_height 应迁移为上下同值: %+v %+v", cfg.Params.BarTopHeight, cfg.Params.BarBottomHeight)
	}
	if cfg.Params.BarTopHeightAuto || cfg.Params.BarBottomHeightAuto {
		t.Fatal("迁移后厚度模式应为手动")
	}
	// 幂等:再 Load 一次结果一致
	if err := cfg.Save(p); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, cfg2) {
		t.Fatal("迁移应幂等")
	}
	// 新字段优先:新旧并存时不覆盖新值
	os.WriteFile(p, []byte(`{"params":{"band_enable":false,"band_top_enable":true}}`), 0o644)
	cfg3, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg3.Params.BandTopEnable || cfg3.Params.BandBottomEnable {
		t.Fatalf("新旧并存时新字段优先: top=%v bottom=%v", cfg3.Params.BandTopEnable, cfg3.Params.BandBottomEnable)
	}
}

func TestMigrateLayerToggles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	// 旧配置(无层开关):上标题=上色带、下滚动=下色带,上滚动/下标题默认关
	os.WriteFile(p, []byte(`{"params":{"band_top_enable":false,"band_bottom_enable":true}}`), 0o644)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Params.TopTitleEnable || !cfg.Params.BottomScrollEnable ||
		cfg.Params.TopScrollEnable || cfg.Params.BottomTitleEnable {
		t.Fatalf("旧配置应派生 上标题=false/下滚动=true/其余关: %+v", cfg.Params)
	}
	// 幂等:Save+Load 结果一致
	if err := cfg.Save(p); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, cfg2) {
		t.Fatal("层开关迁移应幂等")
	}
	// 任一新开关已存在则不派生:显式 false 不被 band 值覆盖
	os.WriteFile(p, []byte(`{"params":{"band_top_enable":true,"top_title_enable":false}}`), 0o644)
	cfg3, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg3.Params.TopTitleEnable {
		t.Fatal("新开关显式 false 不应被 band_top_enable=true 派生覆盖")
	}
}

func TestValidateBandFields(t *testing.T) {
	// 手动厚度越界报错;自动模式跳过厚度边界;关闭的色带不校验
	c := Default()
	c.Params.BarTopHeight = RangeF{2, 500}
	if errs := c.Validate(); len(errs) == 0 {
		t.Fatal("手动厚度越界应报错")
	}
	c.Params.BarTopHeightAuto = true
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("自动厚度模式应跳过手动边界: %v", errs)
	}
	c.Params.BarTopHeightAuto = false
	c.Params.BandTopEnable = false
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("色带关闭后不再校验其区间: %v", errs)
	}
	// 透明度越界
	c2 := Default()
	c2.Params.BarBottomAlpha = RangeF{0.1, 1.5}
	if errs := c2.Validate(); len(errs) == 0 {
		t.Fatal("透明度越界应报错")
	}
	// 描边越界
	c3 := Default()
	c3.Params.TopFontStroke = RangeF{0, 9}
	if errs := c3.Validate(); len(errs) == 0 {
		t.Fatal("描边越界应报错")
	}
	// 字体文件名含路径
	c4 := Default()
	c4.Params.TopFontFile = `..\evil.ttf`
	if errs := c4.Validate(); len(errs) == 0 {
		t.Fatal("字体文件名含路径应报错")
	}
	c4.Params.TopFontFile = "simhei.ttf"
	if errs := c4.Validate(); len(errs) != 0 {
		t.Fatalf("合法字体文件名应通过: %v", errs)
	}
	// 色带全关:颜色库/文案库允许为空
	c5 := Default()
	c5.Params.BandTopEnable = false
	c5.Params.BandBottomEnable = false
	c5.Colors.BarTop = nil
	c5.Colors.BarBottom = nil
	c5.Colors.TopFont = nil
	c5.Colors.ScrollFont = nil
	c5.Texts.Top = nil
	c5.Texts.Scroll = nil
	if errs := c5.Validate(); len(errs) != 0 {
		t.Fatalf("色带全关时库可为空: %v", errs)
	}
}
