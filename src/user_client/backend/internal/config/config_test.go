package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestConcurrencyIsServerManaged(t *testing.T) {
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
	if cfg.Concurrency.TaskWorkers != 9 {
		t.Fatal("Save 不应修改调用方配置")
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Concurrency != (ConcurrencyCfg{}) {
		t.Fatalf("本地 concurrency 应剥离: %+v", loaded.Concurrency)
	}
	if err := os.WriteFile(p, []byte(`{"workers":4}`), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Concurrency != (ConcurrencyCfg{}) {
		t.Fatalf("旧本地 workers 不应采信: %+v", loaded.Concurrency)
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
	// 文件里残留的 concat 段一律剥除归零(秘方不读本地产物)
	if cfg.Concat.TargetLength != 0 {
		t.Fatalf("target_length 应被剥除归零,实际 %v", cfg.Concat.TargetLength)
	}
	if cfg.Clip.Mode != "" || cfg.Encode.Codec != "h264_nvenc" {
		t.Fatal("秘方组应归零,其余缺字段补默认")
	}
	if cfg.Clip.TargetMin != 600 || cfg.Clip.TargetMax != 720 {
		t.Fatalf("截取区间应补出厂默认: %+v", cfg.Clip)
	}
}

func TestValidate(t *testing.T) {
	// full() = 本地默认 + 参考配方核心组(模拟 verify-task 下发后 MergeCore 的完整配置)
	full := func() *Config { return MergeCore(Default(), DefaultCoreProfile()) }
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
	// 三组秘方全零(未 verify-task 的本地配置)时跳过秘方校验:非秘方字段仍照常校验
	bare := Default()
	if !bare.CoreEmpty() {
		t.Fatal("Default() 三组秘方应为零值")
	}
	if errs := bare.Validate(); len(errs) != 0 {
		t.Fatalf("空核默认配置应通过校验(秘方组跳过): %v", errs)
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
	local.Concurrency = DefaultConcurrency()
	local.Concurrency.TaskWorkers = 7
	// 模拟残留(正常路径为零值):core 必须整体覆盖,不是逐字段合并
	local.Concat.TargetLength = 12345
	local.Params.BandTopEnable = false
	local.Params.BandBottomEnable = false
	local.Params.HueMax = 99
	local.Clip.TargetMin, local.Clip.TargetMax = 300, 400
	core := DefaultCoreProfile()
	core.Concurrency.TaskWorkers = 5
	core.Concurrency.VersionWorkers = 3
	core.Concat.TargetLength = 1500
	core.Params.BandTopEnable = true
	core.Params.BandBottomEnable = true
	m := MergeCore(local, core)
	if m.Concat.TargetLength != 1500 || m.Clip.Mode != "full" {
		t.Fatalf("core 未覆盖: %+v", m.Concat)
	}
	if m.Concurrency != core.Concurrency {
		t.Fatalf("并发参数应由服务器覆盖: got %+v, want %+v", m.Concurrency, core.Concurrency)
	}
	if m.Clip.TargetMin != 300 || m.Clip.TargetMax != 400 || m.Clip.HeadTrimMax != 1.5 {
		t.Fatalf("截取区间应本地优先,其余 clip 字段取服务器值: %+v", m.Clip)
	}
	if m.Params.BandTopEnable || m.Params.BandBottomEnable || m.Params.HueMax != core.Params.HueMax {
		t.Fatalf("params 应仅保留本地上下色带开关,其余采用服务器值: %+v", m.Params)
	}
	if m.Project != "本地项目" || m.Encode.Codec != "h264_nvenc" {
		t.Fatal("非托管字段应原样保留")
	}
	// 不改动入参(值拷贝)
	if local.Concat.TargetLength != 12345 {
		t.Fatal("MergeCore 不应改动 local 入参")
	}
}

// 界面开启机制:LocalOverrideSections 里的核心节 = 本地管理,
// MergeCore 保留本地值覆盖远端下发;Load/StripCore 不剥离;ZeroizeCore 不清零。
func TestLocalOverrideSections(t *testing.T) {
	// 临时把 concat 设为本地管理(模拟界面开启拼接页),测试后还原
	LocalOverrideSections["concat"] = true
	defer delete(LocalOverrideSections, "concat")

	local := Default()
	local.Concat.TargetLength = 12345 // 本地值(界面开启后从 config.json 读入)
	core := DefaultCoreProfile()
	core.Concat.TargetLength = 1500
	m := MergeCore(local, core)
	if m.Concat.TargetLength != 12345 {
		t.Fatalf("本地管理的 concat 应保留本地值覆盖远端: %+v", m.Concat)
	}
	if m.Clip.Mode != "full" { // 未开启的节仍由服务端下发覆盖
		t.Fatalf("托管节应被 core 覆盖: %+v", m.Clip)
	}

	// StripCoreJSON 不剥本地管理节,params 仅保留本地色带开关
	raw := []byte(`{"project":"x","concat":{"target_length":1200},"params":{"hue_max":9}}`)
	out, err := StripCoreJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"concat"`) {
		t.Fatalf("本地管理节不应剥离: %s", out)
	}
	if !strings.Contains(string(out), `"params":{"band_bottom_enable":true,"band_top_enable":true,"bottom_scroll_enable":true,"bottom_title_enable":false,"top_scroll_enable":false,"top_title_enable":true}`) || strings.Contains(string(out), `"hue_max"`) {
		t.Fatalf("params 应只保留默认开启的色带与文本层开关: %s", out)
	}

	// Load 不归零本地管理节,params 只保留本地色带开关
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	os.WriteFile(p, raw, 0o644)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Concat.TargetLength != 1200 {
		t.Fatalf("本地管理节应从 config.json 读入: %+v", cfg.Concat)
	}
	if !reflect.DeepEqual(cfg.Params, ParamsCfg{BandTopEnable: true, BandBottomEnable: true, TopTitleEnable: true, BottomScrollEnable: true}) {
		t.Fatalf("params 应只保留默认开启的色带与文本层开关: %+v", cfg.Params)
	}

	// ZeroizeCore 不清本地管理节和本地色带开关
	m.ZeroizeCore()
	if m.Concat.TargetLength != 12345 {
		t.Fatal("本地管理节不应清零")
	}
	if !reflect.DeepEqual(m.Params, ParamsCfg{BandTopEnable: true, BandBottomEnable: true, TopTitleEnable: true, BottomScrollEnable: true}) ||
		m.Clip.TargetMin != 600 || m.Clip.TargetMax != 720 || m.Clip.Mode != "" {
		t.Fatal("托管秘方应清零,本地色带/文本层开关与截取区间应保留")
	}
}

// 截取区间(target_min/target_max)本地优先:合并覆盖服务器同名字段,
// 零值(旧任务快照)不覆盖,落盘仅保留区间两键。
func TestClipRangeLocalPriority(t *testing.T) {
	local := Default()
	local.Clip.TargetMin, local.Clip.TargetMax = 300, 400
	core := DefaultCoreProfile()
	m := MergeCore(local, core)
	if m.Clip.TargetMin != 300 || m.Clip.TargetMax != 400 || m.Clip.Mode != "full" || m.Clip.HeadTrimMax != 1.5 {
		t.Fatalf("截取区间应本地优先,其余 clip 字段取服务器值: %+v", m.Clip)
	}
	zero := Default()
	zero.Clip.TargetMin, zero.Clip.TargetMax = 0, 0
	m2 := MergeCore(zero, core)
	if m2.Clip.TargetMin != 600 || m2.Clip.TargetMax != 720 {
		t.Fatalf("零值区间不应覆盖服务器值: %+v", m2.Clip)
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := m.Save(p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), `"clip":{"target_max":400,"target_min":300}`) ||
		strings.Contains(string(raw), `"head_trim_max"`) {
		t.Fatalf("落盘 clip 应仅含截取区间: %s", raw)
	}
}

func TestBandEnablePersistence(t *testing.T) {
	cfg := MergeCore(Default(), DefaultCoreProfile())
	cfg.Params.BandBottomEnable = false
	p := filepath.Join(t.TempDir(), "config.json")
	if err := cfg.Save(p); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"params":{"band_bottom_enable":false,"band_top_enable":true,"bottom_scroll_enable":true,"bottom_title_enable":false,"top_scroll_enable":false,"top_title_enable":true}`) || strings.Contains(text, `"hue_max"`) {
		t.Fatalf("落盘 params 应只含色带与文本层开关: %s", text)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Params.BandBottomEnable || !loaded.Params.BandTopEnable || !loaded.CoreEmpty() {
		t.Fatalf("开关应往返且不应被视为已加载服务端秘方: %+v", loaded.Params)
	}
}

// 旧字段迁移:config.json/快照里的 band_enable 拆为上下开关同值;新字段并存时优先。
func TestMigrateLegacyBandParams(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"params":{"band_enable":false}}`), 0o644)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Params.BandTopEnable || cfg.Params.BandBottomEnable {
		t.Fatal("band_enable=false 应迁移为上下开关均 false")
	}
	// 幂等:再 Save+Load 一次结果一致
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
	// StripCoreJSON(快照路径)同样迁移旧键
	out, err := StripCoreJSON([]byte(`{"params":{"band_enable":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"band_bottom_enable":false`) || strings.Contains(string(out), `"band_enable"`) {
		t.Fatalf("快照应迁移旧 band_enable 键: %s", out)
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
	// StripCoreJSON(快照路径)同样派生层开关键
	out, err := StripCoreJSON([]byte(`{"params":{"band_top_enable":false}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"top_title_enable":false`) ||
		!strings.Contains(string(out), `"bottom_scroll_enable":true`) {
		t.Fatalf("快照应派生层开关键: %s", out)
	}
}

func TestValidateBandFields(t *testing.T) {
	full := func() *Config { return MergeCore(Default(), DefaultCoreProfile()) }
	// 手动厚度越界报错;自动模式跳过厚度边界;关闭的色带不校验
	c := full()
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
	c2 := full()
	c2.Params.BarBottomAlpha = RangeF{0.1, 1.5}
	if errs := c2.Validate(); len(errs) == 0 {
		t.Fatal("透明度越界应报错")
	}
	// 描边越界
	c3 := full()
	c3.Params.TopFontStroke = RangeF{0, 9}
	if errs := c3.Validate(); len(errs) == 0 {
		t.Fatal("描边越界应报错")
	}
	// 字体文件名含路径
	c4 := full()
	c4.Params.TopFontFile = `..\evil.ttf`
	if errs := c4.Validate(); len(errs) == 0 {
		t.Fatal("字体文件名含路径应报错")
	}
	c4.Params.TopFontFile = "simhei.ttf"
	if errs := c4.Validate(); len(errs) != 0 {
		t.Fatalf("合法字体文件名应通过: %v", errs)
	}
	// 色带全关:颜色库/文案库允许为空
	c5 := full()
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

// 普通下发节(encode/colors/texts,非秘方):界面关闭=下发覆盖本地;界面开启(colors/texts)
// =本地为准;下发零值(旧版三段 payload 未含该节)=保留本地兜底。
func TestMergeCoreDeliveredSections(t *testing.T) {
	local := Default() // 本地 encode/colors/texts 均有默认值
	core := DefaultCoreProfile()
	core.Encode.Codec = "libx264"                // 远端改编码器
	core.Colors.BarTop = []string{"0x123456"}    // 远端改色带(本地界面开启,应被忽略)
	core.Colors.BarBottom = []string{"0x654321"} // 同上
	core.Texts.Top = []string{"远端文案"}            // 同上
	m := MergeCore(local, core)
	if m.Encode.Codec != "libx264" {
		t.Fatalf("encode 界面关闭,下发应覆盖本地: %+v", m.Encode)
	}
	if m.Colors.BarTop[0] != "0x00FF00" || m.Colors.BarBottom[0] != "0x00FF00" || m.Texts.Top[0] != "[爆] 高能名场面" {
		t.Fatalf("colors/texts 界面开启,本地应覆盖下发: %+v", m.Colors)
	}

	// 旧版三段 payload(无 encode/colors/texts 节,零值)→ 保留本地兜底
	core2 := &CoreProfile{Concat: core.Concat, Clip: core.Clip, Params: core.Params}
	m2 := MergeCore(local, core2)
	if m2.Encode.Codec != "h264_nvenc" || len(m2.Colors.BarTop) != 6 || len(m2.Colors.BarBottom) != 6 || len(m2.Texts.Top) != 15 {
		t.Fatalf("下发零值节应保留本地: %+v", m2.Encode)
	}

	// 若将来 encode 页开启(本地管理),下发非零也不覆盖
	LocalOverrideSections["encode"] = true
	defer delete(LocalOverrideSections, "encode")
	m3 := MergeCore(local, core)
	if m3.Encode.Codec != "h264_nvenc" {
		t.Fatalf("encode 本地管理时应保留本地值: %+v", m3.Encode)
	}
}

// 任务 7.5:Default() 无秘方(反射断言三组全零),DefaultCoreProfile() 非零
func TestDefaultHasNoCore(t *testing.T) {
	if !Default().CoreEmpty() {
		t.Fatal("Default() 三组秘方必须全零")
	}
	if reflect.ValueOf(*DefaultCoreProfile()).IsZero() {
		t.Fatal("DefaultCoreProfile() 不应全零")
	}
}

// 任务 7.5:StripCoreSections 启动迁移 —— 剥除残留段并落盘,二次运行幂等(无改动)
func TestStripCoreSections(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	os.WriteFile(p, []byte(`{"project":"x","concat":{"target_length":1200},"params":{"hue_max":9},"encode":{"codec":"h264_nvenc"}}`), 0o644)
	changed, err := StripCoreSections(p)
	if err != nil || !changed {
		t.Fatalf("首次应改动: changed=%v err=%v", changed, err)
	}
	raw, _ := os.ReadFile(p)
	for _, k := range []string{`"concat"`, `"hue_max"`, `"head_trim_max"`} {
		if strings.Contains(string(raw), k) {
			t.Fatalf("落盘后仍含 %s: %s", k, raw)
		}
	}
	if !strings.Contains(string(raw), `"clip":{"target_max":720,"target_min":600}`) {
		t.Fatalf("迁移后应保留出厂截取区间: %s", raw)
	}
	if !strings.Contains(string(raw), `"params":{"band_bottom_enable":true,"band_top_enable":true,"bottom_scroll_enable":true,"bottom_title_enable":false,"top_scroll_enable":false,"top_title_enable":true}`) {
		t.Fatalf("迁移后应保留默认开启的色带与文本层开关: %s", raw)
	}
	cfg, err := Load(p)
	if err != nil || cfg.Project != "x" || cfg.Encode.Codec != "h264_nvenc" {
		t.Fatalf("迁移后配置应可读且非秘方字段保留: %+v err=%v", cfg, err)
	}
	changed, err = StripCoreSections(p)
	if err != nil || changed {
		t.Fatalf("二次运行应幂等: changed=%v err=%v", changed, err)
	}
	// 旧文件缺色带开关:首次补默认值,第二次幂等
	p2 := filepath.Join(dir, "clean.json")
	os.WriteFile(p2, []byte(`{"project":"y"}`), 0o644)
	changed, err = StripCoreSections(p2)
	if err != nil || !changed {
		t.Fatalf("旧文件应补默认色带开关: changed=%v err=%v", changed, err)
	}
	changed, err = StripCoreSections(p2)
	if err != nil || changed {
		t.Fatalf("补齐后二次运行应幂等: changed=%v err=%v", changed, err)
	}
	// 损坏 JSON:报错不崩溃不改动
	p3 := filepath.Join(dir, "bad.json")
	os.WriteFile(p3, []byte("{oops"), 0o644)
	if _, err = StripCoreSections(p3); err == nil {
		t.Fatal("损坏 JSON 应报错")
	}
}
