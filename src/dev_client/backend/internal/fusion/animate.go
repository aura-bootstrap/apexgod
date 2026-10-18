package fusion

import (
	"math"
	"math/rand/v2"
)

// Animation derives the per-version procedural motion for a PNG template.
// The same version index always yields the same parameters, so encoder
// retries reproduce an identical overlay.
type Animation struct {
	RotateAmp  float64 // 弧度,正弦摆幅
	RotateSign float64 // +1 / -1
	RotateSec  float64 // 摆动周期(秒)
	DriftX     float64 // 横向漂移幅度(模板像素)
	DriftY     float64
	DriftXSec  float64
	DriftYSec  float64
	Phase1     float64
	Phase2     float64
	Phase3     float64
	NoiseSeed  int // mode2 时域噪点种子
	NoiseLevel int // mode2 噪点强度
}

// NewAnimation derives motion parameters from the 1-based version index.
func NewAnimation(seq int) Animation {
	if seq < 1 {
		seq = 1
	}
	r := rand.New(rand.NewPCG(uint64(seq)*0x9E3779B1, 0x4655_5349)) // "FUSI"
	sign := 1.0
	if r.IntN(2) == 0 {
		sign = -1
	}
	return Animation{
		RotateAmp:  0.015 + 0.025*r.Float64(),
		RotateSign: sign,
		RotateSec:  3.5 + 2.5*r.Float64(),
		DriftX:     6 + 10*r.Float64(),
		DriftY:     4 + 8*r.Float64(),
		DriftXSec:  4 + 3*r.Float64(),
		DriftYSec:  3 + 2*r.Float64(),
		Phase1:     2 * math.Pi * r.Float64(),
		Phase2:     2 * math.Pi * r.Float64(),
		Phase3:     2 * math.Pi * r.Float64(),
		NoiseSeed:  seq,
		NoiseLevel: 3 + r.IntN(4),
	}
}
