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
	// 滚动颜色池 = 顶部6色 + 色带颜色
	ok := p.ScrollFontColor == p.BarColor
	for _, c := range cfg.Colors.TopFont {
		if p.ScrollFontColor == c {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("scroll color %q not in pool", p.ScrollFontColor)
	}
}

func TestGenParamsBandDisabled(t *testing.T) {
	// 用户版 Default() 三组秘方为零值,需叠参考配方模拟 verify-task 下发
	local := config.Default()
	local.Params.BandTopEnable = false
	local.Params.BandBottomEnable = false
	cfg := config.MergeCore(local, config.DefaultCoreProfile())
	cfg.Params.BandTopEnable = false
	cfg.Params.BandBottomEnable = false
	p := GenParams(rand.New(rand.NewSource(42)), cfg, 981.4)
	if p.BarTopAlpha != 0 || p.BarTopHeight != 0 || p.BarBottomAlpha != 0 || p.BarBottomHeight != 0 {
		t.Fatalf("关闭色带后参数应为零: %+v", p)
	}
	if p.TopText != "" || p.ScrollText != "" {
		t.Fatal("关闭色带后文字应为空")
	}
}

func TestGenParamsBandIndependent(t *testing.T) {
	local := config.Default()
	local.Params.BandBottomEnable = false
	cfg := config.MergeCore(local, config.DefaultCoreProfile())
	cfg.Params.BandBottomEnable = false
	p := GenParams(rand.New(rand.NewSource(42)), cfg, 981.4)
	if p.BarTopHeight == 0 || p.TopText == "" {
		t.Fatal("上色带应正常抽取")
	}
	if p.BarBottomAlpha != 0 || p.BarBottomHeight != 0 || p.ScrollText != "" {
		t.Fatal("下色带关闭后参数应为零、滚动文字应为空")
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
	cfg.Params.NoiseStrength = config.RangeF{} // 旧 payload 无此键
	rng := rand.New(rand.NewSource(5))
	for i := 0; i < 20; i++ {
		if p := GenParams(rng, cfg, 1000); p.NoiseStrength != 1 {
			t.Fatalf("旧 payload 兜底应为强度 1: %d", p.NoiseStrength)
		}
	}
	// Max=0 显式关闭:概率再高也不启用
	cfg.Params.NoiseProb = 0
	if p := GenParams(rng, cfg, 1000); p.NoiseStrength != 0 {
		t.Fatalf("noise_prob=0 不应启用噪点: %d", p.NoiseStrength)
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
