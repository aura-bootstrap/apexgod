package runtimeadapter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aura-bootstrap/apexgod_model_center/internal/bindings"
	"github.com/aura-bootstrap/apexgod_model_center/internal/components"
	"github.com/aura-bootstrap/apexgod_model_center/internal/integration"
	"github.com/aura-bootstrap/apexgod_model_center/internal/pidland"
	"github.com/aura-bootstrap/apexgod_model_center/internal/runtimeassets"
	"github.com/aura-bootstrap/apexgod_model_center/internal/runtimejobs"
	"github.com/aura-bootstrap/apexgod_model_center/internal/runtimeprocess"
)

type ModelFile struct {
	ModelID string
	Path    string
}
type Resolved struct {
	Binding       bindings.Binding
	Manifest      components.Manifest
	ComponentRoot string
	Entry         runtimeprocess.VerifiedBinary
	Models        []ModelFile
	Release       func()
}
type Resolver func(context.Context, integration.ExecutionBindingRef, integration.ExecutionComponentRef) (Resolved, error)
type BatchFallbackResolver func(context.Context, []ModelFile) (Resolved, error)

const (
	transcriptionHeavySlots = 1
	exclusiveHeavySlots     = 4
)

type Executor struct {
	resolve       Resolver
	batchFallback BatchFallbackResolver
	assets        *runtimeassets.Store
	scratch       string
	supervisor    runtimeprocess.Supervisor
	shimPath      string
	launchShim    shimLauncher
	pidReg        *pidland.Registry
	mu            sync.Mutex
	closed        bool
	llama         *llamaRuntime
	whisper       *whisperWorkerPool
	// dialect-hook:core-exec-field
	dialect *dialectRuntime
	// dialect-hook:end:core-exec-field
	heavy     chan struct{}
	lifetime  context.Context
	cancel    context.CancelFunc
	active    sync.WaitGroup
	timers    sync.WaitGroup
	closeDone chan struct{}
	closeErr  error
	// Test clock only; production uses a stoppable timer.
	llamaAfter func(time.Duration) <-chan time.Time
}

func New(resolve Resolver, assets *runtimeassets.Store, scratch string) (*Executor, error) {
	if resolve == nil || assets == nil {
		return nil, errors.New("center_adapter_invalid")
	}
	dir, err := os.MkdirTemp(scratch, "runtime-adapter-")
	if err != nil {
		return nil, err
	}
	e := &Executor{resolve: resolve, assets: assets, scratch: dir}
	if exe, err := os.Executable(); err == nil {
		e.shimPath = filepath.Join(filepath.Dir(exe), "apexgod-shim.exe")
	}
	return e, nil
}

// SetWhisperBatchFallback installs the episode-scoped recovery resolver. It
// must be set before the HTTP server starts; it is not changed while serving.
func (e *Executor) SetWhisperBatchFallback(resolver BatchFallbackResolver) {
	e.batchFallback = resolver
}

// SetPidRegistry installs the PID landing registry for shim sessions. The exact
// roots are forwarded to each shim so its component children register in the same
// places; the shim cannot rederive channel roots from its stripped environment.
func (e *Executor) SetPidRegistry(reg *pidland.Registry) {
	e.pidReg = reg
}

func (e *Executor) initLocked() {
	if e.lifetime == nil {
		e.lifetime, e.cancel = context.WithCancel(context.Background())
		e.heavy = make(chan struct{}, exclusiveHeavySlots)
		e.closeDone = make(chan struct{})
		e.llama = &llamaRuntime{}
		e.whisper = newWhisperWorkerPool()
		// dialect-hook:core-exec-init
		e.dialect = &dialectRuntime{}
		// dialect-hook:end:core-exec-init
	}
}

func (e *Executor) enter(ctx context.Context) (context.Context, func(), error) {
	e.mu.Lock()
	e.initLocked()
	if e.closed {
		e.mu.Unlock()
		return nil, nil, errors.New("center_closed")
	}
	e.active.Add(1)
	life := e.lifetime
	e.mu.Unlock()
	run, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, cancel)
	return run, func() { stop(); cancel(); e.active.Done() }, nil
}

func (e *Executor) lockHeavySlots(ctx context.Context, slots int) error {
	acquired := 0
	for acquired < slots {
		select {
		case e.heavy <- struct{}{}:
			acquired++
		case <-ctx.Done():
			for ; acquired > 0; acquired-- {
				<-e.heavy
			}
			return ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		for ; slots > 0; slots-- {
			<-e.heavy
		}
		return err
	}
	return nil
}

func (e *Executor) lockHeavy(ctx context.Context) error {
	return e.lockHeavySlots(ctx, exclusiveHeavySlots)
}

func unlockHeavy(heavy chan struct{}, slots int) {
	for ; slots > 0; slots-- {
		<-heavy
	}
}

func (e *Executor) Execute(ctx context.Context, req runtimejobs.Request, emit runtimejobs.Emit) (runtimejobs.Result, error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return runtimejobs.Result{}, err
	}
	defer done()
	score := req.Binding.Scene == "highlight.score" || req.Binding.Scene == "highlight.vision" || req.Binding.Scene == "subtitle.rewrite" || req.Binding.Scene == "dialect.rewrite"
	if req.Binding.Scene != "image.face" {
		if score {
			// Scores share one persistent llama-server via reference counting and
			// are admitted concurrently (<= ScoreSlots) by the job manager, so they
			// do not take the exclusive heavy gate. Writes still exclude scores:
			// the manager only dispatches a write once every score has drained.
			e.llama.stopIdle()
		} else {
			heavySlots := exclusiveHeavySlots
			if req.Binding.Scene == "highlight.transcribe" {
				heavySlots = transcriptionHeavySlots
			}
			if err = e.lockHeavySlots(ctx, heavySlots); err != nil {
				return runtimejobs.Result{}, err
			}
			defer unlockHeavy(e.heavy, heavySlots)
			e.llama.stopIdle()
			e.llama.unload()
			if req.Binding.Scene != "highlight.transcribe" {
				_ = e.whisper.evict()
			}
		}
	}
	resolved, err := e.resolve(ctx, req.Binding, req.Body.Component)
	if err != nil {
		if score {
			e.llama.unload()
		}
		return runtimejobs.Result{}, err
	}
	// scoreLocked owns the resolution on every path, including validation errors.
	release := resolved.Release
	if release != nil {
		defer func() {
			if release != nil {
				release()
			}
		}()
	}
	if resolved.Binding.Ref != req.Binding || resolved.Binding.Component != req.Body.Component {
		if score {
			e.llama.unload()
		}
		return runtimejobs.Result{}, errors.New("center_binding_stale")
	}
	// dialect-hook:core-exec-audio-dispatch
	if _, ok := dialectAudioRoutes[req.Binding.Scene]; ok {
		return e.dialectAudio(ctx, req, resolved, emit)
	}
	// dialect-hook:end:core-exec-audio-dispatch
	switch req.Binding.Scene {
	case "highlight.transcribe":
		// transcribe owns the resolution from here. A newly cached stream worker
		// may retain its pin beyond this episode; all other paths release it.
		release = nil
		return e.transcribe(ctx, req, resolved, emit)
	case "highlight.score", "highlight.vision", "subtitle.rewrite":
		release = nil
		return e.scoreLocked(ctx, req, resolved, emit)
		// dialect-hook:qw-exec-rewrite-case
	case "dialect.rewrite":
		release = nil
		return e.dialectRewrite(ctx, req, resolved, emit)
		// dialect-hook:end:qw-exec-rewrite-case
	case "timbre.separate", "timbre.convert":
		return e.timbre(ctx, req, resolved, emit)
	case "subtitle.remove":
		return e.subtitleRemove(ctx, req, resolved, emit)
	case "image.face":
		return e.face(ctx, req, resolved, emit)
	default:
		return runtimejobs.Result{}, errors.New("center_protocol_unsupported")
	}
}

func (e *Executor) Close() error {
	e.mu.Lock()
	e.initLocked()
	if e.closed {
		done := e.closeDone
		e.mu.Unlock()
		<-done
		return e.closeErr
	}
	e.closed = true
	e.cancel()
	e.mu.Unlock()
	e.active.Wait()
	_ = e.lockHeavy(context.Background())
	whisperErr := e.whisper.close()
	e.llama.unload()
	// dialect-hook:core-exec-close
	if e.dialect != nil {
		e.dialect.unload()
	}
	// dialect-hook:end:core-exec-close
	unlockHeavy(e.heavy, exclusiveHeavySlots)
	e.timers.Wait()
	err := errors.Join(whisperErr, e.supervisor.Close(), os.RemoveAll(e.scratch))
	e.mu.Lock()
	e.closeErr = err
	close(e.closeDone)
	e.mu.Unlock()
	return err
}
