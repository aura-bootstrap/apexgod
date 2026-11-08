package analysis

import (
	"fmt"

	"fengshen-slicer/generation_server/highlight/domain"
)

// Options contains every public parameter used by highlight analysis. The zero
// Options value selects DefaultOptions. A non-zero value is a complete config:
// start with DefaultOptions when overriding only some fields, including when an
// override intentionally uses a valid zero value.
type Options struct {
	CandidateMinSec            float64
	CandidateTargetSec         float64
	CandidateMaxSec            float64
	LongShotStepSec            float64
	MinCandidateStartGapSec    float64
	StatementPauseSec          float64
	MaxContextExpansionSec     float64
	MaxEventDurationSec        float64
	MaxLeadSec                 float64
	MaxTrailSec                float64
	MinMeanWordProbability     float64
	MinBoundaryWordProbability float64
	DuplicateOverlapRatio      float64
}

// DefaultOptions preserves the analysis behavior that predates configuration.
func DefaultOptions() Options {
	return Options{
		CandidateMinSec:            MinCandidateDurationSec,
		CandidateTargetSec:         DefaultCandidateWindowSec,
		CandidateMaxSec:            MaxCandidateDurationSec,
		LongShotStepSec:            LongShotStrideSec,
		MinCandidateStartGapSec:    MinCandidateDurationSec,
		StatementPauseSec:          SentenceGapSec,
		MaxContextExpansionSec:     MaxExtensionSec,
		MaxEventDurationSec:        MaxClipSec,
		MaxLeadSec:                 0.12,
		MaxTrailSec:                0.20,
		MinMeanWordProbability:     0.5,
		MinBoundaryWordProbability: 0.35,
		DuplicateOverlapRatio:      0.5,
	}
}

// WithDefaults resolves the backward-compatible zero value. Non-zero options
// are returned unchanged so valid explicit zero fields are not erased.
func (o Options) WithDefaults() Options {
	if o == (Options{}) {
		return DefaultOptions()
	}
	return o
}

// Validate applies the public analysis-config contract. Candidate worker count
// belongs to pipeline execution and is deliberately not part of this layer.
func (o Options) Validate() error {
	o = o.WithDefaults()
	if !domain.Finite(o.CandidateMinSec) || !domain.Finite(o.CandidateTargetSec) || !domain.Finite(o.CandidateMaxSec) ||
		o.CandidateMinSec <= 0 || o.CandidateMinSec > o.CandidateTargetSec ||
		o.CandidateTargetSec > o.CandidateMaxSec || o.CandidateMaxSec > 600 {
		return fmt.Errorf("candidate_min_sec/candidate_target_sec/candidate_max_sec 须满足 0 < min <= target <= max <= 600")
	}
	if err := validateOptionRange("long_shot_step_sec", o.LongShotStepSec, 1, o.CandidateMaxSec); err != nil {
		return err
	}
	if err := validateOptionRange("min_candidate_start_gap_sec", o.MinCandidateStartGapSec, 0, o.CandidateMaxSec); err != nil {
		return err
	}
	if err := validateOptionRange("statement_pause_sec", o.StatementPauseSec, 0, 10); err != nil {
		return err
	}
	if err := validateOptionRange("max_context_expansion_sec", o.MaxContextExpansionSec, 0, 60); err != nil {
		return err
	}
	if err := validateOptionRange("max_event_duration_sec", o.MaxEventDurationSec, o.CandidateMaxSec, 600); err != nil {
		return err
	}
	if err := validateOptionRange("max_lead_sec", o.MaxLeadSec, 0, 5); err != nil {
		return err
	}
	if err := validateOptionRange("max_trail_sec", o.MaxTrailSec, 0, 5); err != nil {
		return err
	}
	if err := validateOptionRange("min_mean_word_probability", o.MinMeanWordProbability, 0, 1); err != nil {
		return err
	}
	if err := validateOptionRange("min_boundary_word_probability", o.MinBoundaryWordProbability, 0, 1); err != nil {
		return err
	}
	if err := validateOptionRange("duplicate_overlap_ratio", o.DuplicateOverlapRatio, 0, 1); err != nil {
		return err
	}
	return nil
}

func validatedOptions(o Options) (Options, error) {
	o = o.WithDefaults()
	if err := o.Validate(); err != nil {
		return Options{}, err
	}
	return o, nil
}

func validateOptionRange(name string, value, minimum, maximum float64) error {
	if !domain.Finite(value) || value < minimum || value > maximum {
		return fmt.Errorf("%s 须在 %g..%g 之间", name, minimum, maximum)
	}
	return nil
}

const (
	DefaultAudioCandidateWorkers = 2
	MaxAudioCandidateWorkers     = 4
	MaxAudioCandidatesPerEpisode = 9999
)

// AudioCandidateOptions is the public recall configuration. Analysis contains
// the versioned duration/pause/context/gap fields; the additional fields keep
// per-episode recall limits and worker concurrency explicit without making the
// deterministic builder spawn goroutines. LocalVisionAvailable must be true
// only after an explicitly enabled, validated local vision reviewer is usable.
type AudioCandidateOptions struct {
	Analysis                Options
	MaxCandidatesPerEpisode int
	CandidateWorkers        int
	LocalVisionAvailable    bool
}

func DefaultAudioCandidateOptions() AudioCandidateOptions {
	return AudioCandidateOptions{
		Analysis:         DefaultOptions(),
		CandidateWorkers: DefaultAudioCandidateWorkers,
	}
}

// WithDefaults resolves only fields whose zero value means unspecified. A zero
// per-episode candidate limit intentionally means unlimited at recall; final
// highlight selection retains its independent per-episode limit.
func (o AudioCandidateOptions) WithDefaults() AudioCandidateOptions {
	o.Analysis = o.Analysis.WithDefaults()
	if o.CandidateWorkers == 0 {
		o.CandidateWorkers = DefaultAudioCandidateWorkers
	}
	return o
}

func (o AudioCandidateOptions) Validate() error {
	o = o.WithDefaults()
	if err := o.Analysis.Validate(); err != nil {
		return err
	}
	if o.Analysis.LongShotStepSec > o.Analysis.CandidateTargetSec {
		return fmt.Errorf("long_shot_step_sec 不得大于 candidate_target_sec，长语音窗口必须连续或有重叠")
	}
	if o.MaxCandidatesPerEpisode < 0 || o.MaxCandidatesPerEpisode > MaxAudioCandidatesPerEpisode {
		return fmt.Errorf("max_candidates_per_episode 须为 0..%d", MaxAudioCandidatesPerEpisode)
	}
	if o.CandidateWorkers < 1 || o.CandidateWorkers > MaxAudioCandidateWorkers {
		return fmt.Errorf("candidate_workers 须为 1..%d", MaxAudioCandidateWorkers)
	}
	return nil
}

// WorkerCount exposes the validated public concurrency value for the pipeline
// adapter. Building candidates itself remains deterministic and single-threaded.
func (o AudioCandidateOptions) WorkerCount() int {
	return o.WithDefaults().CandidateWorkers
}
