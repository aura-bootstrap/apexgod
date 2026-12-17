// Package highlightclient adapts an already authorized engine task to the center.
// The caller owns device/business authorization, session heartbeat and closure.
// This package never opens a session, prepares media, or retries uncertain writes.
package highlightclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"fengshen-slicer/engine/highlight/scoring"
	integration "fengshen-slicer/engine/modelclient"
)

type Binding struct {
	Binding   integration.ExecutionBindingRef
	Component integration.ExecutionComponentRef
}

// The private receipt keeps transport injection independent of opaque runtime
// credentials/jobs. Production receipts are created only by RuntimeClient.Submit.
type job struct {
	native   *integration.RuntimeJob
	snapshot integration.RuntimeSnapshot
}
type runtimeTransport interface {
	Upload(context.Context, string, int64, io.Reader) (integration.RuntimeAsset, error)
	Submit(context.Context, string, Binding, integration.RuntimeBody) (*job, error)
	Events(context.Context, *job, uint64, func(integration.RuntimeEvent) error) error
	Query(context.Context, *job) (integration.RuntimeSnapshot, error)
	Result(context.Context, *job) (integration.RuntimeResult, error)
	DownloadMP4(context.Context, *job, string, string) error
	Cancel(context.Context, *job) (integration.RuntimeSnapshot, error)
	Acknowledge(context.Context, *job) (integration.RuntimeSnapshot, error)
}
type sessionTransport struct {
	runtime *integration.RuntimeClient
	session *integration.RuntimeSessionHandle
}

func (t sessionTransport) Upload(ctx context.Context, typ string, size int64, r io.Reader) (integration.RuntimeAsset, error) {
	return t.runtime.Upload(ctx, t.session, typ, size, r)
}
func (t sessionTransport) Submit(ctx context.Context, id string, b Binding, body integration.RuntimeBody) (*job, error) {
	j, e := t.runtime.Submit(ctx, t.session, id, b.Binding, body)
	if e != nil {
		return nil, e
	}
	if j == nil {
		return nil, errResult
	}
	return &job{native: j, snapshot: j.Snapshot()}, nil
}
func (t sessionTransport) Events(ctx context.Context, j *job, cursor uint64, emit func(integration.RuntimeEvent) error) error {
	return t.runtime.Events(ctx, t.session, j.native, cursor, emit)
}
func (t sessionTransport) Query(ctx context.Context, j *job) (integration.RuntimeSnapshot, error) {
	return t.runtime.Query(ctx, t.session, j.native)
}
func (t sessionTransport) Result(ctx context.Context, j *job) (integration.RuntimeResult, error) {
	return t.runtime.Result(ctx, t.session, j.native)
}
func (t sessionTransport) DownloadMP4(ctx context.Context, j *job, resultID, target string) error {
	return t.runtime.DownloadMP4(ctx, t.session, j.native, resultID, target)
}
func (t sessionTransport) Cancel(ctx context.Context, j *job) (integration.RuntimeSnapshot, error) {
	return t.runtime.Cancel(ctx, t.session, j.native)
}

func (t sessionTransport) Acknowledge(ctx context.Context, j *job) (integration.RuntimeSnapshot, error) {
	return t.runtime.Acknowledge(ctx, t.session, j.native)
}

var (
	errResult                   = errors.New("center_result_invalid")
	errBinding                  = errors.New("center_binding_missing")
	errInput                    = errors.New("center_highlight_input_invalid")
	errMedia                    = errors.New("center_media_identity_invalid")
	ErrPreparedAudioRequired    = errors.New("center_prepared_audio_required")
	ErrStreamOptionsUnsupported = errors.New("center_stream_options_unsupported")
)

type jobFailure struct {
	state integration.RuntimeState
	code  string
}

func (e *jobFailure) Error() string       { return "center_job_" + string(e.state) }
func (e *jobFailure) FailureCode() string { return e.code }

func newJobFailure(state integration.RuntimeState, code string) error {
	// Preserve only native allowlist subcodes and numeric process exits.
	if strings.HasPrefix(code, "center_result_invalid/") {
		sub := strings.TrimPrefix(code, "center_result_invalid/")
		switch sub {
		case "window_unstable", "window_limit", "model_load", "state_init", "vad_model_load", "cancelled",
			"decode_failed", "vad_failed", "message_decode", "unexpected_eof", "window_chunk_limit", "history_limit",
			"output_limit", "output_write", "token_timeline", "vad_timeline", "arguments", "options_range", "native_exception":
			return &jobFailure{state: state, code: code}
		}
	}
	if strings.HasPrefix(code, "center_executor_failed/exit_") {
		value := strings.TrimPrefix(code, "center_executor_failed/exit_")
		if parsed, err := strconv.ParseUint(value, 10, 32); err == nil && strconv.FormatUint(parsed, 10) == value {
			return &jobFailure{state: state, code: code}
		}
	}
	// Match runtimejobs' fixed executor, cancellation and timeout codes only.
	switch code {
	case "center_model_incompatible",
		"center_binding_stale",
		"center_component_missing",
		"center_protocol_unsupported",
		"center_whisper_failed",
		"center_whisper_window_unstable",
		"center_llama_load_failed",
		"center_llama_inference_failed",
		"center_result_invalid",
		"center_request_invalid",
		"center_runtime_busy",
		"center_job_cancelled",
		"center_session_expired",
		"center_closed",
		"center_job_timeout",
		"center_queue_timeout",
		"subtitle_rewrite_invalid",
		"subtitle_rewrite_failed",
		"subtitle_remove_failed":
		return &jobFailure{state: state, code: code}
	default:
		return &jobFailure{state: state, code: "center_executor_failed"}
	}
}

type Client struct {
	transport               runtimeTransport
	grant                   func() integration.SessionScope
	bindings                map[string]Binding
	record                  func(integration.RuntimeSnapshot) error
	complete                func(integration.RuntimeCompletion) error
	reject                  func(integration.RuntimeSnapshot, string) error
	wait                    func(context.Context, time.Duration) error
	task, session, instance string
}

// New borrows an existing runtime session; it neither grants authorization nor
// owns session shutdown. record must persist non-secret job receipts and may be
// called concurrently when the caller runs multiple operations concurrently.
// complete is required: it must durably store the entire owned result receipt in
// the task's private directory before returning. It can contain private dialogue.
func New(runtime *integration.RuntimeClient, session *integration.RuntimeSessionHandle, bindings []Binding, record func(integration.RuntimeSnapshot) error, complete func(integration.RuntimeCompletion) error, reject func(integration.RuntimeSnapshot, string) error) (*Client, error) {
	if runtime == nil || session == nil {
		return nil, errors.New("center_session_invalid")
	}
	return newClient(sessionTransport{runtime, session}, session.Scope, bindings, record, complete, reject)
}
func bindingKey(scene, component string) string { return scene + "/" + component }
func newClient(transport runtimeTransport, grant func() integration.SessionScope, bindings []Binding, record func(integration.RuntimeSnapshot) error, complete func(integration.RuntimeCompletion) error, reject func(integration.RuntimeSnapshot, string) error) (*Client, error) {
	if transport == nil || grant == nil || record == nil || complete == nil || reject == nil || len(bindings) == 0 {
		return nil, errInput
	}
	g := grant()
	if g.SessionID == "" || g.TaskID == "" {
		return nil, errors.New("center_session_denied")
	}
	c := &Client{transport: transport, grant: grant, bindings: make(map[string]Binding), record: record, complete: complete, reject: reject, wait: waitForSubmitRetry, task: g.TaskID, session: g.SessionID, instance: g.InstanceID}
	for _, b := range bindings {
		sceneAllowed := b.Binding.Scene == "highlight.transcribe" || b.Binding.Scene == "highlight.score" || b.Binding.Scene == "highlight.vision" || b.Binding.Scene == integration.SceneSubtitleRewrite || b.Binding.Scene == integration.SceneSubtitleRemove
		if !sceneAllowed || b.Binding.Validate() != nil || b.Component.Validate(b.Binding.Scene) != nil || !g.Allows(g.TaskID, b.Binding) {
			return nil, errors.New("center_session_denied")
		}
		key := bindingKey(b.Binding.Scene, b.Component.ID)
		if _, exists := c.bindings[key]; exists {
			return nil, errInput
		}
		c.bindings[key] = b
	}
	return c, nil
}
func (c *Client) binding(scene, component string) (Binding, error) {
	if c == nil {
		return Binding{}, errBinding
	}
	b, ok := c.bindings[bindingKey(scene, component)]
	if !ok {
		return Binding{}, errBinding
	}
	g := c.grant()
	if g.TaskID != c.task || g.SessionID != c.session || g.InstanceID != c.instance || !g.Allows(c.task, b.Binding) {
		return Binding{}, errors.New("center_session_denied")
	}
	return b, nil
}
func requestID() (string, error) {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	return hex.EncodeToString(b[:]), nil
}
func itoa(v int64) string { return strconv.FormatInt(v, 10) }

const maxSubmitCapacityWait = 35 * time.Minute

func waitForSubmitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func submitCapacityRetryDelay(attempt int) time.Duration {
	if attempt >= 4 {
		return 30 * time.Second
	}
	return 2 * time.Second << attempt
}

func submitCapacityFull(err error) bool {
	var httpFailure *integration.RuntimeHTTPError
	return errors.As(err, &httpFailure) && httpFailure.Status == 507 && httpFailure.Code == "center_spool_full"
}

type streamSubmitError struct{ err error }

func (e *streamSubmitError) Error() string { return e.err.Error() }
func (e *streamSubmitError) Unwrap() error { return e.err }

// run retries only explicit capacity rejections with the same idempotent request,
// then resumes its event cursor across bounded reconnects. A disconnected event
// stream is not cancellation and never causes a replay.
func (c *Client) run(ctx context.Context, b Binding, id string, body integration.RuntimeBody, consume func(integration.RuntimeEvent) (bool, error), validate func(integration.RuntimeResult) error) (integration.RuntimeResult, error) {
	return c.runJob(ctx, b, id, body, consume, func(_ *job, result integration.RuntimeResult) error {
		if validate == nil {
			return errResult
		}
		return validate(result)
	})
}

// runJob lets media operations publish and validate their result before the
// durable completion and acknowledgement are written.
func (c *Client) runJob(ctx context.Context, b Binding, id string, body integration.RuntimeBody, consume func(integration.RuntimeEvent) (bool, error), validate func(*job, integration.RuntimeResult) error) (result integration.RuntimeResult, err error) {
	if err = ctx.Err(); err != nil {
		return result, err
	}
	var j *job
	var e error
	capacityWait := time.Duration(0)
	for attempt := 0; ; attempt++ {
		j, e = c.transport.Submit(ctx, id, b, body)
		if e == nil {
			break
		}
		if !submitCapacityFull(e) {
			return result, &streamSubmitError{err: e}
		}
		delay := submitCapacityRetryDelay(attempt)
		if capacityWait+delay > maxSubmitCapacityWait {
			return result, &streamSubmitError{err: e}
		}
		if waitErr := c.wait(ctx, delay); waitErr != nil {
			return result, &streamSubmitError{err: errors.Join(e, waitErr)}
		}
		capacityWait += delay
	}
	if j == nil || j.snapshot.TaskID != c.task || j.snapshot.SessionID != c.session || j.snapshot.Binding != b.Binding || j.snapshot.RequestID != id {
		return result, errResult
	}
	consumerCancelled := false
	terminalSettled := false
	var callbackErr error
	defer func() {
		if ctx.Err() != nil {
			err = errors.Join(err, ctx.Err())
		}
		streamCursorExpired := consume != nil && errors.Is(err, integration.ErrRuntimeEventCursorExpired)
		if err != nil && !terminalSettled && (ctx.Err() != nil || consumerCancelled || callbackErr != nil || streamCursorExpired) {
			cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			snapshot, cancelErr := c.transport.Cancel(cancelCtx, j)
			if cancelErr == nil {
				cancelErr = c.record(snapshot)
			}
			err = errors.Join(err, cancelErr)
		}
	}()
	if err = c.record(j.snapshot); err != nil {
		return result, err
	}
	var commits []integration.RuntimeStreamCommit
	commitBytes := 0
	err = c.transport.Events(ctx, j, 0, func(v integration.RuntimeEvent) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if v.Commit != nil {
			raw, e := json.Marshal(v.Commit)
			commitBytes += len(raw)
			if e != nil || commitBytes > 4<<20 || len(commits) >= 16384 {
				callbackErr = errResult
				return errResult
			}
			var owned integration.RuntimeStreamCommit
			if json.Unmarshal(raw, &owned) != nil {
				callbackErr = errResult
				return errResult
			}
			commits = append(commits, owned)
		}
		if consume == nil {
			if v.Commit != nil {
				callbackErr = errResult
				return errResult
			}
			return nil
		}
		cancel, e := consume(v)
		consumerCancelled = consumerCancelled || cancel
		if e != nil {
			callbackErr = e
		}
		return e
	})
	if callbackErr != nil {
		return result, callbackErr
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	snapshot, e := c.transport.Query(ctx, j)
	if e != nil {
		return result, e
	}
	old := j.snapshot
	if snapshot.ID != old.ID || snapshot.TaskID != c.task || snapshot.SessionID != c.session || snapshot.RequestID != old.RequestID || snapshot.Binding != old.Binding || snapshot.BodySHA256 != old.BodySHA256 || !snapshot.CreatedAt.Equal(old.CreatedAt) || snapshot.Cursor < old.Cursor {
		return result, errResult
	}
	if err = c.record(snapshot); err != nil {
		return result, err
	}
	if !snapshot.State.Terminal() {
		return result, errors.New("center_job_not_terminal")
	}
	terminalSettled = true
	if snapshot.State != "succeeded" {
		return result, newJobFailure(snapshot.State, snapshot.Code)
	}
	result, err = c.transport.Result(ctx, j)
	if err == nil && result.Component != b.Component {
		err = errResult
	}
	if err == nil {
		if validate == nil {
			err = errResult
		} else {
			err = validate(j, result)
		}
	}
	var owned integration.RuntimeCompletion
	if err == nil {
		receipt := integration.RuntimeCompletion{Snapshot: snapshot, Body: body, Result: result, Commits: commits}
		if err = receipt.Validate(); err == nil {
			raw, e := json.Marshal(receipt)
			if e != nil {
				err = errResult
			} else if json.Unmarshal(raw, &owned) != nil {
				err = errResult
			}
		}
	}
	if err == nil {
		err = c.complete(owned)
	}
	if err != nil {
		// The center succeeded but the client rejected the result or could not
		// durably store it. Record a terminal rejection so the job is accounted
		// for and the outcome gate does not treat it as an unresolved leak.
		return result, errors.Join(err, c.reject(snapshot, "center_client_rejected"))
	}
	ack, e := c.transport.Acknowledge(ctx, j)
	if e != nil {
		return result, e
	}
	if ack.ID != snapshot.ID || ack.SessionID != snapshot.SessionID || ack.TaskID != snapshot.TaskID || ack.RequestID != snapshot.RequestID || ack.Binding != snapshot.Binding || ack.BodySHA256 != snapshot.BodySHA256 || !ack.CreatedAt.Equal(snapshot.CreatedAt) || ack.State != "succeeded" || !ack.Acknowledged || ack.Cursor < snapshot.Cursor {
		return result, errResult
	}
	return result, c.record(ack)
}

// Scorer selects an explicitly frozen score or vision binding. Invalid or absent
// scenes return an adapter that fails when called, rather than falling back.
func (c *Client) Scorer(scene string) scoring.Scorer { return &scorer{client: c, scene: scene} }
