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
