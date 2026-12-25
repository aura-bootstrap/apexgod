package runtimeadapter

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aura-bootstrap/apexgod_model_center/internal/componentprotocol"
	"github.com/aura-bootstrap/apexgod_model_center/internal/components"
	"github.com/aura-bootstrap/apexgod_model_center/internal/runtimeassets"
	"github.com/aura-bootstrap/apexgod_model_center/internal/runtimejobs"
	"github.com/aura-bootstrap/apexgod_model_center/internal/safefs"
)

var errDialectBinding = errors.New("center_model_incompatible")

type dialectAudioRoute struct {
	componentID      string
	protocol         string
	engine           string
	entryName        string
	interpreterModel string
	primaryDir       string
	expectedFiles    map[string][]string
	stageLayout      map[string]string
	extraDirs        map[string]string
	stageRename      map[string]map[string]string
}

var dialectAudioRoutes = map[string]dialectAudioRoute{}

type dialectRuntime struct {
	mu         sync.Mutex
	session    *shimSession
	identity   string
	cancel     context.CancelFunc
	release    func()
	generation uint64
	idleCancel chan struct{}
	refs       int
	stageDir   string
}

func (r *dialectRuntime) stopIdleLocked() {
	r.generation++
	if r.idleCancel != nil {
		close(r.idleCancel)
		r.idleCancel = nil
	}
}

func (r *dialectRuntime) unloadLocked() {
	if r.refs > 0 {
		return
	}
	r.stopIdleLocked()
	if r.session != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = r.session.client.StopDialect(ctx)
		cancel()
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
	if r.stageDir != "" {
		_ = os.RemoveAll(r.stageDir)
		r.stageDir = ""
	}
	r.identity = ""
}

func (r *dialectRuntime) unload() {
	r.mu.Lock()
	r.unloadLocked()
	r.mu.Unlock()
}

func (e *Executor) idleDialect() {
	r := e.dialect
	r.mu.Lock()
	if r.refs > 0 || r.session == nil {
		r.mu.Unlock()
		return
	}
	r.stopIdleLocked()
	generation := r.generation
	stop := make(chan struct{})
	r.idleCancel = stop
	r.mu.Unlock()
	timer := time.NewTimer(5 * time.Minute)
	defer timer.Stop()
	e.timers.Add(1)
	go func() {
		defer e.timers.Done()
		select {
		case <-timer.C:
		case <-stop:
			return
		case <-e.lifetime.Done():
			return
		}
		if !e.lockDialectIdleHeavy(stop) {
			return
		}
		defer unlockHeavy(e.heavy, exclusiveHeavySlots)
		r.mu.Lock()
		if r.generation == generation && r.refs == 0 {
			r.unloadLocked()
		}
		r.mu.Unlock()
	}()
}

func (e *Executor) lockDialectIdleHeavy(stop chan struct{}) bool {
	acquired := 0
	for acquired < exclusiveHeavySlots {
		select {
		case e.heavy <- struct{}{}:
			acquired++
		case <-stop:
			unlockHeavy(e.heavy, acquired)
			return false
		case <-e.lifetime.Done():
			unlockHeavy(e.heavy, acquired)
			return false
		}
	}
	return true
}

func copyDialectFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	return errors.Join(copyErr, closeErr)
}

func linkOrCopyDialectFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyDialectFile(src, dst)
}

func buildDialectStage(scratch string, models []ModelFile, route dialectAudioRoute) (string, string, map[string]string, error) {
	stageDir, err := os.MkdirTemp(scratch, "dialect-stage-")
	if err != nil {
		return "", "", nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(stageDir)
		}
	}()
	seen := map[string]bool{}
	var stagedKeys map[string]bool
	for _, m := range models {
		key := strings.ToLower(filepath.Clean(m.Path))
		if _, allowed := route.expectedFiles[m.ModelID]; !allowed || seen[key] {
			return "", "", nil, errDialectBinding
		}
		if m.ModelID == route.interpreterModel {
			seen[key] = true
			continue
		}
		seen[key] = true
		relDir, staged := route.stageLayout[m.ModelID]
		if !staged || relDir == "" || filepath.IsAbs(relDir) {
			return "", "", nil, errDialectBinding
		}
		cleanRel := filepath.Clean(filepath.FromSlash(relDir))
		if !filepath.IsLocal(cleanRel) {
			return "", "", nil, errDialectBinding
		}
		name := filepath.Base(m.Path)
		if renamed := route.stageRename[m.ModelID][name]; renamed != "" {
			if filepath.Base(renamed) != renamed || renamed == "." || renamed == ".." {
				return "", "", nil, errDialectBinding
			}
			name = renamed
		}
		dst := filepath.Join(stageDir, cleanRel, name)
		if stagedKeys == nil {
			stagedKeys = map[string]bool{}
		}
		dstKey := strings.ToLower(filepath.Clean(dst))
		if stagedKeys[dstKey] {
			return "", "", nil, errDialectBinding
		}
		stagedKeys[dstKey] = true
		relCheck, relErr := filepath.Rel(stageDir, dst)
		if relErr != nil || !filepath.IsLocal(relCheck) {
			return "", "", nil, errDialectBinding
		}
		if err := linkOrCopyDialectFile(m.Path, dst); err != nil {
			return "", "", nil, err
		}
	}
	modelDir := filepath.Join(stageDir, filepath.FromSlash(route.primaryDir))
	extra := map[string]string{}
	for key, modelID := range route.extraDirs {
		relDir, okLayout := route.stageLayout[modelID]
		if !okLayout {
			return "", "", nil, errDialectBinding
		}
		extra[key] = filepath.Join(stageDir, filepath.FromSlash(relDir))
	}
	ok = true
	return stageDir, modelDir, extra, nil
}

func dialectRoutePlan(r Resolved, route dialectAudioRoute) (string, error) {
	m := r.Manifest
	if r.Binding.Component.Protocol != route.protocol || m.ComponentID != route.componentID ||
		m.Packaging != "native" || m.EntryType != "executable" || m.Entry != route.entryName || components.Validate(m) != nil ||
		r.Binding.Component.ID != m.ComponentID || r.Binding.Component.Version != m.Version ||
		(r.Binding.Device != "cuda" && r.Binding.Device != "cpu") {
		return "", errDialectBinding
	}
	declared := false
	for _, p := range m.Protocols {
		if p == route.protocol {
			declared = true
		}
	}
	if !declared {
		return "", errDialectBinding
	}
	groups := map[string][]string{}
	seen := map[string]bool{}
	for _, f := range r.Models {
		clean := filepath.Clean(f.Path)
		key := strings.ToLower(clean)
		if !filepath.IsAbs(f.Path) || seen[key] {
			return "", errDialectBinding
		}
		seen[key] = true
		if _, ok := route.expectedFiles[f.ModelID]; !ok {
			return "", errDialectBinding
		}
		groups[f.ModelID] = append(groups[f.ModelID], f.Path)
	}
	if len(groups) != len(route.expectedFiles) {
		return "", errDialectBinding
	}
	for id, want := range route.expectedFiles {
		paths := groups[id]
		if len(paths) != len(want) {
			return "", errDialectBinding
		}
		dir := filepath.Dir(paths[0])
		names := make([]string, 0, len(paths))
		for _, p := range paths {
			if filepath.Dir(p) != dir {
				return "", errDialectBinding
			}
			names = append(names, filepath.Base(p))
		}
		sort.Strings(names)
		sortedWant := append([]string(nil), want...)
		sort.Strings(sortedWant)
		for i := range names {
			if names[i] != sortedWant[i] {
				return "", errDialectBinding
			}
		}
	}
	interpGroup := groups[route.interpreterModel]
	if len(interpGroup) != 1 || !strings.EqualFold(filepath.Base(interpGroup[0]), "runtime.json") {
		return "", errDialectBinding
	}
	return resolveDialectInterpreter(interpGroup[0])
}

func resolveDialectInterpreter(cfgPath string) (string, error) {
	st, err := os.Stat(cfgPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 64<<10 {
		return "", errDialectBinding
	}
	f, err := os.Open(cfgPath)
	if err != nil {
		return "", errDialectBinding
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, (64<<10)+1))
	dec.DisallowUnknownFields()
	var spec struct {
		Python string `json:"python"`
		SHA256 string `json:"sha256"`
	}
	if dec.Decode(&spec) != nil {
		return "", errDialectBinding
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return "", errDialectBinding
	}
	py := filepath.Clean(spec.Python)
	if !filepath.IsAbs(spec.Python) || py != spec.Python || !strings.EqualFold(filepath.Base(py), "python.exe") {
		return "", errDialectBinding
	}
	wantHex := strings.ToLower(spec.SHA256)
	rawHex, hexErr := hex.DecodeString(wantHex)
	if hexErr != nil || len(rawHex) != sha256.Size || hex.EncodeToString(rawHex) != wantHex {
		return "", errDialectBinding
	}
	pf, openErr := os.Open(py)
	if openErr != nil {
		return "", errDialectBinding
	}
	defer pf.Close()
	pst, statErr := pf.Stat()
	if statErr != nil || !pst.Mode().IsRegular() || pst.Size() <= 0 {
		return "", errDialectBinding
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(pf, pst.Size())); err != nil || hex.EncodeToString(h.Sum(nil)) != wantHex {
		return "", errDialectBinding
	}
	return py, nil
}

func dialectCacheIdentity(r Resolved, engine string) (string, error) {
	raw, err := json.Marshal(map[string]any{
		"engine": engine, "device": r.Binding.Device, "files": r.Binding.Files,
		"root": r.ComponentRoot, "models": r.Models,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (e *Executor) dialectAudio(ctx context.Context, req runtimejobs.Request, resolved Resolved, emit runtimejobs.Emit) (runtimejobs.Result, error) {
	empty := runtimejobs.Result{}
	route, ok := dialectAudioRoutes[req.Binding.Scene]
	if !ok || req.Body.Dialect == nil {
		return empty, errors.New("center_request_invalid")
	}
	interp, err := dialectRoutePlan(resolved, route)
	if err != nil {
		return empty, err
	}
	target, err := componentEntryPath(resolved)
	if err != nil {
		return empty, err
	}
	identity, err := dialectCacheIdentity(resolved, route.engine)
	if err != nil {
		return empty, err
	}
	state := e.dialect
	release := resolved.Release
	success := false
	acquired := false
	defer func() {
		if acquired {
			state.mu.Lock()
			state.refs--
			idle := success && ctx.Err() == nil && state.refs == 0
			if !success || ctx.Err() != nil {
				state.unloadLocked()
			}
			state.mu.Unlock()
			if idle {
				e.idleDialect()
			}
		}
		if release != nil {
			release()
		}
	}()

	if emit != nil {
		if err := emit(runtimejobs.Progress{Stage: runtimejobs.StageLoading}); err != nil {
			return empty, err
		}
	}
	state.mu.Lock()
	state.stopIdleLocked()
	if state.session != nil && state.identity != identity {
		if state.refs > 0 {
			state.mu.Unlock()
			return empty, errors.New("center_dialect_busy")
		}
		state.unloadLocked()
	}
	if state.session == nil {
		stageDir, modelDir, extra, stageErr := buildDialectStage(e.scratch, resolved.Models, route)
		if stageErr != nil {
			state.mu.Unlock()
			return empty, errDialectBinding
		}
		life, stop := context.WithCancel(e.lifetime)
		session, launchErr := e.newShimSession(life, "dialect", target, "", "")
		if launchErr != nil {
			stop()
			_ = os.RemoveAll(stageDir)
			state.mu.Unlock()
			return empty, errors.New("center_dialect_load_failed")
		}
		startCtx, cancelStart := context.WithTimeout(ctx, 10*time.Minute)
		startErr := session.client.StartDialect(startCtx, componentprotocol.DialectStartRequest{
			Protocol: componentprotocol.DialectHTTPv1, Engine: route.engine, Device: resolved.Binding.Device,
			Interpreter: interp, ModelDir: modelDir, ExtraDirs: extra,
		})
		cancelStart()
		if startErr != nil {
			logDialectWorkerLogs(session, req.Binding.Scene, "start_dialect")
			_ = session.Close()
			stop()
			_ = os.RemoveAll(stageDir)
			state.mu.Unlock()
			return empty, errors.New("center_dialect_load_failed")
		}
		state.session = session
		state.cancel = stop
		state.identity = identity
		state.release = release
		state.stageDir = stageDir
		release = nil
	} else if release != nil {
		release()
		release = nil
	}
	state.refs++
	acquired = true
	client := state.session.client
	activeSession := state.session
	state.mu.Unlock()

	runCtx, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	if err := client.DialectHealth(runCtx); err != nil {
		return empty, errors.New("center_dialect_unavailable")
	}
	if emit != nil {
		if err := emit(runtimejobs.Progress{Stage: runtimejobs.StageRunning}); err != nil {
			return empty, err
		}
	}
	jobDir, err := os.MkdirTemp(e.scratch, "dialect-job-")
	if err != nil {
		return empty, errors.New("center_spool_full")
	}
	defer os.RemoveAll(jobDir)
	input, err := e.timbreInput(ctx, req, req.Body.Dialect.AssetID, jobDir, "source.wav")
	if err != nil {
		return empty, err
	}
	refPath := ""
	if req.Body.Dialect.ReferenceAssetID != "" {
		if _, err = e.timbreInput(ctx, req, req.Body.Dialect.ReferenceAssetID, jobDir, "reference.wav"); err != nil {
			return empty, err
		}
		refPath = filepath.Join(jobDir, "reference.wav")
	}
	segments := make([]componentprotocol.DialectJobSegment, 0, len(req.Body.Dialect.Segments))
	for _, s := range req.Body.Dialect.Segments {
		segments = append(segments, componentprotocol.DialectJobSegment{ID: s.ID, StartMS: s.StartMS, EndMS: s.EndMS, Text: s.Text, OrigText: s.OrigText})
	}
	started := time.Now()
	resp, err := client.DialectConvert(runCtx, componentprotocol.DialectConvertRequest{
		Protocol: componentprotocol.DialectHTTPv1, SourcePath: filepath.Join(jobDir, "source.wav"), ReferencePath: refPath,
		Dialect: req.Body.Dialect.Dialect, Speaker: req.Body.Dialect.Speaker, Style: req.Body.Dialect.Style, Segments: segments,
	})
	if err != nil {
		logDialectWorkerLogs(activeSession, req.Binding.Scene, "convert")
		return empty, errors.New("center_dialect_failed")
	}
	wavBytes, err := base64.StdEncoding.DecodeString(resp.WavBase64)
	if err != nil || len(wavBytes) < 44 || len(wavBytes) > 1<<30 {
		return empty, runtimeassets.ErrInvalid
	}
	if err := os.WriteFile(filepath.Join(jobDir, "converted.wav"), wavBytes, 0o600); err != nil {
		return empty, err
	}
	res, err := e.dialectOutputs(ctx, req, jobDir, input.DurationSeconds)
	if err != nil {
		return empty, err
	}
	torchAlloc, torchRes, synthMs, stretchMs, stretchSegs := 0.0, 0.0, 0.0, 0.0, 0.0
	if resp.Stats != nil {
		torchAlloc, _ = resp.Stats["torch_max_alloc_mib"].(float64)
		torchRes, _ = resp.Stats["torch_max_reserved_mib"].(float64)
		synthMs, _ = resp.Stats["seg_synth_ms_total"].(float64)
		stretchMs, _ = resp.Stats["stretch_dsp_ms_total"].(float64)
		stretchSegs, _ = resp.Stats["stretched_segments"].(float64)
	}
	log.Printf("方言音频处理完成 scene=%s engine=%s segments=%d wall_ms=%d seg_synth_ms=%.1f stretch_dsp_ms=%.1f stretched_segments=%.0f torch_alloc_mib=%.1f torch_reserved_mib=%.1f", req.Binding.Scene, route.engine, len(segments), time.Since(started).Milliseconds(), synthMs, stretchMs, stretchSegs, torchAlloc, torchRes)
	success = true
	return res, nil
}

func logDialectWorkerLogs(session *shimSession, scene string, stage string) {
	if session == nil {
		return
	}
	for _, name := range []string{"python-stderr.log", "dialect-worker.log"} {
		p := filepath.Join(session.dir, name)
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		st, err := f.Stat()
		if err != nil || st.Size() == 0 {
			_ = f.Close()
			continue
		}
		start := st.Size() - 12<<10
		if start < 0 {
			start = 0
		}
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			_ = f.Close()
			continue
		}
		buf := make([]byte, st.Size()-start)
		n, _ := io.ReadFull(f, buf)
		_ = f.Close()
		log.Printf("方言worker日志 scene=%s stage=%s file=%s tail: %s", scene, stage, name, string(buf[:n]))
	}
}

func (e *Executor) dialectOutputs(ctx context.Context, req runtimejobs.Request, dir string, duration float64) (runtimejobs.Result, error) {
	empty := runtimejobs.Result{}
	scope, err := safefs.Open(dir)
	if err != nil {
		return empty, err
	}
	defer scope.Close()
	leaf, err := scope.Derive("converted.wav")
	if err != nil {
		return empty, runtimeassets.ErrInvalid
	}
	src, entry, err := leaf.OpenFile("converted.wav")
	leaf.Close()
	if err != nil {
		return empty, runtimeassets.ErrInvalid
	}
	defer src.Close()
	if err := timbreWAV(src, entry.Size, 44100, 2, duration); err != nil {
		return empty, err
	}
	dst, err := e.assets.CreateResult(ctx, req.TaskID, req.SessionID, runtimeassets.WAV, entry.Size)
	if err != nil {
		return empty, err
	}
	defer dst.Close()
	n, copyErr := io.Copy(dst, io.LimitReader(timbreContextReader{ctx: ctx, src: src}, entry.Size+1))
	if copyErr != nil || n != entry.Size {
		return empty, runtimeassets.ErrInvalid
	}
	a, err := e.assets.PublishResult(ctx, req.TaskID, dst)
	if err != nil {
		return empty, err
	}
	m := a.Metadata()
	if m.SampleRate != 44100 || m.Channels != 2 || math.Abs(m.DurationSeconds-duration) > 0.1 {
		return empty, runtimeassets.ErrInvalid
	}
	return runtimejobs.Result{Component: req.Body.Component, Media: []runtimejobs.MediaResult{{
		ID: a.ID(), Bytes: m.Bytes, SHA256: m.SHA256, SampleRate: int(m.SampleRate), Channels: int(m.Channels),
		DurationMS: int64(math.Round(m.DurationSeconds * 1000)),
	}}}, nil
}
