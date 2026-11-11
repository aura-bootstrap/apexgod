package dedup

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// ParseFPS accepts finite decimal or rational frame rates in (0,1000].
func ParseFPS(raw string) (float64, bool) {
	rate := exportFrameRate(raw)
	if rate == nil {
		return 0, false
	}
	fps, _ := rate.Float64()
	return fps, true
}

func exportFrameRate(raw string) *big.Rat {
	if len(raw) == 0 || len(raw) > 128 || strings.ContainsAny(raw, "xXpP_") {
		return nil
	}
	parts := strings.Split(raw, "/")
	if len(parts) > 2 {
		return nil
	}
	rate := big.NewRat(1, 1)
	for i, part := range parts {
		v, err := strconv.ParseFloat(part, 64)
		if err != nil || v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
		// Bound rational parsing work while retaining the exact decimal value.
		if index := strings.IndexAny(part, "eE"); index >= 0 {
			exponent, err := strconv.Atoi(part[index+1:])
			if err != nil || exponent < -400 || exponent > 400 {
				return nil
			}
		}
		n, ok := new(big.Rat).SetString(part)
		if !ok {
			return nil
		}
		if i == 0 {
			rate.Set(n)
		} else {
			rate.Quo(rate, n)
		}
	}
	if rate.Cmp(big.NewRat(1000, 1)) > 0 {
		return nil
	}
	fps, _ := rate.Float64()
	if fps <= 0 || math.IsInf(fps, 0) {
		return nil
	}
	return rate
}

// fixedExportFeasible is admission only; real output still needs VerifyExport.
func fixedExportFeasible(masterDur float64, target, sampleRate int, rawFPS string) bool {
	rate := exportFrameRate(rawFPS)
	if rate == nil || target < 1 || target > 600 || sampleRate <= 0 || masterDur <= 0 || math.IsNaN(masterDur) || math.IsInf(masterDur, 0) {
		return false
	}
	frame := new(big.Rat).Inv(rate)
	tolerance := new(big.Rat).Add(frame, big.NewRat(1024, int64(sampleRate)))
	master := new(big.Rat).SetFloat64(masterDur)
	want := big.NewRat(int64(target), 1)
	// Audio may spend one AAC frame after this point. Its source error therefore
	// gets only one video frame, not the entire final tolerance a second time.
	if new(big.Rat).Abs(new(big.Rat).Sub(master, want)).Cmp(frame) > 0 {
		return false
	}
	// Bound either direction of final FPS quantization, without assuming the
	// nearest-frame rounding mode. This also preserves feasible slower draws.
	count := new(big.Rat).Mul(master, rate)
	floor, rem := new(big.Int), new(big.Int)
	floor.QuoRem(count.Num(), count.Denom(), rem)
	ceil := new(big.Int).Set(floor)
	if rem.Sign() != 0 {
		ceil.Add(ceil, big.NewInt(1))
	}
	for _, frames := range []*big.Int{floor, ceil} {
		if frames.Sign() <= 0 {
			return false
		}
		end := new(big.Rat).Mul(new(big.Rat).SetInt(frames), frame)
		if new(big.Rat).Abs(new(big.Rat).Sub(end, want)).Cmp(tolerance) > 0 {
			return false
		}
	}
	return true
}
