package runtimeadapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aura-bootstrap/fengshen_model_center/internal/bindings"
	"github.com/aura-bootstrap/fengshen_model_center/internal/componentprotocol"
	"github.com/aura-bootstrap/fengshen_model_center/internal/components"
	"github.com/aura-bootstrap/fengshen_model_center/internal/integration"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeassets"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimejobs"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeprocess"
	"github.com/aura-bootstrap/fengshen_model_center/internal/upstream/highlight/domain"
	"github.com/aura-bootstrap/fengshen_model_center/internal/upstream/highlight/scoring"
)

var errLlamaBinding = errors.New("center_model_incompatible")

// Local diagnostics retain only allowlisted enums and numbers, never the cause.
// Keep fields private so JSON and the HTTP error boundary remain unchanged.
type llamaInferenceError struct {
	kind                   scoring.ErrorKind
	code                   string
	statusCode             int
	attempts               int
	parseCategory          scoring.ParseCategory
	finishReason           scoring.FinishReason
	contentLength          int
	eventCategory          scoring.EventCategory
	eventCount             int
	invalidEventCount      int
	firstInvalidEventIndex int
	scoreField             scoring.ScoreField
	scoreReason            scoring.ScoreReason
}

func (*llamaInferenceError) Error() string { return "center_llama_inference_failed" }

// detail renders only the allowlisted enums/numbers for the local operator log.
// It never includes the prompt, the model output or the underlying cause text.
func (e *llamaInferenceError) detail() string {
	return fmt.Sprintf("kind=%s code=%s status=%d attempts=%d parse=%s finish=%s content_len=%d event_cat=%s events=%d invalid=%d first_invalid=%d score_field=%s score_reason=%s",
		e.kind, e.code, e.statusCode, e.attempts, e.parseCategory, e.finishReason, e.contentLength,
		e.eventCategory, e.eventCount, e.invalidEventCount, e.firstInvalidEventIndex, e.scoreField, e.scoreReason)
}

// llamaSessionAlive reports whether a failed inference still left a usable
// llama-server. A bad/truncated generation (protocol/JSON failure) means the
// server answered with 200 and stays loaded; HTTP errors, timeouts and
// transport failures tear the shared session down per the adapter contract.
func llamaSessionAlive(err error) bool {
	var inf *llamaInferenceError
	if errors.As(err, &inf) && inf != nil {
		switch inf.kind {
		case scoring.ErrorKindProtocol, scoring.ErrorKindJSON:
			return true
		}
	}
	return false
}

func llamaInferenceFailure(err error) *llamaInferenceError {
	diagnostic := &llamaInferenceError{}
	var classified *scoring.Error
	if !errors.As(err, &classified) || classified == nil {
		return diagnostic
	}
	switch classified.Kind {
	case scoring.ErrorKindConfig, scoring.ErrorKindRequest, scoring.ErrorKindTransport,
		scoring.ErrorKindTimeout, scoring.ErrorKindCanceled, scoring.ErrorKindHTTP,
		scoring.ErrorKindProtocol, scoring.ErrorKindJSON, scoring.ErrorKindUnauthorized,
		scoring.ErrorKindQuota, scoring.ErrorKindAudioAnalysis, scoring.ErrorKindTranscript,
		scoring.ErrorKindLocalModelConfig, scoring.ErrorKindLocalEndpoint, scoring.ErrorKindLocalSecret,
		scoring.ErrorKindLocalModel, scoring.ErrorKindAudioFeatures, scoring.ErrorKindAnalysisChain,
		scoring.ErrorKindAmbiguousExecution, scoring.ErrorKindLocalVision:
		diagnostic.kind = classified.Kind
	}
	switch classified.Code {
	case scoring.CodeConfigInvalid, scoring.CodeRequestInvalid, scoring.CodeUnauthorized,
		scoring.CodeQuotaExceeded, scoring.CodeProviderTimeout, scoring.CodeProviderUnavailable,
		scoring.CodeResponseInvalid, scoring.CodeCanceled, scoring.CodeAudioAnalysisFailed,
		scoring.CodeTranscriptFailed, scoring.CodeLocalModelConfigInvalid, scoring.CodeLocalEndpointRejected,
		scoring.CodeLocalSecretUnavailable, scoring.CodeLocalModelUnavailable, scoring.CodeAudioFeaturesInvalid,
		scoring.CodeAnalysisChainInvalid, scoring.CodeAmbiguousExecution, scoring.CodeLocalVisionFailed:
		diagnostic.code = classified.Code
	}
	diagnostic.statusCode = classified.StatusCode
	diagnostic.attempts = classified.Attempts
	diagnostic.parseCategory = classified.ParseCategory()
	diagnostic.finishReason = classified.FinishReason()
	diagnostic.contentLength = classified.ContentLength()
	switch category := classified.EventCategory(); category {
	case scoring.EventObject, scoring.EventDecode, scoring.EventScore, scoring.EventTitle,
		scoring.EventReason, scoring.EventTags, scoring.EventBool,
		scoring.EventRecommendedPair, scoring.EventRecommendedRange:
		diagnostic.eventCategory = category
	}
	diagnostic.eventCount = classified.EventCount()
	diagnostic.invalidEventCount = classified.InvalidEventCount()
	diagnostic.firstInvalidEventIndex = classified.FirstInvalidEventIndex()
	if diagnostic.eventCategory == scoring.EventScore {
		switch field := classified.ScoreField(); field {
		case scoring.ScoreFieldHighlight, scoring.ScoreFieldConflict, scoring.ScoreFieldEmotion,
			scoring.ScoreFieldReversal, scoring.ScoreFieldVisual, scoring.ScoreFieldHook, scoring.ScoreFieldCompleteness:
			diagnostic.scoreField = field
		}
		switch reason := classified.ScoreReason(); reason {
		case scoring.ScoreReasonMissing, scoring.ScoreReasonNull, scoring.ScoreReasonOutOfRange:
			diagnostic.scoreReason = reason
		}
	}
	return diagnostic
}

type llamaResultError struct {
	eventCategory     string
	eventCount        int
	invalidEventCount int
}

func (*llamaResultError) Error() string { return "center_result_invalid" }

func llamaResultFailure(events []*scoring.RawEvent, input runtimejobs.ScoreInput) *llamaResultError {
	diagnostic := &llamaResultError{eventCategory: "unknown", eventCount: len(events)}
	if events == nil {
		diagnostic.eventCategory = "nil"
		return diagnostic
	}
	if len(events) > 128 {
		diagnostic.eventCategory = "events_limit"
	}
	for _, event := range events {
		category := llamaResultEventCategory(event, input)
		if category != "" {
			if diagnostic.invalidEventCount == 0 && diagnostic.eventCategory == "unknown" {
				diagnostic.eventCategory = category
			}
			diagnostic.invalidEventCount++
		}
	}
	return diagnostic
}

func llamaResultEventCategory(event *scoring.RawEvent, input runtimejobs.ScoreInput) string {
	if event == nil {
		return "nil"
	}
	for _, score := range []float64{event.HighlightScore, event.ConflictScore, event.EmotionScore, event.ReversalScore, event.VisualScore, event.HookScore, event.CompletenessScore} {
		if !(score >= 0 && score <= 1) {
			return "unknown"
		}
	}
	textValid := func(text string) bool {
		return utf8.ValidString(text) && strings.TrimSpace(text) != "" && len(text) <= 8192
	}
	if !textValid(event.Title) || !textValid(event.Reason) {
		return "text"
	}
	if event.Tags == nil || len(event.Tags) > 128 {
		return "tags"
	}
	for _, tag := range event.Tags {
		if !textValid(tag) {
			return "tags"
		}
	}
	if (event.StartUnitID == nil) != (event.EndUnitID == nil) {
		return "id_pair"
	}
	if (event.RecommendedStartSec == nil) != (event.RecommendedEndSec == nil) {
		return "seconds_range"
	}
	if event.StartUnitID != nil {
		start, end := -1, -1
		for i, unit := range input.EligibleUnits {
			if unit.ID == *event.StartUnitID {
				start = i
			}
			if unit.ID == *event.EndUnitID {
				end = i
			}
		}
		if start < 0 || end < 0 {
			return "id_not_eligible"
		}
		if end < start {
			return "id_reverse"
		}
	}
	if event.RecommendedStartSec != nil {
		start, end := *event.RecommendedStartSec, *event.RecommendedEndSec
		if !(start >= 0 && end > start && end <= 86400) {
			return "seconds_range"
		}
		if start < input.StartSec || end > input.EndSec {
			return "outside_candidate"
		}
	}
	return ""
}

// All cache fields are protected by mu, including timer callbacks.
type llamaRuntime struct {
	mu         sync.Mutex
	session    *shimSession
	identity   string
	cancel     context.CancelFunc
	release    func()
	generation uint64
	idleCancel chan struct{}
	refs       int
}

func (r *llamaRuntime) stopIdle() {
	r.mu.Lock()
	r.stopIdleLocked()
	r.mu.Unlock()
}

func (r *llamaRuntime) stopIdleLocked() {
	r.generation++
	if r.idleCancel != nil {
		close(r.idleCancel)
		r.idleCancel = nil
	}
}

func (r *llamaRuntime) unload() {
	r.mu.Lock()
	r.unloadLocked()
	r.mu.Unlock()
}

// unloadLocked tears down the shared session. Callers hold mu. It is a no-op
// while score jobs still reference the session, so a write/idle/close path never
// pulls the server out from under in-flight concurrent inference.
func (r *llamaRuntime) unloadLocked() {
	if r.refs > 0 {
		return
	}
	r.stopIdleLocked()
	// Close before cancel: the process supervisor kills the shim on ctx.Done,
	// and Close must reach the live shim to stop llama and deregister its PID.
	if r.session != nil {
		_ = r.session.Close()
		r.session = nil
	}
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	if r.release != nil {
		release := r.release
		r.release = nil
		release()
	}
	r.identity = ""
}

func (e *Executor) idleLlama() {
	r := e.llama
	r.mu.Lock()
	if r.refs > 0 {
		r.mu.Unlock()
		return
	}
	r.stopIdleLocked()
	generation := r.generation
	stop := make(chan struct{})
	r.idleCancel = stop
	r.mu.Unlock()
	var tick <-chan time.Time
	var timer *time.Timer
	if e.llamaAfter != nil {
		tick = e.llamaAfter(5 * time.Minute)
	} else {
		timer = time.NewTimer(5 * time.Minute)
		tick = timer.C
	}
	e.timers.Add(1)
	go func() {
		defer e.timers.Done()
		if timer != nil {
			defer timer.Stop()
		}
		select {
		case <-tick:
		case <-stop:
			return
		case <-e.lifetime.Done():
			return
		}
		acquired := 0
		for acquired < exclusiveHeavySlots {
			select {
			case e.heavy <- struct{}{}:
				acquired++
			case <-stop:
				unlockHeavy(e.heavy, acquired)
				return
			case <-e.lifetime.Done():
				unlockHeavy(e.heavy, acquired)
				return
			}
		}
		defer unlockHeavy(e.heavy, exclusiveHeavySlots)
		r.mu.Lock()
		if r.generation == generation && r.refs == 0 {
			r.unloadLocked()
		}
		r.mu.Unlock()
	}()
}

func llamaCacheIdentity(r Resolved) (string, error) {
	// Scene, revision and protocol authorize a job but do not change the loaded
	// executable/weights. Keeping them out lets score and rewrite share the same
	// pinned text-model session while Execute still rechecks every frozen ref.
	binding := r.Binding
	binding.Scene = ""
	binding.Ref = integration.ExecutionBindingRef{}
	binding.Component = integration.ExecutionComponentRef{}
	raw, err := json.Marshal(struct {
		Binding  bindings.Binding
		Manifest components.Manifest
		Root     string
		Models   []ModelFile
	}{binding, r.Manifest, r.ComponentRoot, r.Models})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

var llamaShard = regexp.MustCompile(`^(.*)-([0-9]{5})-of-([0-9]{5})\.gguf$`)

func llamaModel(paths []string) (string, error) {
	if len(paths) == 0 {
		return "", errLlamaBinding
	}
	paths = append([]string(nil), paths...)
	sort.Strings(paths)
	seen := map[string]bool{}
	var prefix string
	for i, p := range paths {
		if !filepath.IsAbs(p) || strings.ToLower(filepath.Ext(p)) != ".gguf" || seen[strings.ToLower(p)] {
			return "", errLlamaBinding
		}
		seen[strings.ToLower(p)] = true
		m := llamaShard.FindStringSubmatch(p)
		if m == nil {
			if len(paths) == 1 {
				return p, nil
			}
			return "", errLlamaBinding
		}
		n, _ := strconv.Atoi(m[2])
		total, _ := strconv.Atoi(m[3])
		if n != i+1 || total != len(paths) || i > 0 && m[1] != prefix {
			return "", errLlamaBinding
		}
		prefix = m[1]
	}
	return paths[0], nil
}

func llamaBindingPlan(r Resolved, vision bool, avx2 func() bool) (runtimeprocess.VerifiedBinary, string, string, error) {
	scene := "highlight.score"
	if vision {
		scene = "highlight.vision"
	}
	return llamaBindingPlanForScene(r, scene, avx2)
}

func llamaBindingPlanForScene(r Resolved, scene string, avx2 func() bool) (runtimeprocess.VerifiedBinary, string, string, error) {
	vision := scene == "highlight.vision"
	protocol := domain.CenterLlamaProtocol
	if scene == "subtitle.rewrite" {
		protocol = domain.CenterSubtitleRewriteProtocol
	} else if scene != "highlight.score" && scene != "highlight.vision" {
		return runtimeprocess.VerifiedBinary{}, "", "", errors.New("center_protocol_unsupported")
	}
	m := r.Manifest
	declared := false
	for _, candidate := range m.Protocols {
		declared = declared || candidate == protocol
	}
	if r.Binding.Component.Protocol != protocol || !declared {
		return runtimeprocess.VerifiedBinary{}, "", "", errors.New("center_protocol_unsupported")
	}
	if components.Validate(m) != nil || m.ComponentID != "llama-runtime" || !llamaVersionCompatible(m.Version, (m.Version == "b12182-fengshen2-cpu-avx2" || m.Version == "b12182-fengshen3-vulkan") && avx2()) || m.OS != "windows" || m.Arch != "amd64" || m.Packaging != "native" || r.Binding.Device != llamaVersionDevice(m.Version) || r.Binding.Component.ID != m.ComponentID || r.Binding.Component.Version != m.Version {
		return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
	}
	locked := false
	for _, b := range m.BuildInputs {
		if b.Version == "fd27b2034905f8dadd8bd6d2cc44595f4929d391" && b.SHA256 == "c85cfdb95652f40b9014e83cf2d0b9c406c848a495de3fafc37b935581f7040d" {
			locked = true
		}
	}
	if !locked {
		return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
	}
	id := "local-text"
	if vision {
		id = "local-vision"
	}
	var models, projectors []string
	for _, f := range r.Models {
		if f.ModelID != id {
			return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
		}
		if vision && strings.HasPrefix(strings.ToLower(filepath.Base(f.Path)), "mmproj-") {
			projectors = append(projectors, f.Path)
		} else {
			models = append(models, f.Path)
		}
	}
	projector := ""
	if vision {
		if len(models) != 1 || len(projectors) != 1 || filepath.Dir(models[0]) != filepath.Dir(projectors[0]) {
			return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
		}
		switch filepath.Base(models[0]) {
		case "SmolVLM-500M-Instruct-Q8_0.gguf":
			projector = "mmproj-SmolVLM-500M-Instruct-f16.gguf"
		case "Qwen3-VL-2B-Instruct-Q8_0.gguf":
			projector = "mmproj-Qwen3-VL-2B-Instruct-Q8_0.gguf"
		}
		if projector == "" || filepath.Base(projectors[0]) != projector {
			return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
		}
		projector = projectors[0]
		if !filepath.IsAbs(projector) || strings.ToLower(filepath.Ext(projector)) != ".gguf" {
			return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
		}
	} else if len(projectors) != 0 {
		return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
	}
	model, err := llamaModel(models)
	if err != nil {
		return runtimeprocess.VerifiedBinary{}, "", "", err
	}
	raw, err := json.Marshal(r.Binding)
	if err != nil {
		return runtimeprocess.VerifiedBinary{}, "", "", errLlamaBinding
	}
	sum := sha256.Sum256(raw)
	for _, f := range m.Files {
		if f.Path == "internal/llama-server.exe" {
			b, err := runtimeprocess.VerifyBinary(filepath.Join(r.ComponentRoot, filepath.FromSlash(f.Path)), f.SHA256, m.ComponentID+"/"+m.Version, hex.EncodeToString(sum[:]))
			return b, model, projector, err
		}
	}
	return runtimeprocess.VerifiedBinary{}, "", "", errors.New("center_component_missing")
}

// llamaShimPlan keeps all binding validation in the center and returns only the
// typed start request; the shim owns the fixed llama-server arguments.
func llamaShimPlan(r Resolved, vision bool) (string, componentprotocol.LlamaStartRequest, error) {
	scene := "highlight.score"
	if vision {
		scene = "highlight.vision"
	}
	return llamaShimPlanForScene(r, scene)
}

func llamaShimPlanForScene(r Resolved, scene string) (string, componentprotocol.LlamaStartRequest, error) {
	vision := scene == "highlight.vision"
	b, model, projector, err := llamaBindingPlanForScene(r, scene, llamaHostAVX2)
	if err != nil {
		return "", componentprotocol.LlamaStartRequest{}, err
	}
	return b.Path(), componentprotocol.LlamaStartRequest{Protocol: componentprotocol.LlamaHTTPv1, Model: model, MMProj: projector, Vision: vision}, nil
}

func (e *Executor) llamaImage(ctx context.Context, req runtimejobs.Request) (*scoring.ImageInput, error) {
	src, meta, err := e.assets.Open(ctx, req.TaskID, req.Body.Vision.AssetID)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if meta.Kind != runtimeassets.Image {
		return nil, runtimeassets.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(src, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return nil, runtimeassets.ErrInvalid
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 4096 || cfg.Height > 4096 || (format != "jpeg" && format != "png") {
		return nil, runtimeassets.ErrInvalid
	}
	mime := "image/" + format
	return &scoring.ImageInput{MIMEType: mime, DataBase64: base64.StdEncoding.EncodeToString(data)}, nil
}

// score also serializes direct internal callers; Execute already holds this gate.
func (e *Executor) score(ctx context.Context, req runtimejobs.Request, resolved Resolved, emit runtimejobs.Emit) (runtimejobs.Result, error) {
	run, done, err := e.enter(ctx)
	if err != nil {
		if resolved.Release != nil {
			resolved.Release()
		}
		return runtimejobs.Result{}, err
	}
	defer done()
	if err = e.lockHeavy(run); err != nil {
		if resolved.Release != nil {
			resolved.Release()
		}
		return runtimejobs.Result{}, err
	}
	defer unlockHeavy(e.heavy, exclusiveHeavySlots)
	e.llama.stopIdle()
	return e.scoreLocked(run, req, resolved, emit)
}

func (e *Executor) scoreLocked(ctx context.Context, req runtimejobs.Request, resolved Resolved, emit runtimejobs.Emit) (runtimejobs.Result, error) {
	state := e.llama
	release := resolved.Release
	success := false
	acquired := false
	var finalErr error
	defer func() {
		if acquired {
			state.mu.Lock()
			state.refs--
			// A bad generation does not kill llama-server; keep the shared session
			// so the next candidate (or a retry) avoids a costly reload. HTTP
			// errors, timeouts and cancellation still tear it down.
			unload := ctx.Err() != nil || (!success && !llamaSessionAlive(finalErr))
			if unload {
				state.unloadLocked()
			}
			idle := !unload && ctx.Err() == nil && state.refs == 0
			state.mu.Unlock()
			if idle {
				e.idleLlama()
			}
		}
		if release != nil {
			release()
		}
	}()
	fail := func(err error) (runtimejobs.Result, error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		finalErr = err
		return runtimejobs.Result{}, err
	}
	vision := req.Binding.Scene == "highlight.vision"
	rewrite := req.Binding.Scene == "subtitle.rewrite"
	var input runtimejobs.ScoreInput
	var candidate scoring.CandidateInput
	var rewriteRequest scoring.TextRequest
	var raw []byte
	var err error
	if rewrite {
		if req.Body.Rewrite == nil || req.Body.Score != nil || req.Body.Vision != nil {
			return fail(errLlamaBinding)
		}
		rewriteRequest, err = buildSubtitleRewriteRequest(req.Body.Rewrite)
		if err != nil {
			return fail(err)
		}
	} else {
		if vision {
			if req.Body.Vision == nil || req.Body.Score != nil {
				return fail(errLlamaBinding)
			}
			input = req.Body.Vision.Candidate
		} else {
			if req.Binding.Scene != "highlight.score" || req.Body.Score == nil || req.Body.Vision != nil {
				return fail(errLlamaBinding)
			}
			input = *req.Body.Score
		}
		raw, err = json.Marshal(input)
		if err != nil {
			return fail(err)
		}
		input, err = runtimejobs.ScoreInputFromJSON(raw)
		if err != nil {
			return fail(err)
		}
		if err = json.Unmarshal(raw, &candidate); err != nil {
			return fail(err)
		}
		if candidate.RequestID != "" && candidate.RequestID != req.RequestID || candidate.TaskID != "" && candidate.TaskID != req.TaskID {
			return fail(errors.New("center_request_invalid"))
		}
		candidate.RequestID = req.RequestID
		candidate.TaskID = req.TaskID
		if vision {
			candidate.Image, err = e.llamaImage(ctx, req)
			if err != nil {
				return fail(err)
			}
		} else {
			if _, err = scoring.BuildTextRequest(candidate, scoring.ModelConfig{Model: "bound-model"}); err != nil {
				return fail(errors.New("center_request_invalid"))
			}
		}
	}
	target, startReq, err := llamaShimPlanForScene(resolved, req.Binding.Scene)
	if err != nil {
		return fail(err)
	}
	identity, err := llamaCacheIdentity(resolved)
	if err != nil {
		return fail(err)
	}
	// Tear down a stale session before reporting Loading so the stage never
	// observes the replaced process. Concurrent scores share one identity (the
	// manager drains scores before a binding replacement), so the gap between
	// this unlock and the load below cannot observe a foreign session.
	state.mu.Lock()
	state.stopIdleLocked()
	if state.session != nil && state.identity != identity {
		if state.refs > 0 {
			state.mu.Unlock()
			return fail(errors.New("center_llama_load_failed"))
		}
		state.unloadLocked()
	}
	state.mu.Unlock()
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	if emit != nil {
		if err = emit(runtimejobs.Progress{Stage: runtimejobs.StageLoading}); err != nil {
			return fail(err)
		}
	}
	// Concurrent score jobs share one persistent llama-server (--parallel N).
	// The session is loaded once under mu and reference-counted; inference runs
	// outside mu against the local client, which stays valid while refs > 0.
	state.mu.Lock()
	if state.session == nil {
		life, stop := context.WithCancel(e.lifetime)
		session, err := e.newShimSession(life, "llama", target, "", "")
		if err != nil {
			stop()
			state.mu.Unlock()
			return fail(err)
		}
		startCtx, cancelStart := context.WithTimeout(runCtx, 3*time.Minute)
		err = session.client.StartLlama(startCtx, startReq)
		cancelStart()
		if err != nil {
			_ = session.Close()
			stop()
			state.mu.Unlock()
			return fail(errors.New("center_llama_load_failed"))
		}
		state.session = session
		state.cancel = stop
		state.identity = identity
		state.release = release
		release = nil
	} else if release != nil {
		release()
		release = nil
	}
	state.refs++
	acquired = true
	client := state.session.client
	state.mu.Unlock()
	// Health and inference both traverse the shim; the upstream key stays inside it.
	if err = client.LlamaHealth(runCtx); err != nil {
		if runCtx.Err() != nil {
			return fail(runCtx.Err())
		}
		return fail(errors.New("center_llama_load_failed"))
	}
	if emit != nil {
		if err = emit(runtimejobs.Progress{Stage: runtimejobs.StageRunning}); err != nil {
			return fail(err)
		}
	}
	base := client.BaseURL()
	var scoreOnce func() (scoring.Result, error)
	var rewriteOnce func() (*runtimejobs.RewriteResult, error)
	if rewrite {
		c, ce := scoring.NewClient(scoring.Config{Provider: scoring.ProviderLocal, BaseURL: base + "/v1", Model: "bound-model", TimeoutSec: scoring.MaxTimeoutSec, DisableRetries: true})
		if ce != nil {
			return fail(errors.New("center_request_invalid"))
		}
		rewriteOnce = func() (*runtimejobs.RewriteResult, error) {
			content, completeErr := c.CompleteLocalText(runCtx, rewriteRequest)
			if completeErr != nil {
				return nil, completeErr
			}
			result, parseErr := parseSubtitleRewriteResult(req.Body.Rewrite, content)
			if parseErr != nil {
				decoded, decodeErr := runtimejobs.DecodeRewriteResult([]byte(content))
				log.Printf("字幕微改结果无效 task=%s content_bytes=%d json_valid=%t input_cues=%d output_cues=%d", req.TaskID, len(content), decodeErr == nil, len(req.Body.Rewrite.Cues), len(decoded.Items))
			}
			return result, parseErr
		}
	} else if vision {
		c, ce := scoring.NewConstrainedLocalVisionClient(scoring.LocalVisionConfig{BaseURL: base + "/v1", Model: "bound-model", TimeoutSec: scoring.MaxTimeoutSec, DisableRetries: true})
		if ce != nil {
			return fail(errors.New("center_request_invalid"))
		}
		scoreOnce = func() (scoring.Result, error) { return c.Score(runCtx, candidate) }
	} else {
		c, ce := scoring.NewClient(scoring.Config{Provider: scoring.ProviderLocal, BaseURL: base + "/v1", Model: "bound-model", TimeoutSec: scoring.MaxTimeoutSec, DisableRetries: true})
		if ce != nil {
			return fail(errors.New("center_request_invalid"))
		}
		scoreOnce = func() (scoring.Result, error) { return c.Score(runCtx, candidate) }
	}
	// One bounded retry for bad generations only: llama-server samples a fresh
	// seed per request, so a truncated or malformed generation often succeeds on
	// a second attempt. HTTP/auth/timeout failures stay single-attempt.
	var events []*scoring.RawEvent
	var rewritten *runtimejobs.RewriteResult
	const scoreAttempts = 2
	for attempt := 1; ; attempt++ {
		if rewrite {
			rewritten, err = rewriteOnce()
		} else {
			var scored scoring.Result
			scored, err = scoreOnce()
			if err == nil {
				events = scored.Events
				log.Printf("llama 评分完成 task=%s episode=%d candidate=%d attempt=%d prompt_tokens=%d completion_tokens=%d total_tokens=%d stop_reason=%s events=%d",
					req.TaskID, candidate.EpisodeNumber, candidate.CandidateIndex+1, attempt, scored.Usage.PromptTokens, scored.Usage.CompletionTokens, scored.Usage.TotalTokens, scored.FinishReason, len(events))
			}
		}
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		diag := llamaInferenceFailure(err)
		log.Printf("llama 推理失败(第%d/%d次) task=%s: %s", attempt, scoreAttempts, req.TaskID, diag.detail())
		invalidRewrite := rewrite && (err.Error() == "subtitle_rewrite_invalid" || diag.kind == scoring.ErrorKindProtocol || diag.kind == scoring.ErrorKindJSON)
		if attempt >= scoreAttempts || !invalidRewrite && !llamaSessionAlive(diag) {
			if invalidRewrite {
				return fail(errors.New("subtitle_rewrite_invalid"))
			}
			return fail(diag)
		}
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	if rewrite {
		if !runtimejobs.RewriteResultValid(req.Body.Rewrite, rewritten) {
			return fail(errors.New("subtitle_rewrite_invalid"))
		}
		if err = runCtx.Err(); err != nil {
			return fail(err)
		}
		success = true
		return runtimejobs.Result{Component: req.Body.Component, Rewrite: rewritten}, nil
	}
	raw, err = json.Marshal(events)
	if err != nil {
		return fail(llamaResultFailure(events, input))
	}
	converted, err := runtimejobs.RawEventsFromJSON(raw, input)
	if err != nil || converted == nil {
		return fail(llamaResultFailure(events, input))
	}
	if err = runCtx.Err(); err != nil {
		return fail(err)
	}
	success = true
	return runtimejobs.Result{Component: req.Body.Component, Events: converted}, nil
}
