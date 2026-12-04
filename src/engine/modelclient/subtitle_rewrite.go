package modelclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const SceneSubtitleRewrite = "subtitle.rewrite"
const SubtitleRewriteProtocol = "subtitle_rewrite/v1"

// RewriteInput explicitly carries the borrowed session and frozen identity.
// RuntimeClient remains stateless; no mutable default session or binding is
// consulted. Receipt callbacks must durably persist before Acknowledge succeeds.
type RewriteInput struct {
	Session   *RuntimeSessionHandle
	Binding   ExecutionBindingRef
	Component ExecutionComponentRef
	Cues      []RuntimeRewriteCue
	Record    func(RuntimeSnapshot) error
	Complete  func(RuntimeCompletion) error
	Reject    func(RuntimeSnapshot, string) error
	Progress  func(RuntimeProgress) error
}

type RewriteResult struct {
	Items []RuntimeRewriteItem
}

type SubtitleError struct{ Code string }

func (e *SubtitleError) Error() string { return e.Code }
func (e *SubtitleError) Is(target error) bool {
	other, ok := target.(*SubtitleError)
	return ok && other.Code == e.Code
}

var (
	ErrCenterUnavailable      = &SubtitleError{Code: "center_unavailable"}
	ErrCenterBindingMissing   = &SubtitleError{Code: "center_binding_missing"}
	ErrSubtitleRewriteInvalid = &SubtitleError{Code: "subtitle_rewrite_invalid"}
	ErrSubtitleRewriteFailed  = &SubtitleError{Code: "subtitle_rewrite_failed"}
	ErrSubtitleNoSpeech       = &SubtitleError{Code: "subtitle_no_speech"}
	ErrSubtitleSourceInvalid  = &SubtitleError{Code: "subtitle_source_invalid"}
	ErrSubtitleSourceNotFound = &SubtitleError{Code: "subtitle_source_not_found"}
)

// SubtitleDiagnostic is safe for UI display. It never includes provider text,
// paths, cue contents, credentials or arbitrary callback errors.
func SubtitleDiagnostic(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "字幕处理已取消。"
	case errors.Is(err, context.DeadlineExceeded):
		return "字幕处理超时，请稍后重试。"
	case errors.Is(err, ErrCenterBindingMissing):
		return "本地字幕模型尚未完成绑定，请先在模型中心准备文本模型。"
	case errors.Is(err, ErrSubtitleRewriteInvalid):
		return "字幕模型返回了无效结果，本次版本未采用。"
	case errors.Is(err, ErrSubtitleRewriteFailed):
		return "本地字幕改写失败，本次版本未采用。"
	case errors.Is(err, ErrSubtitleNoSpeech):
		return "未识别到可用语音，未生成字幕。"
	case errors.Is(err, ErrSubtitleSourceInvalid):
		return "字幕来源内容无效，请检查旁路字幕或已有转写。"
	case errors.Is(err, ErrSubtitleSourceNotFound):
		return "未找到可用字幕来源。"
	case errors.Is(err, ErrCenterUnavailable):
		return "本地模型中心不可用，请确认模型中心已启动。"
	default:
		return "字幕处理失败，本次版本未采用。"
	}
}

func subtitleRewriteError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var subtitle *SubtitleError
	if errors.As(err, &subtitle) {
		return subtitle
	}
	var httpError *RuntimeHTTPError
	if errors.As(err, &httpError) {
		switch httpError.Code {
		case "center_binding_missing", "center_binding_stale", "center_session_denied", "center_protocol_unsupported", "center_component_missing", "center_component_unverified":
			return ErrCenterBindingMissing
		case "center_request_invalid", "center_request_too_large", "center_result_invalid", "subtitle_rewrite_invalid":
			return ErrSubtitleRewriteInvalid
		case "center_llama_load_failed", "center_llama_inference_failed", "center_executor_failed", "center_job_timeout", "subtitle_rewrite_failed":
			return ErrSubtitleRewriteFailed
		default:
			return ErrCenterUnavailable
		}
	}
	switch {
	case errors.Is(err, errRuntimeInvalid), errors.Is(err, ErrSubtitleRewriteInvalid):
		return ErrSubtitleRewriteInvalid
	case errors.Is(err, ErrCenterBindingMissing):
		return ErrCenterBindingMissing
	default:
		return ErrCenterUnavailable
	}
}

func rewriteRequestID() (string, error) {
	var value [32]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}

// RewriteSubtitles uses the existing submit/SSE/query/result/receipt/ack
// lifecycle. It submits exactly once and never retries an uncertain submission.
func (c *RuntimeClient) RewriteSubtitles(ctx context.Context, input RewriteInput) (RewriteResult, error) {
	result, err := c.rewriteSubtitles(ctx, input)
	if err != nil {
		return RewriteResult{}, subtitleRewriteError(err)
	}
	return result, nil
}

func (c *RuntimeClient) rewriteSubtitles(ctx context.Context, input RewriteInput) (result RewriteResult, err error) {
	if c == nil || input.Session == nil {
		return result, ErrCenterUnavailable
	}
	if input.Binding.Scene != SceneSubtitleRewrite || input.Component.ID != "llama-runtime" || input.Component.Protocol != SubtitleRewriteProtocol ||
		!input.Session.Scope().Allows(input.Session.Scope().TaskID, input.Binding) || input.Component.Validate(input.Binding.Scene) != nil {
		return result, ErrCenterBindingMissing
	}
	if input.Record == nil || input.Complete == nil || input.Reject == nil {
		return result, ErrSubtitleRewriteInvalid
	}
	wire := RuntimeRewriteInput{Cues: append([]RuntimeRewriteCue(nil), input.Cues...)}
	body := RuntimeBody{Component: input.Component, Rewrite: &wire}
	if !body.validate(SceneSubtitleRewrite) {
		return result, ErrSubtitleRewriteInvalid
	}
	requestID, err := rewriteRequestID()
	if err != nil {
		return result, ErrSubtitleRewriteFailed
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	job, err := c.Submit(ctx, input.Session, requestID, input.Binding, body)
	if err != nil {
		return result, err
	}
	snapshot := job.Snapshot()
	if snapshot.TaskID != input.Session.Scope().TaskID || snapshot.SessionID != input.Session.Scope().SessionID || snapshot.Binding != input.Binding || snapshot.RequestID != requestID {
		return result, errRuntimeInvalid
	}
	defer func() {
		if ctx.Err() != nil {
			err = errors.Join(err, ctx.Err())
		}
		if err != nil {
			cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			cancelSnapshot, cancelErr := c.Cancel(cancelCtx, input.Session, job)
			if cancelErr == nil {
				cancelErr = input.Record(cancelSnapshot)
			}
			err = errors.Join(err, cancelErr)
		}
	}()
	if err = input.Record(snapshot); err != nil {
		return result, err
	}
	err = c.Events(ctx, input.Session, job, 0, func(event RuntimeEvent) error {
		if event.Commit != nil {
			return errRuntimeInvalid
		}
		if event.Progress != nil && input.Progress != nil {
			if progressErr := input.Progress(*event.Progress); progressErr != nil {
				return progressErr
			}
		}
		return ctx.Err()
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	snapshot, err = c.Query(ctx, input.Session, job)
	if err != nil {
		return result, err
	}
	previous := job.Snapshot()
	if snapshot.ID != previous.ID || snapshot.TaskID != previous.TaskID || snapshot.SessionID != previous.SessionID || snapshot.RequestID != previous.RequestID || snapshot.Binding != previous.Binding || snapshot.BodySHA256 != previous.BodySHA256 || !snapshot.CreatedAt.Equal(previous.CreatedAt) || snapshot.Cursor < previous.Cursor {
		return result, errRuntimeInvalid
	}
	if err = input.Record(snapshot); err != nil {
		return result, err
	}
	if !snapshot.State.Terminal() {
		return result, ErrCenterUnavailable
	}
	if snapshot.State != "succeeded" {
		switch snapshot.Code {
		case "subtitle_rewrite_invalid", "center_result_invalid", "center_request_invalid":
			return result, ErrSubtitleRewriteInvalid
		case "center_binding_missing", "center_binding_stale":
			return result, ErrCenterBindingMissing
		default:
			return result, ErrSubtitleRewriteFailed
		}
	}
	wireResult, err := c.Result(ctx, input.Session, job)
	if err != nil {
		return result, errors.Join(err, input.Reject(snapshot, "center_client_rejected"))
	}
	if !RuntimeRewriteResultValid(&wire, wireResult.Rewrite) || wireResult.Component != input.Component {
		return result, errors.Join(errRuntimeInvalid, input.Reject(snapshot, "center_client_rejected"))
	}
	receipt := RuntimeCompletion{Snapshot: snapshot, Body: body, Result: wireResult}
	if err = receipt.Validate(); err != nil {
		return result, errors.Join(err, input.Reject(snapshot, "center_client_rejected"))
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return result, errors.Join(errRuntimeInvalid, input.Reject(snapshot, "center_client_rejected"))
	}
	var owned RuntimeCompletion
	if json.Unmarshal(raw, &owned) != nil || owned.Validate() != nil {
		return result, errors.Join(errRuntimeInvalid, input.Reject(snapshot, "center_client_rejected"))
	}
	if err = input.Complete(owned); err != nil {
		return result, errors.Join(ErrSubtitleRewriteFailed, input.Reject(snapshot, "center_client_rejected"))
	}
	acknowledged, err := c.Acknowledge(ctx, input.Session, job)
	if err != nil {
		return result, err
	}
	if !acknowledged.Acknowledged || acknowledged.State != "succeeded" {
		return result, errRuntimeInvalid
	}
	if err = input.Record(acknowledged); err != nil {
		return result, err
	}
	result.Items = append([]RuntimeRewriteItem(nil), wireResult.Rewrite.Items...)
	return result, nil
}
