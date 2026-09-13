package dedup

import (
	"crypto/md5"
	"fmt"
	"math"
	"math/rand"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/store"
)

// Segment 乱序重组的一段(起点+时长,秒)。
type Segment struct {
	Start float64
	Dur   float64
}

// Params 去重参数(41 维标量 + 可选乱序段 Segments,与 PHash/CHash 项数一致)。
type Params struct {
	PixelShift           int
	ScaleFactor          float64
	FPS                  string
	Saturation           float64
	Contrast             float64
	Brightness           float64
	Gamma                float64
	Hue                  float64
	ColorTemp            bool
	CtTemperature        int
	CtMix                float64
	NoiseStrength        int // 噪点强度(ffmpeg noise=alls 值),0=关闭
	NoiseTemporalBucket  int // 噪点时间桶帧数 K(>0 时已解析兜底),K=1=帧间独立
	NoiseLowfreqShare    float64
	NoiseHotDensity      float64
	Rotate               float64
	BarTopColor          string
	BarTopAlpha          float64
	BarTopHeight         int
	BarTopWidth          int // 上色带宽度占画面百分比(100=全宽)
	BarBottomColor       string
	BarBottomAlpha       float64
	BarBottomHeight      int
	BarBottomWidth       int // 下色带宽度占画面百分比
	TopText              string
	TopFontSize          int
	TopFontColor         string
	TopFontFile          string
	TopFontBold          bool
	TopFontStroke        float64
	TopScrollSpeed       int // 标题滚动速度 px/s,0=静止(上/下标题层共用)
	TopScrollText        string
	TopScrollColor       string
	ScrollText           string
	ScrollFontSize       int
	ScrollFontColor      string
	ScrollFontFile       string
	ScrollFontBold       bool
	ScrollFontStroke     float64
	ScrollSpeed          int
	BottomTitleText      string
	BottomTitleColor     string
	Atempo               float64
	BassGain             float64
	TrebleGain           float64
	CRF                  int
	CurvesY0             float64
	CurvesMid            float64
	CurvesY1             float64
	Vibrance             float64
	ColorbalanceStrength float64
	// CBR/CBG/CBB 运行时由 compose 注入的逐源色彩平衡补偿(不参与 PHash)。
	CBR, CBG, CBB  float64
	HeadCut        float64
	TargetDuration int
	Segments       []Segment // mode="shuffle" 时的乱序段;full/window 为 nil
}

func ri(rng *rand.Rand, r config.RangeF) int { return int(r.Min) + rng.Intn(int(r.Max)-int(r.Min)+1) }
func rf(rng *rand.Rand, r config.RangeF) float64 {
	return r.Min + rng.Float64()*(r.Max-r.Min)
}

// pickBarHeight 色带厚度:auto 模式=当次抽取字号×随机系数[1.3,1.8]取整并钳制[8,200];
// 手动模式在 px 区间内抽取。
func pickBarHeight(rng *rand.Rand, auto bool, r config.RangeF, fontSize int) int {
	if !auto {
		return ri(rng, r)
	}
	h := int(float64(fontSize)*(1.3+rng.Float64()*0.5) + 0.5)
	if h < 8 {
		return 8
	}
	if h > 200 {
		return 200
	}
	return h
}

// GenParams 按配置随机生成参数。裁剪按 clip.mode 分支。
func GenParams(rng *rand.Rand, cfg *config.Config, masterDur float64) *Params {
	c := cfg
	p := &Params{}
	pc := c.Params
	p.PixelShift = ri(rng, pc.PixelShift)
	p.ScaleFactor = 1.0 + (rng.Float64()*2-1)*pc.ScaleJitter
	p.ScaleFactor = round(p.ScaleFactor, 6)
	p.FPS = pc.FPSChoices[rng.Intn(len(pc.FPSChoices))]
	p.Saturation = round(1.0+(rng.Float64()*2-1)*pc.EqJitter, 4)
	p.Contrast = round(1.0+(rng.Float64()*2-1)*pc.EqJitter, 4)
	p.Brightness = round((rng.Float64()*2-1)*pc.EqJitter, 4)
	p.Gamma = round(1.0+(rng.Float64()*2-1)*pc.EqJitter, 4)
	if rng.Float64() < pc.HueProb {
		p.Hue = round((rng.Float64()*2-1)*pc.HueMax, 3)
	}
	p.ColorTemp = rng.Float64() < pc.ColorTempProb
	if p.ColorTemp {
		p.CtTemperature = ri(rng, pc.CtTemperature)
		p.CtMix = round(rf(rng, pc.CtMix), 2)
	}
	if rng.Float64() < pc.NoiseProb {
		ns := pc.NoiseStrength
		if ns.Max <= 0 && ns.Min <= 0 {
			// 升级窗口兜底:旧 payload 无 noise_strength 键时按旧行为 alls=1;全网迁移后可删
			ns = config.RangeF{Min: 1, Max: 1}
		}
		p.NoiseStrength = ri(rng, ns)
		// 三成分模型参数:上下限均 0(旧 payload 无键)时落回内置默认
		ntb := pc.NoiseTemporalBucket
		if ntb.Max <= 0 && ntb.Min <= 0 {
			ntb = config.RangeF{Min: 2, Max: 2}
		}
		p.NoiseTemporalBucket = ri(rng, ntb)
		if p.NoiseTemporalBucket < 1 {
			p.NoiseTemporalBucket = 1
		}
		nls := pc.NoiseLowfreqShare
		if nls.Max <= 0 && nls.Min <= 0 {
			nls = config.RangeF{Min: 0.13, Max: 0.13}
		}
		p.NoiseLowfreqShare = round(rf(rng, nls), 4)
		nhd := pc.NoiseHotDensity
		if nhd.Max <= 0 && nhd.Min <= 0 {
			nhd = config.RangeF{Min: 2e-4, Max: 2e-4}
		}
		p.NoiseHotDensity = rf(rng, nhd)
	}
	if rng.Float64() < pc.RotateProb {
		p.Rotate = round((rng.Float64()*2-1)*pc.RotateMax, 3)
	}
	// 上下色带各自独立抽颜色;库为空则留空串(Validate 已把关开启侧非空,此处防御)
	pickColor := func(pool []string) string {
		if len(pool) == 0 {
			return ""
		}
		return pool[rng.Intn(len(pool))]
	}
	p.BarTopColor = pickColor(c.Colors.BarTop)
	p.BarBottomColor = pickColor(c.Colors.BarBottom)
	// 色带水平方向恒铺满:宽度随机化会周期性产出左右留空的版本(缺陷)。
	// 配置里的宽度区间保留读取/校验(旧配置与锁定快照兼容)但不再参与抽参。
	p.BarTopWidth = 100
	p.BarBottomWidth = 100
	p.TopFontSize = ri(rng, pc.TopFontSize)
	p.TopFontFile = pc.TopFontFile
	p.TopFontBold = pc.TopFontBold
	p.TopFontStroke = round(rf(rng, pc.TopFontStroke), 1)
	p.TopScrollSpeed = ri(rng, pc.TopScrollSpeed)
	p.ScrollFontSize = ri(rng, pc.ScrollFontSize)
	p.ScrollFontFile = pc.ScrollFontFile
	p.ScrollFontBold = pc.ScrollFontBold
	p.ScrollFontStroke = round(rf(rng, pc.ScrollFontStroke), 1)
	p.ScrollSpeed = ri(rng, pc.ScrollSpeed)
	// 四个文本层独立开关,与色带开关解耦:层开且对应文案库非空时抽文案(空串=不渲染)。
	// 文字颜色对称规则:本层文字颜色库 + 本侧当次色带颜色 共 N+1 选 1(每层独立抽取)。
	if pc.TopTitleEnable {
		p.TopFontColor = pickColor(append(append([]string{}, c.Colors.TopFont...), p.BarTopColor))
		if len(c.Texts.Top) > 0 {
			p.TopText = c.Texts.Top[rng.Intn(len(c.Texts.Top))]
		}
	}
	if pc.TopScrollEnable {
		p.TopScrollColor = pickColor(append(append([]string{}, c.Colors.ScrollFont...), p.BarTopColor))
		if len(c.Texts.Scroll) > 0 {
			p.TopScrollText = c.Texts.Scroll[rng.Intn(len(c.Texts.Scroll))]
		}
	}
	if pc.BottomScrollEnable {
		p.ScrollFontColor = pickColor(append(append([]string{}, c.Colors.ScrollFont...), p.BarBottomColor))
		if len(c.Texts.Scroll) > 0 {
			p.ScrollText = c.Texts.Scroll[rng.Intn(len(c.Texts.Scroll))]
		}
	}
	if pc.BottomTitleEnable {
		p.BottomTitleColor = pickColor(append(append([]string{}, c.Colors.TopFont...), p.BarBottomColor))
		if len(c.Texts.Top) > 0 {
			p.BottomTitleText = c.Texts.Top[rng.Intn(len(c.Texts.Top))]
		}
	}
	// 色带只由 band 开关控制:开关关闭时厚度/透明度留零(不绘制)。
	// 自动厚度=该端启用文字层字号合计×随机系数[1.3,1.8];该端无文字层时沿用旧字号基准(纯色带)。
	if pc.BandTopEnable {
		p.BarTopAlpha = round(rf(rng, pc.BarTopAlpha), 2)
		topSum := 0
		if pc.TopTitleEnable {
			topSum += p.TopFontSize
		}
		if pc.TopScrollEnable {
			topSum += p.ScrollFontSize
		}
		if topSum == 0 {
			topSum = p.TopFontSize
		}
		p.BarTopHeight = pickBarHeight(rng, pc.BarTopHeightAuto, pc.BarTopHeight, topSum)
	}
	if pc.BandBottomEnable {
		p.BarBottomAlpha = round(rf(rng, pc.BarBottomAlpha), 2)
		bottomSum := 0
		if pc.BottomScrollEnable {
			bottomSum += p.ScrollFontSize
		}
		if pc.BottomTitleEnable {
			bottomSum += p.TopFontSize
		}
		if bottomSum == 0 {
			bottomSum = p.ScrollFontSize
		}
		p.BarBottomHeight = pickBarHeight(rng, pc.BarBottomHeightAuto, pc.BarBottomHeight, bottomSum)
	}
	p.Atempo = round(1.0+(rng.Float64()*2-1)*pc.AtempoJitter, 6)
	p.BassGain = round(rf(rng, pc.AudioGain), 1)
	p.TrebleGain = round(rf(rng, pc.AudioGain), 1)
	p.CRF = pc.CRFChoices[rng.Intn(len(pc.CRFChoices))]
	p.CurvesY0 = round(rf(rng, pc.CurvesY0), 3)
	p.CurvesMid = round(rf(rng, pc.CurvesMid), 3)
	p.CurvesY1 = round(rf(rng, pc.CurvesY1), 3)
	p.Vibrance = round(rf(rng, pc.Vibrance), 3)
	p.ColorbalanceStrength = round(rf(rng, pc.ColorbalanceStrength), 2)

	switch {
	case c.Clip.Mode == "shuffle":
		p.Segments = genSegments(rng, c, masterDur)
		p.HeadCut = 0
		total := 0
		for _, s := range p.Segments {
			total += int(s.Dur)
		}
		p.TargetDuration = total
		if p.TargetDuration < 1 {
			p.TargetDuration = 1
		}
	case c.Clip.Mode == "window" && masterDur > float64(c.Clip.TargetMax):
		maxS := masterDur - float64(c.Clip.TargetMin)
		p.HeadCut = round(rng.Float64()*maxS, 2)
		upper := c.Clip.TargetMax
		if rest := int(masterDur - p.HeadCut); rest < upper {
			upper = rest
		}
		p.TargetDuration = c.Clip.TargetMin
		if upper > c.Clip.TargetMin {
			p.TargetDuration += rng.Intn(upper - c.Clip.TargetMin + 1)
		}
	default:
		// full 模式：保留近全长，片头随机裁 0~min(head_trim_max, dur×5%)
		// head_cut 保留 3 位小数（Python 版为 2 位）：0.001s 粒度把内容哈希空间
		// 扩大到 ~1501×秒数组合，大批量（数百版）也不易耗尽
		trim := c.Clip.HeadTrimMax
		if m := masterDur * 0.05; m < trim {
			trim = m
		}
		if trim < 0 {
			trim = 0
		}
		p.HeadCut = round(rng.Float64()*trim, 3)
		p.TargetDuration = int(masterDur - p.HeadCut)
		if p.TargetDuration < 1 {
			p.TargetDuration = 1
		}
	}
	return p
}

// genSegments 乱序重组:段数取自 ShuffleSegments,总长落在 [TargetMin,TargetMax],
// 各段起点独立均匀随机(叙事乱序),片头尾各避让 3~15s。
// 修复 AA 的提前 break 缺陷:先定总长再按均值±30% 抖动分配,末段吃掉剩余,保证总长达标。
func genSegments(rng *rand.Rand, c *config.Config, masterDur float64) []Segment {
	n := ri(rng, c.Clip.ShuffleSegments)
	if n < 2 {
		n = 2
	}
	target := float64(ri(rng, config.RangeF{Min: float64(c.Clip.TargetMin), Max: float64(c.Clip.TargetMax)}))
	if target > masterDur {
		target = masterDur
	}
	avoid := 3.0 + rng.Float64()*12.0 // 片头尾避让 3~15s
	usable := masterDur - 2*avoid
	if usable <= 0 {
		avoid = 0
		usable = masterDur
	}
	avg := target / float64(n)
	segMin := math.Max(5, avg*0.7)
	segMax := math.Max(segMin, avg*1.3)
	segs := make([]Segment, 0, n)
	remaining := target
	for i := 0; i < n && remaining > 0; i++ {
		t := segMin + rng.Float64()*(segMax-segMin)
		if i == n-1 || t > remaining {
			t = remaining
		}
		if t <= 0 {
			break
		}
		maxStart := usable - t
		if maxStart < 0 {
			maxStart = 0
		}
		start := avoid + rng.Float64()*maxStart
		segs = append(segs, Segment{Start: round(start, 2), Dur: round(t, 2)})
		remaining -= t
	}
	return segs
}

func round(v float64, digits int) float64 {
	p := 1.0
	for i := 0; i < digits; i++ {
		p *= 10
	}
	return float64(int(v*p+0.5)) / p
}

// PHash 参数哈希：34 键固定顺序拼接取 md5。
func PHash(p *Params) string {
	parts := []string{
		strconv.Itoa(p.PixelShift), strconv.FormatFloat(p.ScaleFactor, 'f', -1, 64),
		p.FPS,
		strconv.FormatFloat(p.Saturation, 'f', -1, 64), strconv.FormatFloat(p.Contrast, 'f', -1, 64),
		strconv.FormatFloat(p.Brightness, 'f', -1, 64), strconv.FormatFloat(p.Gamma, 'f', -1, 64),
		strconv.FormatFloat(p.Hue, 'f', -1, 64), strconv.FormatBool(p.ColorTemp),
		strconv.Itoa(p.CtTemperature), strconv.FormatFloat(p.CtMix, 'f', -1, 64),
		strconv.Itoa(p.NoiseStrength),
		strconv.Itoa(p.NoiseTemporalBucket),
		strconv.FormatFloat(p.NoiseLowfreqShare, 'f', -1, 64),
		strconv.FormatFloat(p.NoiseHotDensity, 'f', -1, 64),
		strconv.FormatFloat(p.Rotate, 'f', -1, 64),
		strconv.FormatFloat(p.BassGain, 'f', -1, 64), strconv.FormatFloat(p.TrebleGain, 'f', -1, 64),
		strconv.FormatFloat(p.Atempo, 'f', -1, 64),
		p.BarTopColor,
		strconv.FormatFloat(p.BarTopAlpha, 'f', -1, 64), strconv.Itoa(p.BarTopHeight),
		strconv.Itoa(p.BarTopWidth),
		p.BarBottomColor,
		strconv.FormatFloat(p.BarBottomAlpha, 'f', -1, 64), strconv.Itoa(p.BarBottomHeight),
		strconv.Itoa(p.BarBottomWidth),
		strconv.Itoa(p.CRF),
		p.TopText, strconv.Itoa(p.TopFontSize), p.TopFontColor,
		p.TopFontFile, strconv.FormatBool(p.TopFontBold), strconv.FormatFloat(p.TopFontStroke, 'f', -1, 64),
		strconv.Itoa(p.TopScrollSpeed),
		strconv.Itoa(p.ScrollFontSize), p.ScrollFontColor,
		p.ScrollFontFile, strconv.FormatBool(p.ScrollFontBold), strconv.FormatFloat(p.ScrollFontStroke, 'f', -1, 64),
		strconv.Itoa(p.ScrollSpeed), p.ScrollText,
		p.TopScrollText, p.TopScrollColor, p.BottomTitleText, p.BottomTitleColor,
		strconv.FormatFloat(p.CurvesY0, 'f', -1, 64), strconv.FormatFloat(p.CurvesMid, 'f', -1, 64), strconv.FormatFloat(p.CurvesY1, 'f', -1, 64),
		strconv.FormatFloat(p.Vibrance, 'f', -1, 64), strconv.FormatFloat(p.ColorbalanceStrength, 'f', -1, 64),
		strconv.FormatFloat(p.HeadCut, 'f', -1, 64), strconv.Itoa(p.TargetDuration),
	}
	return fmt.Sprintf("%x", md5.Sum([]byte(strings.Join(parts, "|"))))
}

// CHash 内容哈希:shuffle 模式对 Segments 序列化取 md5;否则裁剪起点+时长(head_cut 3 位小数)。
func CHash(p *Params) string {
	if len(p.Segments) > 0 {
		var b strings.Builder
		for _, s := range p.Segments {
			fmt.Fprintf(&b, "%.2f_%.2f;", s.Start, s.Dur)
		}
		return fmt.Sprintf("%x", md5.Sum([]byte(b.String())))
	}
	return fmt.Sprintf("%x", md5.Sum([]byte(fmt.Sprintf("%.3f_%d", p.HeadCut, p.TargetDuration))))
}

// Store 去重库（进程内并发安全 + JSON 原子落盘）。
type Store struct {
	mu      sync.Mutex
	dir     string
	params  map[string]string // 版本号 → phash
	content map[string]string // 版本号 → chash
	done    map[string]struct{}
	skipped map[string]struct{}
}

func OpenStore(dir string) (*Store, error) {
	s := &Store{dir: dir}
	var err error
	if s.params, err = store.LoadJSON(filepath.Join(dir, "params_db.json"), map[string]string{}); err != nil {
		s.params = map[string]string{}
	}
	if s.content, err = store.LoadJSON(filepath.Join(dir, "content_db.json"), map[string]string{}); err != nil {
		s.content = map[string]string{}
	}
	if s.done, err = store.LoadTokenSet(filepath.Join(dir, "done.txt")); err != nil {
		return nil, err
	}
	if s.skipped, err = store.LoadTokenSet(filepath.Join(dir, "skipped.txt")); err != nil {
		return nil, err
	}
	return s, nil
}

// Reserve 锁内查重预约：100 次内找到不冲突的参数并落盘。
func (s *Store) Reserve(v int, masterDur float64, cfg *config.Config) (*Params, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	base := time.Now().UnixMilli() % 1000000000
	key := strconv.Itoa(v)
	existingP := map[string]struct{}{}
	for _, h := range s.params {
		existingP[h] = struct{}{}
	}
	existingC := map[string]struct{}{}
	for _, h := range s.content {
		existingC[h] = struct{}{}
	}
	for retry := 0; retry < 100; retry++ {
		seed := base + int64(v)*12345 + int64(retry)*7919
		rng := rand.New(rand.NewSource(seed))
		p := GenParams(rng, cfg, masterDur)
		ph, ch := PHash(p), CHash(p)
		if _, dup := existingP[ph]; dup {
			continue
		}
		if _, dup := existingC[ch]; dup {
			continue
		}
		s.params[key] = ph
		s.content[key] = ch
		existingP[ph] = struct{}{}
		existingC[ch] = struct{}{}
		if err := store.SaveJSON(filepath.Join(s.dir, "params_db.json"), s.params); err != nil {
			return nil, err
		}
		if err := store.SaveJSON(filepath.Join(s.dir, "content_db.json"), s.content); err != nil {
			return nil, err
		}
		return p, nil
	}
	return nil, fmt.Errorf("版本 %d: 100 次冲突", v)
}

// Pending 未完成的版本号列表。
func (s *Store) Pending(count int) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int
	for v := 1; v <= count; v++ {
		k := strconv.Itoa(v)
		if _, ok := s.done[k]; ok {
			continue
		}
		if _, ok := s.skipped[k]; ok {
			continue
		}
		out = append(out, v)
	}
	return out
}

func (s *Store) MarkDone(v int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strconv.Itoa(v)
	s.done[k] = struct{}{}
	return store.AppendToken(filepath.Join(s.dir, "done.txt"), k)
}

func (s *Store) MarkSkipped(v int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := strconv.Itoa(v)
	s.skipped[k] = struct{}{}
	return store.AppendToken(filepath.Join(s.dir, "skipped.txt"), k)
}

// IsDone 查询某版本是否已完成（供 UI 展示）。
func (s *Store) IsDone(v int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.done[strconv.Itoa(v)]
	return ok
}
