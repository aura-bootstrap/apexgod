package dialect

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"apexgod/engine/internal/user/ffmpeg"
	"apexgod/engine/modelclient"
)

func resolveASRVAD(cap modelclient.RuntimeCapability) bool {
	return cap.VADEnabled != nil && *cap.VADEnabled && cap.Component != nil && modelclient.WhisperVADSupported(*cap.Component)
}

func runtimeCapabilitiesWithRetry(ctx context.Context, fetch func(context.Context) (modelclient.RuntimeCapabilities, error)) (modelclient.RuntimeCapabilities, error) {
	var caps modelclient.RuntimeCapabilities
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		caps, err = fetch(ctx)
		if err == nil || !errors.Is(err, modelclient.ErrCenterUnavailable) || ctx.Err() != nil {
			return caps, err
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return modelclient.RuntimeCapabilities{}, ctx.Err()
		case <-timer.C:
		}
	}
	return caps, err
}

func validTaskID(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Run executes one full dialect conversion end-to-end through the model center.
func Run(ctx context.Context, opts Options, logf func(string, ...any)) (*Report, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	totalStart := time.Now()
	rep := &Report{
		Schema:      1,
		Route:       opts.Route,
		Dialect:     opts.Dialect,
		Style:       opts.Style,
		CenterURL:   opts.CenterURL,
		InputVideo:  opts.InputVideo,
		OutputVideo: opts.OutputVideo,
		StartedAt:   totalStart.UTC().Format(time.RFC3339),
	}
	spec, ok := routeRegistry[opts.Route]
	if !ok {
		return nil, fmt.Errorf("unknown dialect route %q", opts.Route)
	}
	if spec.dialectFixed != "" {
		opts.Dialect = spec.dialectFixed
		rep.Dialect = spec.dialectFixed
	}
	if opts.Dialect == "" {
		return nil, errors.New("dialect is required")
	}
	if opts.InputVideo == "" || !filepath.IsAbs(opts.InputVideo) {
		return nil, errors.New("input video must be an absolute path")
	}
	if st, err := os.Stat(opts.InputVideo); err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("input video not found: %s", opts.InputVideo)
	}
	if opts.FfmpegBinDir == "" || opts.WorkDir == "" || opts.OutputVideo == "" {
		return nil, errors.New("work_dir, ffmpeg_bin_dir and output_video are required")
	}
	ff := ffmpeg.NewRunner(opts.FfmpegBinDir)
	for _, b := range []string{ff.FFmpeg, ff.FFprobe} {
		if st, err := os.Stat(b); err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("ffmpeg binary missing: %s", b)
		}
	}
	outAbs, err := filepath.Abs(opts.OutputVideo)
	if err != nil {
		return nil, err
	}
	workAbs, err := filepath.Abs(opts.WorkDir)
	if err != nil {
		return nil, err
	}
	rep.OutputVideo = outAbs
	baseWork := workAbs
	workAbs = filepath.Join(baseWork, "run-"+randomHex(4))
	if err := os.MkdirAll(workAbs, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(outAbs), 0o700); err != nil {
		return nil, err
	}
	taskID := opts.TaskID
	if taskID == "" {
		taskID = "dl-" + randomHex(10)
	}
	if !validTaskID(taskID) {
		return nil, errors.New("invalid task_id")
	}
	maxSeg := opts.MaxSegmentSec
	if maxSeg <= 0 {
		maxSeg = 6.0
	}
	maxChars := opts.MaxChars
	if maxChars <= 0 {
		maxChars = 32
	}
	speaker := opts.Speaker
	if !spec.speakerAllowed {
		speaker = ""
	}
	rep.Speaker = speaker

	// 1. Read capabilities and freeze required scene bindings.
	client, err := modelclient.New(opts.CenterURL)
	if err != nil {
		return nil, fmt.Errorf("model center client: %w", err)
	}
	caps, err := runtimeCapabilitiesWithRetry(ctx, client.RuntimeCapabilities)
	if err != nil {
		return nil, fmt.Errorf("read center capabilities: %w", err)
	}
	rep.InstanceID = caps.InstanceID
	rep.CenterBuild = caps.Build

	needed := []string{"timbre.separate", "highlight.transcribe"}
	if spec.scene != "" {
		needed = append(needed, spec.scene)
	}
	needed = append(needed, spec.extraScenes...)
	for _, st := range spec.steps {
		if st.scene != "" {
			needed = append(needed, st.scene)
		}
	}
	byScene := map[string]modelclient.RuntimeCapability{}
	for _, c := range caps.Capabilities {
		byScene[c.Scene] = c
	}
	compByScene := map[string]modelclient.ExecutionComponentRef{}
	refs := make([]modelclient.ExecutionBindingRef, 0, len(needed))
	sceneNames := make([]string, 0, len(needed))
	seenScene := map[string]bool{}
	for _, scene := range needed {
		if seenScene[scene] {
			continue
		}
		seenScene[scene] = true
		c, exists := byScene[scene]
		if !exists || c.Binding == nil || c.Component == nil {
			return nil, fmt.Errorf("dialect required scene %s has no binding (state missing)", scene)
		}
		if string(c.State) != "available" && string(c.State) != "busy" {
			return nil, fmt.Errorf("dialect required scene %s unavailable: state=%s reason=%s", scene, c.State, c.Reason)
		}
		compByScene[scene] = *c.Component
		refs = append(refs, *c.Binding)
		sceneNames = append(sceneNames, scene)
		rep.Bindings = append(rep.Bindings, BindingRecord{Scene: scene, Ref: *c.Binding, Component: *c.Component})
	}
	if compByScene["highlight.transcribe"].ID != "whisper-batch" {
		return nil, fmt.Errorf("highlight.transcribe must be bound to whisper-batch for segment timestamps, got %s", compByScene["highlight.transcribe"].ID)
	}

	session, err := client.OpenRuntimeSession(ctx, taskID, sceneNames, refs)
	if err != nil {
		return nil, fmt.Errorf("open runtime session: %w", err)
	}
	defer func() { _ = client.CloseRuntimeSession(context.Background(), session) }()
	rt := modelclient.NewRuntimeClient(client)
	defer rt.CloseIdleConnections()

	// 2. Extract audio.
	tEx := time.Now()
	dur0, err := ff.ProbeDuration(ctx, opts.InputVideo)
	if err != nil || dur0 <= 0 || math.IsNaN(dur0) || math.IsInf(dur0, 0) {
		return nil, fmt.Errorf("probe input duration failed: %v", err)
	}
	rep.InputDurationSec = dur0
	masterWAV := filepath.Join(workAbs, "master_48k.wav")
	if err := ff.Run(ctx, []string{"-y", "-i", opts.InputVideo, "-vn", "-ac", "2", "-ar", "48000", "-c:a", "pcm_s16le", masterWAV}, filepath.Join(workAbs, "ffmpeg-extract.log")); err != nil {
		return nil, fmt.Errorf("extract master audio: %w", err)
	}
	var ref44k string
	if spec.needsRef {
		if opts.ReferenceWAV == "" {
			return nil, fmt.Errorf("reference_wav is required for %s route", opts.Route)
		}
		ref44k = filepath.Join(workAbs, "dialect_ref_44k.wav")
		if err := ff.Run(ctx, []string{"-y", "-i", opts.ReferenceWAV, "-vn", "-ac", "2", "-ar", "44100", "-c:a", "pcm_s16le", ref44k}, filepath.Join(workAbs, "ffmpeg-ref.log")); err != nil {
			return nil, fmt.Errorf("prepare reference wav: %w", err)
		}
		rep.ReferenceWAV = opts.ReferenceWAV
	}
	rep.Timings.ExtractMS = msSince(tEx)
	logf("方言[%s/%s] 音频抽取完成 时长=%.2fs 用时=%dms", opts.Route, opts.Dialect, dur0, rep.Timings.ExtractMS)

	// 3. Demucs separation (timbre.separate).
	tSep := time.Now()
	sepBinding, sepComp := *byScene["timbre.separate"].Binding, compByScene["timbre.separate"]
	assetSep, err := uploadWAV(ctx, rt, session, masterWAV)
	if err != nil {
		return nil, err
	}
	vocalsWAV := filepath.Join(workAbs, "vocals.wav")
	bgmWAV := filepath.Join(workAbs, "accompaniment.wav")
	err = runCenterJob(ctx, rt, session, sepBinding, modelclient.RuntimeBody{
		Component: sepComp,
		Separate:  &modelclient.RuntimeAssetInput{AssetID: assetSep.ID},
	}, 30*time.Minute, func(job *modelclient.RuntimeJob, res modelclient.RuntimeResult) error {
		return downloadMedia(ctx, rt, session, job, res, []string{vocalsWAV, bgmWAV}, 44100, 2)
	})
	if err != nil {
		return nil, fmt.Errorf("demucs separate: %w", err)
	}
	rep.Timings.SeparateMS = msSince(tSep)
	logf("方言[%s/%s] 人声分离完成 用时=%dms", opts.Route, opts.Dialect, rep.Timings.SeparateMS)

	// 4. Whisper transcription on vocals (highlight.transcribe).
	tASR := time.Now()
	vocals16k := filepath.Join(workAbs, "vocals_16k.wav")
	if err := ff.Run(ctx, []string{"-y", "-i", vocalsWAV, "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", vocals16k}, filepath.Join(workAbs, "ffmpeg-16k.log")); err != nil {
		return nil, fmt.Errorf("extract 16k mono vocals: %w", err)
	}
	asset16k, err := uploadWAV(ctx, rt, session, vocals16k)
	if err != nil {
		return nil, err
	}
	asrBinding, asrComp := *byScene["highlight.transcribe"].Binding, compByScene["highlight.transcribe"]
	asrVAD := resolveASRVAD(byScene["highlight.transcribe"])
	rep.ASRMode = "cue_mode"
	if asrVAD {
		rep.ASRMode = "silero_vad"
	}
	var items []modelclient.RuntimeTranscriptItem
	err = runCenterJob(ctx, rt, session, asrBinding, modelclient.RuntimeBody{
		Component: asrComp,
		Transcribe: &modelclient.RuntimeTranscribeInput{
			AssetID: asset16k.ID, Stream: false, VAD: asrVAD, CueMode: true, OffsetMS: 0, EpisodeNumber: 1,
		},
	}, 30*time.Minute, func(_ *modelclient.RuntimeJob, res modelclient.RuntimeResult) error {
		if len(res.Items) == 0 {
			return errors.New("empty transcription")
		}
		items = append([]modelclient.RuntimeTranscriptItem(nil), res.Items...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("asr transcribe: %w", err)
	}
	rep.Timings.ASRMS = msSince(tASR)
	segs, dropped := GroupSegments(items, dur0, maxSeg, maxChars)
	for i := range segs {
		segs[i].OrigText = segs[i].Text
	}
	rep.DroppedTinySegments = dropped
	rep.SegmentCount = len(segs)
	if len(segs) == 0 {
		return nil, errors.New("no usable speech segments recognized")
	}
	rep.Segments = make([]SegmentRecord, len(segs))
	for i, s := range segs {
		rep.Segments[i] = SegmentRecord{ID: s.ID, StartMS: s.StartMS, EndMS: s.EndMS, OriginalText: s.Text, FinalText: s.Text}
	}
	logf("方言[%s/%s] ASR完成 模式=%s 原始片段=%d 合并后=%d 丢弃过短=%d 用时=%dms", opts.Route, opts.Dialect, rep.ASRMode, len(items), len(segs), dropped, rep.Timings.ASRMS)

	// 5. Optional LLM dialect text rewrite (qwen3tts route).
	if spec.rewrite != nil {
		tRW := time.Now()
		rwComp := compByScene["dialect.rewrite"]
		orig := append([]modelclient.RuntimeDialectSegment(nil), segs...)
		segs, err = spec.rewrite(ctx, rt, session, *byScene["dialect.rewrite"].Binding, rwComp, opts.Dialect, opts.RewriteVariant, segs)
		rep.Timings.RewriteMS = msSince(tRW)
		if err != nil {
			return nil, fmt.Errorf("dialect rewrite: %w", err)
		}
		if len(segs) != len(orig) {
			return nil, errors.New("rewrite changed segment count")
		}
		for i := range segs {
			if segs[i].ID != orig[i].ID || strings.TrimSpace(segs[i].Text) == "" {
				return nil, errors.New("rewrite returned mismatched segment id/text")
			}
			rep.Segments[i].FinalText = segs[i].Text
		}
		logf("方言[%s/%s] LLM方言改写完成 用时=%dms", opts.Route, opts.Dialect, rep.Timings.RewriteMS)
	}

	// 6. Dialect audio conversion via bound scene(s).
	tCV := time.Now()
	assetVocals, err := uploadWAV(ctx, rt, session, vocalsWAV)
	if err != nil {
		return nil, err
	}
	refAssetID := ""
	if spec.needsRef {
		refAsset, rerr := uploadWAV(ctx, rt, session, ref44k)
		if rerr != nil {
			return nil, rerr
		}
		refAssetID = refAsset.ID
	}
	origVocalsRefID := ""
	steps := spec.steps
	if len(steps) == 0 {
		steps = []routeStep{{scene: spec.scene, speaker: speaker, style: opts.Style}}
	}
	curAssetID := assetVocals.ID
	dubWAV := filepath.Join(workAbs, "dubbed_vocals.wav")
	for si, st := range steps {
		if st.scene == "" {
			return nil, errors.New("route step has empty scene")
		}
		stepAssetID := curAssetID
		if st.useOrigVocals {
			stepAssetID = assetVocals.ID
		}
		stepRefID := refAssetID
		if st.refOrigVocals {
			if origVocalsRefID == "" {
				origRef, oerr := uploadWAV(ctx, rt, session, vocalsWAV)
				if oerr != nil {
					return nil, oerr
				}
				origVocalsRefID = origRef.ID
			}
			stepRefID = origVocalsRefID
		}
		stepSpeaker := speaker
		if st.speaker != "" {
			stepSpeaker = st.speaker
		}
		stepStyle := opts.Style
		if st.style != "" {
			stepStyle = st.style
		}
		cvBinding, cvComp := *byScene[st.scene].Binding, compByScene[st.scene]
		outPath := dubWAV
		if si < len(steps)-1 {
			outPath = filepath.Join(workAbs, fmt.Sprintf("stage%d_vocals.wav", si+1))
		}
		ts0 := time.Now()
		err = runCenterJob(ctx, rt, session, cvBinding, modelclient.RuntimeBody{
			Component: cvComp,
			Dialect: &modelclient.RuntimeDialectInput{
				AssetID:          stepAssetID,
				ReferenceAssetID: stepRefID,
				Dialect:          opts.Dialect,
				Speaker:          stepSpeaker,
				Style:            stepStyle,
				Segments:         segs,
			},
		}, 45*time.Minute, func(job *modelclient.RuntimeJob, res modelclient.RuntimeResult) error {
			return downloadMedia(ctx, rt, session, job, res, []string{outPath}, 44100, 2)
		})
		wall := msSince(ts0)
		rep.StepTimings = append(rep.StepTimings, StepTiming{Scene: st.scene, WallMS: wall})
		if err != nil {
			return nil, fmt.Errorf("dialect convert scene=%s: %w", st.scene, err)
		}
		if si < len(steps)-1 {
			nextAsset, uerr := uploadWAV(ctx, rt, session, outPath)
			if uerr != nil {
				return nil, uerr
			}
			curAssetID = nextAsset.ID
		}
		logf("方言[%s/%s] 阶段%d/%d scene=%s 用时=%dms", opts.Route, opts.Dialect, si+1, len(steps), st.scene, wall)
	}
	rep.Timings.ConvertMS = msSince(tCV)
	if dur0 > 0 {
		rep.RTFConvert = (float64(rep.Timings.ConvertMS) / 1000.0) / dur0
	}
	logf("方言[%s/%s] 方言音频转换完成 用时=%dms RTF=%.3f", opts.Route, opts.Dialect, rep.Timings.ConvertMS, rep.RTFConvert)

	// 7. Mix with original BGM and mux back (video stream copy).
	tMX := time.Now()
	mixedWAV := filepath.Join(workAbs, "mixed.wav")
	fc := "[0:a]aresample=48000,volume=1[a0];[1:a]aresample=48000,volume=1[a1];[a0][a1]amix=inputs=2:duration=first:normalize=0[aout]"
	if err := ff.Run(ctx, []string{"-y", "-i", dubWAV, "-i", bgmWAV, "-filter_complex", fc, "-map", "[aout]", "-ar", "48000", "-c:a", "pcm_s16le", mixedWAV}, filepath.Join(workAbs, "ffmpeg-mix.log")); err != nil {
		return nil, fmt.Errorf("mix stems: %w", err)
	}
	muxArgs := []string{"-y", "-i", opts.InputVideo, "-i", mixedWAV,
		"-map", "0:v:0", "-map", "1:a:0", "-c:v", "copy",
		"-af", "atrim=0:" + trimFloat(dur0), "-c:a", "aac", "-b:a", "192k", outAbs}
	if err := ff.Run(ctx, muxArgs, filepath.Join(workAbs, "ffmpeg-mux.log")); err != nil {
		return nil, fmt.Errorf("mux output: %w", err)
	}
	outDur, err := ff.ProbeDuration(ctx, outAbs)
	if err != nil || outDur <= 0 {
		return nil, fmt.Errorf("probe output duration failed: %v", err)
	}
	rep.OutputDurationSec = outDur
	rep.DurationDiffMS = (outDur - dur0) * 1000.0
	if math.Abs(rep.DurationDiffMS) >= 150 {
		return nil, fmt.Errorf("output duration %.3fs deviates from input %.3fs by %.1fms", outDur, dur0, rep.DurationDiffMS)
	}
	rep.Timings.MixMuxMS = msSince(tMX)
	rep.Timings.TotalMS = msSince(totalStart)
	if dur0 > 0 {
		rep.RTFTotal = (float64(rep.Timings.TotalMS) / 1000.0) / dur0
	}
	rep.InputSHA256, _ = fileSHA256(opts.InputVideo)
	rep.OutputSHA256, _ = fileSHA256(outAbs)
	rep.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	return rep, nil
}
