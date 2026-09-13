package dedup

import (
	"math/rand"
	"sync"
	"testing"

	"fengshen-slicer/internal/config"
)

func TestGenParamsFullMode(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Clip.Mode = "full"
	rng := rand.New(rand.NewSource(42))
	p := GenParams(rng, cfg, 981.4)
	if p.HeadCut < 0 || p.HeadCut > 1.5 {
		t.Fatalf("head_cut %v out of [0,1.5]", p.HeadCut)
	}
	want := int(981.4 - p.HeadCut)
	if p.TargetDuration != want {
		t.Fatalf("target %d, want %d", p.TargetDuration, want)
	}
	// 文字颜色对称规则:本侧文字颜色库 + 本侧当次色带颜色
	inPool := func(c string, pool []string, barColor string) bool {
		if c == barColor {
			return true
		}
		for _, x := range pool {
			if c == x {
				return true
			}
		}
		return false
	}
	if !inPool(p.ScrollFontColor, cfg.Colors.ScrollFont, p.BarBottomColor) {
		t.Fatalf("scroll color %q not in pool", p.ScrollFontColor)
	}
	if !inPool(p.TopFontColor, cfg.Colors.TopFont, p.BarTopColor) {
		t.Fatalf("top color %q not in pool", p.TopFontColor)
	}
}

func TestGenParamsBandDisabled(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Params.BandTopEnable = false
	cfg.Params.BandBottomEnable = false
	p := GenParams(rand.New(rand.NewSource(42)), cfg, 981.4)
	if p.BarTopAlpha != 0 || p.BarTopHeight != 0 || p.BarBottomAlpha != 0 || p.BarBottomHeight != 0 {
		t.Fatalf("关闭色带后色带参数应为零: %+v", p)
	}
	// 色带开关不再联动文字层:层开关仍开则照常抽文案
	if p.TopText == "" || p.ScrollText == "" {
		t.Fatal("色带关闭不应影响文本层抽取")
	}
}

func TestGenParamsBandIndependent(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Params.BandBottomEnable = false
	p := GenParams(rand.New(rand.NewSource(42)), cfg, 981.4)
	if p.BarTopHeight == 0 || p.TopText == "" {
		t.Fatal("上色带应正常抽取")
	}
	if p.BarBottomAlpha != 0 || p.BarBottomHeight != 0 {
		t.Fatal("下色带关闭后色带参数应为零")
	}
	// 文字层与色带解耦:下滚动层开关仍开,滚动文字照常抽取
	if p.ScrollText == "" {
		t.Fatal("下滚动层不受色带开关影响")
	}
}

func TestGenParamsLayerCombos(t *testing.T) {
	// 16 种层开关组合:层开且文案库非空→该层抽文案;层关→空串
	for mask := 0; mask < 16; mask++ {
		cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
		cfg.Params.TopTitleEnable = mask&1 != 0
		cfg.Params.TopScrollEnable = mask&2 != 0
		cfg.Params.BottomScrollEnable = mask&4 != 0
		cfg.Params.BottomTitleEnable = mask&8 != 0
		p := GenParams(rand.New(rand.NewSource(int64(mask))), cfg, 981.4)
		if (p.TopText != "") != cfg.Params.TopTitleEnable {
			t.Fatalf("mask=%04b 上标题文案与开关不符: %+v", mask, p)
		}
		if (p.TopScrollText != "") != cfg.Params.TopScrollEnable {
			t.Fatalf("mask=%04b 上滚动文案与开关不符", mask)
		}
		if (p.ScrollText != "") != cfg.Params.BottomScrollEnable {
			t.Fatalf("mask=%04b 下滚动文案与开关不符", mask)
		}
		if (p.BottomTitleText != "") != cfg.Params.BottomTitleEnable {
			t.Fatalf("mask=%04b 下标题文案与开关不符", mask)
		}
		// 文案库为空:层开也抽不出文案(空串=不渲染)
		cfg.Texts.Top = nil
		cfg.Texts.Scroll = nil
		p2 := GenParams(rand.New(rand.NewSource(int64(mask))), cfg, 981.4)
		if p2.TopText != "" || p2.TopScrollText != "" || p2.ScrollText != "" || p2.BottomTitleText != "" {
			t.Fatalf("mask=%04b 空文案库应全空串", mask)
		}
	}
	// 仅文字层组合不同的版本指纹必须不同(同种子同文案库)
	hashOf := func(mask int) string {
		cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
		cfg.Params.TopTitleEnable = mask&1 != 0
		cfg.Params.TopScrollEnable = mask&2 != 0
		cfg.Params.BottomScrollEnable = mask&4 != 0
		cfg.Params.BottomTitleEnable = mask&8 != 0
		return PHash(GenParams(rand.New(rand.NewSource(7)), cfg, 981.4))
	}
	if hashOf(0b0101) == hashOf(0b0111) {
		t.Fatal("上标题+下滚动 与 上标题+上滚动+下滚动 的指纹应不同")
	}
}

func TestGenParamsStackedBarHeight(t *testing.T) {
	// 顶部两层(标题+滚动)自动厚度=(标题字号+滚动字号)×[1.3,1.8]
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Params.TopScrollEnable = true
	cfg.Params.BarTopHeightAuto = true
	cfg.Params.TopFontSize = config.RangeF{Min: 20, Max: 20}
	cfg.Params.ScrollFontSize = config.RangeF{Min: 30, Max: 30}
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 200; i++ {
		p := GenParams(rng, cfg, 981.4)
		if p.BarTopHeight < 65 || p.BarTopHeight > 91 {
			t.Fatalf("叠层自动厚度 %d 应在 [65,91](50×1.3~1.8)", p.BarTopHeight)
		}
	}
	// 无文字层纯色带:沿用旧字号基准(上=标题字号)
	cfg.Params.TopTitleEnable = false
	cfg.Params.TopScrollEnable = false
	p := GenParams(rand.New(rand.NewSource(5)), cfg, 981.4)
	if p.BarTopHeight < 26 || p.BarTopHeight > 37 {
		t.Fatalf("纯色带自动厚度 %d 应在 [26,37](20×1.3~1.8)", p.BarTopHeight)
	}
}

func TestGenParamsAutoBarHeight(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Params.BarTopHeightAuto = true
	cfg.Params.BarBottomHeightAuto = true
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 200; i++ {
		p := GenParams(rng, cfg, 981.4)
		if p.BarTopHeight < 8 || p.BarTopHeight > 200 {
			t.Fatalf("auto 上厚度 %d 越界", p.BarTopHeight)
		}
		if p.BarBottomHeight < 8 || p.BarBottomHeight > 200 {
			t.Fatalf("auto 下厚度 %d 越界", p.BarBottomHeight)
		}
		// 厚度 = 字号 × [1.3,1.8](±1 取整容差)
		lo := int(float64(p.TopFontSize)*1.3) - 1
		hi := int(float64(p.TopFontSize)*1.8) + 2
		if p.BarTopHeight < lo || p.BarTopHeight > hi {
			t.Fatalf("auto 上厚度 %d 与字号 %d 不成比例", p.BarTopHeight, p.TopFontSize)
		}
	}
}

func TestGenParamsWindowMode(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Clip.Mode = "window"
	rng := rand.New(rand.NewSource(7))
	p := GenParams(rng, cfg, 3900)
	if p.HeadCut < 0 || p.HeadCut > 3900-600 {
		t.Fatalf("head_cut %v out of range", p.HeadCut)
	}
	if p.TargetDuration < 600 || p.TargetDuration > 900 {
		t.Fatalf("target %d out of [600,900]", p.TargetDuration)
	}
	if float64(p.TargetDuration) > 3900-p.HeadCut {
		t.Fatal("target exceeds remaining")
	}
}

func TestGenParamsBounds(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	// 极端：概率全 1
	cfg.Params.HueProb = 1
	cfg.Params.ColorTempProb = 1
	cfg.Params.NoiseProb = 1
	cfg.Params.RotateProb = 1
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 100; i++ {
		p := GenParams(rng, cfg, 1000)
		if !p.ColorTemp || p.NoiseStrength < 1 || p.NoiseStrength > 3 {
			t.Fatalf("prob=1 should always enable; noise strength %d out of [1,3]", p.NoiseStrength)
		}
		if p.Hue < -1.5 || p.Hue > 1.5 {
			t.Fatalf("hue %v out of range", p.Hue)
		}
		if p.Rotate < -0.3 || p.Rotate > 0.3 {
			t.Fatalf("rotate %v out of range", p.Rotate)
		}
		if p.CtTemperature < 3000 || p.CtTemperature > 8000 {
			t.Fatalf("ct temp %d out of range", p.CtTemperature)
		}
		if p.BarTopAlpha < 0.30 || p.BarTopAlpha > 0.50 {
			t.Fatalf("bar top alpha %v out of range", p.BarTopAlpha)
		}
	}
}

func TestGenParamsNoiseLegacyFallback(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Params.NoiseProb = 1
	cfg.Params.NoiseStrength = config.RangeF{}       // 旧 payload 无此键
	cfg.Params.NoiseTemporalBucket = config.RangeF{} // 三成分参数同样无键
	cfg.Params.NoiseLowfreqShare = config.RangeF{}
	cfg.Params.NoiseHotDensity = config.RangeF{}
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 20; i++ {
		p := GenParams(rng, cfg, 1000)
		if p.NoiseStrength != 1 {
			t.Fatalf("旧 payload 兜底应为强度 1: %d", p.NoiseStrength)
		}
		if p.NoiseTemporalBucket != 2 || p.NoiseLowfreqShare != 0.13 || p.NoiseHotDensity != 2e-4 {
			t.Fatalf("三成分兜底应为 2/0.13/2e-4: %d/%v/%v",
				p.NoiseTemporalBucket, p.NoiseLowfreqShare, p.NoiseHotDensity)
		}
	}
	// 显式区间:抽取值须在区间内
	cfg.Params.NoiseTemporalBucket = config.RangeF{Min: 1, Max: 4}
	cfg.Params.NoiseLowfreqShare = config.RangeF{Min: 0.10, Max: 0.16}
	cfg.Params.NoiseHotDensity = config.RangeF{Min: 0.0001, Max: 0.0003}
	for i := 0; i < 50; i++ {
		p := GenParams(rng, cfg, 1000)
		if p.NoiseTemporalBucket < 1 || p.NoiseTemporalBucket > 4 {
			t.Fatalf("时间桶 %d 超出 [1,4]", p.NoiseTemporalBucket)
		}
		if p.NoiseLowfreqShare < 0.10 || p.NoiseLowfreqShare > 0.16 {
			t.Fatalf("低频占比 %v 超出 [0.10,0.16]", p.NoiseLowfreqShare)
		}
		if p.NoiseHotDensity < 0.0001 || p.NoiseHotDensity > 0.0003 {
			t.Fatalf("热像素密度 %v 超出 [1e-4,3e-4]", p.NoiseHotDensity)
		}
	}
	// Max=0 显式关闭:概率再高也不启用
	cfg.Params.NoiseProb = 0
	if p := GenParams(rng, cfg, 1000); p.NoiseStrength != 0 ||
		p.NoiseTemporalBucket != 0 || p.NoiseLowfreqShare != 0 || p.NoiseHotDensity != 0 {
		t.Fatalf("noise_prob=0 不应启用噪点: %+v", p)
	}
}

func TestPHashUniqueness(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	rng := rand.New(rand.NewSource(99))
	seen := map[string]bool{}
	for i := 0; i < 10000; i++ {
		p := GenParams(rng, cfg, 981.4)
		h := PHash(p)
		if seen[h] {
			t.Fatalf("duplicate phash at i=%d", i)
		}
		seen[h] = true
	}
}

func TestGenParamsShuffleMode(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	cfg.Clip.Mode = "shuffle"
	rng := rand.New(rand.NewSource(3))
	total := 0.0
	for i := 0; i < 50; i++ {
		p := GenParams(rng, cfg, 3900)
		if len(p.Segments) < 6 || len(p.Segments) > 12 {
			t.Fatalf("segments %d out of [6,12]", len(p.Segments))
		}
		total = 0
		for _, s := range p.Segments {
			if s.Start < 0 || s.Dur <= 0 {
				t.Fatalf("bad segment %+v", s)
			}
			if s.Start+s.Dur > 3900 {
				t.Fatalf("segment %+v exceeds master", s)
			}
			total += s.Dur
		}
		// 段长按 0.01s 量化,允许 ±0.1s 舍入漂移
		if total < float64(cfg.Clip.TargetMin)-0.1 || total > float64(cfg.Clip.TargetMax)+0.1 {
			t.Fatalf("total %v out of [%d,%d]", total, cfg.Clip.TargetMin, cfg.Clip.TargetMax)
		}
	}
}

func TestCHash(t *testing.T) {
	a := CHash(&Params{HeadCut: 1.23, TargetDuration: 980})
	b := CHash(&Params{HeadCut: 1.23, TargetDuration: 980})
	c := CHash(&Params{HeadCut: 1.24, TargetDuration: 980})
	if a != b {
		t.Fatal("same input should give same hash")
	}
	if a == c {
		t.Fatal("different head_cut should give different hash")
	}
	// shuffle:不同段序列给出不同哈希,同序列给出相同哈希
	s1 := &Params{Segments: []Segment{{10, 60}, {200, 70}}}
	s2 := &Params{Segments: []Segment{{200, 70}, {10, 60}}}
	s3 := &Params{Segments: []Segment{{10, 60}, {200, 70}}}
	if CHash(s1) != CHash(s3) {
		t.Fatal("same segments should give same hash")
	}
	if CHash(s1) == CHash(s2) {
		t.Fatal("different segment order should give different hash")
	}
	if CHash(s1) == a {
		t.Fatal("shuffle hash should differ from full-mode hash")
	}
}

func TestStoreReserveConcurrent(t *testing.T) {
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const workers, perWorker = 8, 125
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	results := make(chan *Params, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				v := base*perWorker + i + 1
				p, err := s.Reserve(v, 981.4, cfg)
				if err != nil {
					errs <- err
					return
				}
				results <- p
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	close(results)
	for err := range errs {
		t.Fatal(err)
	}
	seenP, seenC := map[string]bool{}, map[string]bool{}
	n := 0
	for p := range results {
		ph, ch := PHash(p), CHash(p)
		if seenP[ph] || seenC[ch] {
			t.Fatal("duplicate reserved hash")
		}
		seenP[ph] = true
		seenC[ch] = true
		n++
	}
	if n != workers*perWorker {
		t.Fatalf("reserved %d, want %d", n, workers*perWorker)
	}
}

func TestStorePendingAndResume(t *testing.T) {
	dir := t.TempDir()
	cfg := config.MergeCore(config.Default(), config.DefaultCoreProfile())
	s, _ := OpenStore(dir)
	if p := s.Pending(5); len(p) != 5 {
		t.Fatalf("initial pending = %v", p)
	}
	p1, err := s.Reserve(1, 981.4, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkDone(1); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSkipped(2); err != nil {
		t.Fatal(err)
	}
	_ = p1
	// 模拟重启
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pend := s2.Pending(5)
	if len(pend) != 3 || pend[0] != 3 || pend[1] != 4 || pend[2] != 5 {
		t.Fatalf("resume pending = %v", pend)
	}
	if !s2.IsDone(1) {
		t.Fatal("v1 should be done after reload")
	}
	// 已存在的哈希值不应被再次预约（1 号版本的哈希已在库中）
	if _, err := s2.Reserve(1, 981.4, cfg); err != nil {
		t.Fatal(err) // 允许覆盖自己的 key，但新哈希不得与他人冲突（由内部保证）
	}
}
