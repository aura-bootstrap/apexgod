package engine

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"fengshen-slicer/engine/internal/user/config"
)

func validateFixedExportDuration(seconds int) error {
	if seconds < 0 || seconds > 600 {
		return fmt.Errorf("fixed export duration must be 0 or 1..600 seconds: %d", seconds)
	}
	return nil
}

func fixedExportConfig(cfg *config.Config, seconds int) *config.Config {
	out := *cfg
	out.FixedExportDurationSec = seconds
	out.Clip.Cropping.Mode = "full"
	out.Clip.Cropping.MaxHeadTrimSec = 0
	out.Clip.Cropping.MicroSegmentCount = config.RangeF{Min: 1, Max: 1}
	out.Clip.Bookends.IntroEnabled = false
	out.Clip.Bookends.OutroEnabled = false
	out.Overlay.TemplateFusion.Enabled = false
	out.Dedup.ContainerDuration.DeclaredDurationSec = config.RangeF{}
	out.Dedup.AudioAdjustment.TempoJitterRatio = 0
	return &out
}

// Only a frame plus one AAC frame is allowed here. Final export verification
// remains the caller's responsibility through ValidateOutput.
func fixedExportTolerance(cfg *config.Config) float64 {
	var slowest float64
	consider := func(candidates []string) {
		for _, candidate := range candidates {
			numerator, denominator, rational := strings.Cut(strings.TrimSpace(candidate), "/")
			fps, err := strconv.ParseFloat(numerator, 64)
			if err != nil {
				continue
			}
			if rational {
				den, err := strconv.ParseFloat(denominator, 64)
				if err != nil || den <= 0 {
					continue
				}
				fps /= den
			}
			if fps > 0 && !math.IsNaN(fps) && !math.IsInf(fps, 0) && (slowest == 0 || fps < slowest) {
				slowest = fps
			}
		}
	}
	consider(cfg.Dedup.TemporalProcessing.FrameRateCandidatesFPS)
	if cfg.Dedup.TemporalProcessing.DropProbability > 0 {
		consider(cfg.Dedup.TemporalProcessing.DropCandidatesFPS)
	}
	if slowest == 0 {
		slowest = 25
	}
	rate := cfg.Spec.OutputSpec.AudioSampleRateHz
	if rate <= 0 {
		rate = 48000
	}
	return 1/slowest + 1024/float64(rate)
}

func validateFixedExportMaster(cfg *config.Config, duration float64) error {
	if cfg.FixedExportDurationSec == 0 {
		return nil
	}
	if math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0 || math.Abs(duration-float64(cfg.FixedExportDurationSec)) > fixedExportTolerance(cfg) {
		return fmt.Errorf("master duration %.6fs does not match fixed export %ds", duration, cfg.FixedExportDurationSec)
	}
	return nil
}
