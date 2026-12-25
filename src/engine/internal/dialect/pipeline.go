// Package dialect runs short-drama dialogue dialect conversion strictly through
// the model center's runtime session, asset and job APIs. It never loads models
// in-process or spawns model executables directly.
package dialect

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"apexgod/engine/modelclient"
)

type Options struct {
	Route          string  `json:"route"`      // s2s | cosy3 | qwen3tts
	Dialect        string  `json:"dialect"`    // sichuan | cantonese | dongbei | beijing | ...
	CenterURL      string  `json:"center_url"` // explicit lab center URL
	InputVideo     string  `json:"input_video"`
	OutputVideo    string  `json:"output_video"`
	WorkDir        string  `json:"work_dir"`
	FfmpegBinDir   string  `json:"ffmpeg_bin_dir"`
	ReferenceWAV   string  `json:"reference_wav"` // required for s2s
	Speaker        string  `json:"speaker"`       // optional override (qwen3tts)
	Style          string  `json:"style"`         // optional style tag
	MaxSegmentSec  float64 `json:"max_segment_sec"`
	MaxChars       int     `json:"max_chars"`
	TaskID         string  `json:"task_id"`
	RewriteVariant string  `json:"rewrite_variant,omitempty"`
}

type SegmentRecord struct {
	ID           string `json:"id"`
	StartMS      int64  `json:"start_ms"`
	EndMS        int64  `json:"end_ms"`
	OriginalText string `json:"original_text"`
	FinalText    string `json:"final_text"`
}

type BindingRecord struct {
	Scene     string                            `json:"scene"`
	Ref       modelclient.ExecutionBindingRef   `json:"binding"`
	Component modelclient.ExecutionComponentRef `json:"component"`
}

type StageTimings struct {
	ExtractMS  int64 `json:"extract_ms"`
	SeparateMS int64 `json:"separate_ms"`
	ASRMS      int64 `json:"asr_ms"`
	RewriteMS  int64 `json:"rewrite_ms"`
	ConvertMS  int64 `json:"convert_ms"`
	MixMuxMS   int64 `json:"mix_mux_ms"`
	TotalMS    int64 `json:"total_ms"`
}

type StepTiming struct {
	Scene  string `json:"scene"`
	WallMS int64  `json:"wall_ms"`
}

type routeStep struct {
	scene         string
	speaker       string
	style         string
	refOrigVocals bool
	useOrigVocals bool
}

type VramReport struct {
	Source           string `json:"source"`
	SampleIntervalMS int    `json:"sample_interval_ms"`
	Samples          int    `json:"samples"`
	BaselineUsedMiB  int    `json:"baseline_used_mib"`
	PeakUsedMiB      int    `json:"peak_used_mib"`
	PeakDeltaMiB     int    `json:"peak_delta_mib"`
	AfterJobUsedMiB  int    `json:"after_job_used_mib"`
}

type Report struct {
	Schema              int             `json:"schema"`
	Route               string          `json:"route"`
	Dialect             string          `json:"dialect"`
	Speaker             string          `json:"speaker,omitempty"`
	Style               string          `json:"style,omitempty"`
	CenterURL           string          `json:"center_url"`
	InstanceID          string          `json:"instance_id,omitempty"`
	CenterBuild         string          `json:"center_build,omitempty"`
	InputVideo          string          `json:"input_video"`
	OutputVideo         string          `json:"output_video"`
	InputSHA256         string          `json:"input_sha256"`
	OutputSHA256        string          `json:"output_sha256"`
	InputDurationSec    float64         `json:"input_duration_sec"`
	OutputDurationSec   float64         `json:"output_duration_sec"`
	DurationDiffMS      float64         `json:"duration_diff_ms"`
	SegmentCount        int             `json:"segment_count"`
	DroppedTinySegments int             `json:"dropped_tiny_segments"`
	ASRMode             string          `json:"asr_mode,omitempty"`
	Timings             StageTimings    `json:"timings"`
	RTFConvert          float64         `json:"rtf_convert"`
	RTFTotal            float64         `json:"rtf_total"`
	ReferenceWAV        string          `json:"reference_wav,omitempty"`
	ReferenceNote       string          `json:"reference_note,omitempty"`
	Bindings            []BindingRecord `json:"bindings"`
	StepTimings         []StepTiming    `json:"step_timings,omitempty"`
	Segments            []SegmentRecord `json:"segments"`
	Vram                *VramReport     `json:"vram,omitempty"`
	StartedAt           string          `json:"started_at"`
	FinishedAt          string          `json:"finished_at"`
}

type routeSpec struct {
	scene          string
	extraScenes    []string
	needsRef       bool
	speakerAllowed bool
	dialectFixed   string
	steps          []routeStep
	rewrite        func(context.Context, *modelclient.RuntimeClient, *modelclient.RuntimeSessionHandle, modelclient.ExecutionBindingRef, modelclient.ExecutionComponentRef, string, string, []modelclient.RuntimeDialectSegment) ([]modelclient.RuntimeDialectSegment, error)
}

var routeRegistry = map[string]routeSpec{}

func registerRoute(key string, spec routeSpec) {
	routeRegistry[key] = spec
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func msSince(t time.Time) int64 { return time.Since(t).Milliseconds() }

func runCenterJob(ctx context.Context, rt *modelclient.RuntimeClient, session *modelclient.RuntimeSessionHandle, binding modelclient.ExecutionBindingRef, body modelclient.RuntimeBody, timeout time.Duration, consume func(*modelclient.RuntimeJob, modelclient.RuntimeResult) error) (err error) {
	jctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reqID := randomHex(32)
	job, err := rt.Submit(jctx, session, reqID, binding, body)
	if err != nil {
		return fmt.Errorf("submit scene %s: %w", binding.Scene, err)
	}
	defer func() {
		if err != nil {
			cctx, ccancel := context.WithTimeout(context.Background(), 3*time.Second)
			_, _ = rt.Cancel(cctx, session, job)
			ccancel()
		}
	}()

	for {
		snap, qerr := rt.Query(jctx, session, job)
		if qerr != nil {
			return fmt.Errorf("query scene %s: %w", binding.Scene, qerr)
		}
		switch string(snap.State) {
		case "succeeded":
			goto terminalOK
		case "failed", "cancelled":
			return fmt.Errorf("center job scene=%s state=%s code=%s", binding.Scene, snap.State, snap.Code)
		}
		select {
		case <-jctx.Done():
			return jctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}

terminalOK:
	res, err := rt.Result(jctx, session, job)
	if err != nil {
		return fmt.Errorf("result scene %s: %w", binding.Scene, err)
	}
	if consume != nil {
		if err = consume(job, res); err != nil {
			return err
		}
	}
	ack, err := rt.Acknowledge(jctx, session, job)
	if err != nil {
		return fmt.Errorf("ack scene %s: %w", binding.Scene, err)
	}
	if !ack.Acknowledged {
		return errors.New("center_ack_missing")
	}
	return nil
}

func uploadWAV(ctx context.Context, rt *modelclient.RuntimeClient, session *modelclient.RuntimeSessionHandle, path string) (modelclient.RuntimeAsset, error) {
	f, err := os.Open(path)
	if err != nil {
		return modelclient.RuntimeAsset{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= 44 || st.Size() > 1<<30 {
		return modelclient.RuntimeAsset{}, fmt.Errorf("invalid wav size for %s", path)
	}
	a, err := rt.Upload(ctx, session, "audio/wav", st.Size(), f)
	if err != nil {
		return a, fmt.Errorf("upload wav: %w", err)
	}
	return a, nil
}

func downloadMedia(ctx context.Context, rt *modelclient.RuntimeClient, session *modelclient.RuntimeSessionHandle, job *modelclient.RuntimeJob, res modelclient.RuntimeResult, paths []string, wantRate, wantChannels int) error {
	if len(res.Media) != len(paths) {
		return fmt.Errorf("media count mismatch got=%d want=%d", len(res.Media), len(paths))
	}
	created := make([]string, 0, len(paths))
	ok := false
	defer func() {
		if !ok {
			for _, p := range created {
				_ = os.Remove(p)
			}
		}
	}()
	for i, m := range res.Media {
		if m.SampleRate != wantRate || m.Channels != wantChannels || m.ID == "" {
			return fmt.Errorf("media properties mismatch idx=%d rate=%d ch=%d", i, m.SampleRate, m.Channels)
		}
		if err := os.MkdirAll(filepath.Dir(paths[i]), 0o700); err != nil {
			return err
		}
		f, err := os.OpenFile(paths[i], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		created = append(created, paths[i])
		dlErr := rt.DownloadWAV(ctx, session, job, m.ID, f)
		st, statErr := f.Stat()
		closeErr := f.Close()
		if dlErr != nil || statErr != nil || closeErr != nil {
			return fmt.Errorf("download wav failed: %v %v %v", dlErr, statErr, closeErr)
		}
		wantBytes, perr := strconv.ParseInt(m.Bytes, 10, 64)
		if perr != nil || st.Size() != wantBytes || wantBytes <= 44 {
			return fmt.Errorf("downloaded wav size mismatch got=%d want=%s", st.Size(), m.Bytes)
		}
	}
	ok = true
	return nil
}

func cleanCueText(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

func sentenceFinal(s string) bool {
	t := strings.TrimRight(s, " \t\r\n\"'”’")
	if t == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(t)
	return strings.ContainsRune("。！？!?…", r)
}

// GroupSegments merges ASR fragments into natural non-overlapping dialogue cues.
func GroupSegments(items []modelclient.RuntimeTranscriptItem, durSec, maxSegSec float64, maxChars int) ([]modelclient.RuntimeDialectSegment, int) {
	if maxSegSec <= 0 {
		maxSegSec = 6.0
	}
	if maxChars <= 0 {
		maxChars = 32
	}
	// Count tiny fragments dropped once for reporting.
	droppedTiny := 0
	for _, it := range items {
		if cleanCueText(it.Text) == "" {
			continue
		}
		if it.EndSec-it.StartSec < 0.12 {
			droppedTiny++
		}
	}
	out := groupOnce(items, durSec, maxSegSec, maxChars)
	for iter := 0; len(out) > 128 && iter < 24; iter++ {
		maxSegSec *= 1.5
		maxChars = int(float64(maxChars) * 1.4)
		out = groupOnce(items, durSec, maxSegSec, maxChars)
	}
	for len(out) > 128 {
		// Deterministically merge the closest adjacent pair.
		best := 0
		bestGap := math.MaxFloat64
		for i := 0; i+1 < len(out); i++ {
			gap := float64(out[i+1].StartMS-out[i].EndMS) / 1000.0
			if gap < bestGap {
				bestGap, best = gap, i
			}
		}
		mergedEnd := out[best+1].EndMS
		mergedText := cleanCueText(out[best].Text + out[best+1].Text)
		out[best].EndMS = mergedEnd
		out[best].Text = mergedText
		out = append(out[:best+1], out[best+2:]...)
	}
	return out, droppedTiny
}

func groupOnce(items []modelclient.RuntimeTranscriptItem, durSec, maxSegSec float64, maxChars int) []modelclient.RuntimeDialectSegment {
	sorted := append([]modelclient.RuntimeTranscriptItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartSec < sorted[j].StartSec })

	type rawCue struct {
		start float64
		end   float64
		text  string
	}
	var raw []rawCue
	durMS := int64(math.Round(durSec * 1000))
	for _, it := range sorted {
		text := cleanCueText(it.Text)
		if text == "" {
			continue
		}
		s, e := it.StartSec, it.EndSec
		if s < 0 {
			s = 0
		}
		if durSec > 0 && e > durSec {
			e = durSec
		}
		if e-s < 0.12 {
			continue
		}
		if len(raw) > 0 {
			last := &raw[len(raw)-1]
			gap := s - last.end
			if gap <= 0.3 && !sentenceFinal(last.text) && (e-last.start) <= maxSegSec && utf8.RuneCountInString(last.text+text) <= maxChars {
				last.end = e
				last.text = last.text + text
				continue
			}
		}
		raw = append(raw, rawCue{start: s, end: e, text: text})
	}
	out := make([]modelclient.RuntimeDialectSegment, 0, len(raw))
	var prevEndMS int64
	for _, r := range raw {
		startMS := int64(math.Round(r.start * 1000))
		endMS := int64(math.Round(r.end * 1000))
		if startMS < prevEndMS {
			startMS = prevEndMS
		}
		if durMS > 0 && endMS > durMS {
			endMS = durMS
		}
		if endMS > 86400000 {
			endMS = 86400000
		}
		if endMS-startMS < 200 || startMS >= 86400000 {
			continue
		}
		out = append(out, modelclient.RuntimeDialectSegment{
			ID:      fmt.Sprintf("seg-%04d", len(out)+1),
			StartMS: startMS,
			EndMS:   endMS,
			Text:    r.text,
		})
		prevEndMS = endMS
	}
	return out
}

func trimFloat(d float64) string {
	return strconv.FormatFloat(d, 'f', 3, 64)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
