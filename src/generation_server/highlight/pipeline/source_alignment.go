package pipeline

import (
	"context"
	"math"

	"fengshen-slicer/generation_server/highlight/audio"
	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/duration"
	"fengshen-slicer/generation_server/highlight/media"
)

func cutSourceVersion(e *domain.SourceCutEvidence) string {
	if e == nil {
		return ""
	}
	return e.SourceVersion
}

func alignExportSource(ctx context.Context, ep domain.Episode, p duration.Candidate, h domain.HighlightSegment, units []domain.SpeechUnit, tr domain.Transcript, a audio.AudioAnalysis, d Dependencies) (duration.Candidate, *domain.SourceCutEvidence, bool) {
	reader, ok := d.Media.(media.SourceFrameReader)
	if !ok {
		return p, nil, false
	}
	budget := float64(p.FPS.Den) / float64(p.FPS.Num)
	lo := math.Max(a.Coverage.StartSec, p.StartSeconds-budget)
	hi := math.Min(a.Coverage.EndSec, p.EndSeconds+budget)
	w, err := reader.SourceFrames(ctx, ep.VideoPath, lo, hi)
	if err != nil {
		return p, nil, false
	}
	legal := func(t float64) bool {
		if t < a.Coverage.StartSec || t > a.Coverage.EndSec {
			return false
		}
		safe := false
		for _, group := range [][]domain.AudioInterval{a.Silence, a.Pauses} {
			for _, v := range group {
				if t >= v.StartSec && t <= v.EndSec {
					safe = true
				}
			}
		}
		if !safe {
			return false
		}
		for _, u := range units {
			if t > u.StartSec && t < u.EndSec {
				return false
			}
		}
		for _, item := range tr.Items {
			if t > item.StartSec && t < item.EndSec {
				return false
			}
			for _, word := range item.Words {
				if t > word.StartSec && t < word.EndSec {
					return false
				}
			}
		}
		for _, v := range a.Overlaps {
			if t > v.StartSec && t < v.EndSec {
				return false
			}
		}
		return true
	}
	best := math.Inf(1)
	var evidence *domain.SourceCutEvidence
	for _, s := range w.Frames {
		if math.Abs(s.Seconds-p.StartSeconds) > budget || s.Seconds > h.StartSec || !legal(s.Seconds) {
			continue
		}
		for _, e := range w.Frames {
			if math.Abs(e.Seconds-p.EndSeconds) > budget || e.Seconds < h.EndSec || e.Seconds <= s.Seconds || !legal(e.Seconds) || math.Abs(e.Seconds-s.Seconds-float64(p.TargetSeconds)) > budget {
				continue
			}
			delta := math.Abs(s.Seconds-p.StartSeconds) + math.Abs(e.Seconds-p.EndSeconds)
			if delta < best {
				best = delta
				evidence = w.Evidence(s, e)
			}
		}
	}
	if evidence == nil {
		return p, nil, false
	}
	p.StartSeconds, p.EndSeconds = evidence.StartSeconds, evidence.EndSeconds
	p.RequiresReconfirmation = true
	return p, evidence, true
}
