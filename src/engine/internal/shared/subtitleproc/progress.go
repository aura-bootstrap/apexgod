package subtitleproc

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
)

// StageError is the stable machine-readable code/stage wrapper emitted at the
// subtitle orchestration boundary. Unwrap preserves cancellation and publish
// conflict classification for existing retry and resume behavior.
type StageError struct {
	Code    string `json:"code"`
	StageID string `json:"stageId"`
	Err     error  `json:"-"`
}

const sensitiveKey = `(?:access[_-]?token|refresh[_-]?token|api[_-]?key|cardkey|development\.key|authorization|password|secret|token|key)`

var (
	// JSON string values need their own rule: the quotes around a key must not
	// prevent redaction, and escaped quotes or whitespace must not truncate it.
	sensitiveJSONString = regexp.MustCompile(`(?i)("` + sensitiveKey + `"\s*:\s*)"(?:\\.|[^"\\])*"`)
	sensitiveJSONScalar = regexp.MustCompile(`(?i)("` + sensitiveKey + `"\s*:\s*)[^",}\s]+`)
	// The left boundary prevents ordinary words such as "monkey" from being
	// interpreted as a "key" assignment. Quoted values are consumed as a whole.
	sensitiveQuotedAssignment = regexp.MustCompile(`(?i)(^|[^a-z0-9_.-])(` + sensitiveKey + `)(\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')`)
	sensitiveAssignment       = regexp.MustCompile(`(?i)(^|[^a-z0-9_.-])(` + sensitiveKey + `)(\s*[:=]\s*)(?:bearer\s+)?[^\s,;&}"']+`)
	bearerCredential          = regexp.MustCompile(`(?i)\b(bearer)\s+[a-z0-9._~+/=-]+`)
)

func sanitizedStageMessage(err error) string {
	if err == nil {
		return "未知字幕错误"
	}
	message := sensitiveJSONString.ReplaceAllString(err.Error(), `${1}"[REDACTED]"`)
	message = sensitiveJSONScalar.ReplaceAllString(message, `${1}[REDACTED]`)
	message = sensitiveQuotedAssignment.ReplaceAllString(message, `${1}${2}${3}[REDACTED]`)
	message = sensitiveAssignment.ReplaceAllString(message, `${1}${2}${3}[REDACTED]`)
	return bearerCredential.ReplaceAllString(message, `${1} [REDACTED]`)
}

func (e *StageError) Error() string {
	if e == nil || e.Err == nil {
		return "subtitle_unknown: 未知字幕错误"
	}
	return e.Code + " [" + e.StageID + "]: " + sanitizedStageMessage(e.Err)
}

func (e *StageError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Code    string `json:"code"`
		StageID string `json:"stageId"`
		Message string `json:"message"`
	}{e.Code, e.StageID, sanitizedStageMessage(e.Err)})
}

func (e *StageError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func withStage(code, stage string, err error) error {
	if err == nil {
		return nil
	}
	var existing *StageError
	if errors.As(err, &existing) {
		return err
	}
	return &StageError{Code: code, StageID: stage, Err: err}
}

// Stable stage IDs shared by ordinary compose and both highlight queues.
const (
	StageDetect     = "subtitle_detect"
	StageRepair     = "subtitle_repair"
	StageTranscribe = "subtitle_transcribe"
	StageText       = "subtitle_text"
	StageRender     = "subtitle_render"
	StageVerify     = "subtitle_verify"
)

var orderedStages = [...]string{StageDetect, StageRepair, StageTranscribe, StageText, StageRender, StageVerify}

// StageOrder returns the wire contract in execution order. Remove mode skips
// text/render and off mode never enters Processor; neither reorders the stages.
func StageOrder() []string {
	return append([]string(nil), orderedStages[:]...)
}

func StageIndex(stage string) (int, bool) {
	for index, candidate := range orderedStages {
		if candidate == stage {
			return index, true
		}
	}
	return 0, false
}

// Progress carries measured counters when the underlying stage has a reliable
// total. Pct is normalized to [0,1]; Pct=-1 is the existing indeterminate
// progress contract. SegmentIndex is zero based.
type Progress struct {
	StageID      string
	Stage        string
	Pct          float64
	StagePct     float64
	FramesDone   int
	FramesTotal  int
	EventsDone   int
	EventsTotal  int
	CuesDone     int
	CuesTotal    int
	SegmentIndex int
	SegmentCount int
	CacheHit     bool
}

type progressContextKey struct{}

// WithProgress annotates an execution context, rather than Processor, so a
// shared processor used by concurrent versions never races on a callback or
// version ID.
func WithProgress(ctx context.Context, report func(Progress)) context.Context {
	if report == nil {
		return ctx
	}
	return context.WithValue(ctx, progressContextKey{}, report)
}

func emitProgress(ctx context.Context, update Progress) {
	if report, ok := ctx.Value(progressContextKey{}).(func(Progress)); ok && report != nil {
		if update.Pct > 1 {
			update.Pct = 1
		}
		if update.Pct < 0 && update.Pct != -1 {
			update.Pct = 0
		}
		report(update)
	}
}

var stageBases = [...]float64{0, .15, .45, .60, .70, .90}
var stageEnds = [...]float64{.15, .45, .60, .70, .90, 1}

func reportStageProgress(ctx context.Context, update Progress, segment, segments int) Progress {
	if update.Pct > 1 {
		update.Pct = 1
	}
	if update.Pct < 0 && update.Pct != -1 {
		update.Pct = 0
	}
	update.StagePct = update.Pct
	if update.Pct >= 0 {
		if stage, ok := StageIndex(update.StageID); ok {
			if segments < 1 {
				segments = 1
			}
			if segment < 0 {
				segment = 0
			}
			if segment >= segments {
				segment = segments - 1
			}
			if segments > 1 && (update.StageID == StageDetect || update.StageID == StageRepair) {
				// Cleaning executes detect+repair for one segment before advancing
				// to the next. Reserve each segment's combined 0..45% slice so the
				// next segment's detection cannot move total progress backwards.
				repairStage, _ := StageIndex(StageRepair)
				detectStage, _ := StageIndex(StageDetect)
				segmentBase := stageEnds[repairStage] * float64(segment) / float64(segments)
				update.Pct = segmentBase + (stageEnds[stage]-stageBases[stage])*update.Pct/float64(segments)
				if update.StageID == StageRepair {
					update.Pct += (stageEnds[detectStage] - stageBases[detectStage]) / float64(segments)
				}
			} else {
				fraction := (float64(segment) + update.Pct) / float64(segments)
				update.Pct = stageBases[stage] + (stageEnds[stage]-stageBases[stage])*fraction
			}
		}
	}
	emitProgress(ctx, update)
	return update
}

// ReportProgress lets center adapters forward measured runtime progress through
// the same per-version context without sharing mutable Processor callbacks.
func ReportProgress(ctx context.Context, update Progress) {
	reportStageProgress(ctx, update, 0, 1)
}

func cleanProgress(ctx context.Context, update Progress, segment, segments int) Progress {
	update.SegmentIndex = segment
	update.SegmentCount = segments
	return reportStageProgress(ctx, update, segment, segments)
}
