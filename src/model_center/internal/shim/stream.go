package shim

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/aura-bootstrap/fengshen_model_center/internal/componentprotocol"
	"github.com/aura-bootstrap/fengshen_model_center/internal/runtimeprocess"
	"github.com/aura-bootstrap/fengshen_model_center/internal/upstream/highlight/transcript"
	"github.com/coder/websocket"
)

const (
	streamArgument    = "--fengshen-stream-v1"
	maxStreamEpisodes = 4
)

var (
	errStreamBusy     = errors.New("component_busy")
	errStreamIdentity = errors.New("stream_model_identity")
	errStreamChild    = errors.New("stream_child_error")
)

// streamWorker is process-wide. Its child and buffered reader must move between
// episode leases together; splitting them can consume another episode's output.
type streamWorker struct {
	child  Child
	reader *bufio.Reader
	args   []string

	firstDuration    float64
	declaredDuration float64
	episodes         int
	busy             bool

	closeOnce sync.Once
	closeErr  error
}

func (w *streamWorker) Close() error {
	w.closeOnce.Do(func() { w.closeErr = w.child.Close() })
	return w.closeErr
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	if !s.requireMode(w, ModeWhisperStream) {
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer c.Close(websocket.StatusNormalClosure, "")
	c.SetReadLimit(componentprotocol.MaxWSFrame + 1024)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	_, data, err := c.Read(ctx)
	if err != nil {
		return
	}
	start, err := componentprotocol.DecodeStream(data)
	if err != nil || start.Type != "start" {
		writeStreamError(ctx, c, start, "component_request")
		return
	}
	worker, err := s.acquireStream(start)
	if err != nil {
		code := "component_start_failed"
		switch {
		case errors.Is(err, errStreamBusy):
			code = "component_busy"
		case errors.Is(err, errStreamIdentity):
			code = "component_request"
		}
		writeStreamError(ctx, c, start, code)
		return
	}
	reusable := false
	defer func() { s.releaseStream(worker, reusable) }()

	if err := exchangeStream(ctx, c, worker, start, data, "ready", 0); err != nil {
		if !errors.Is(err, errStreamChild) {
			writeStreamExchangeError(ctx, c, start, worker.child)
		}
		return
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		msg, err := componentprotocol.DecodeStream(data)
		if err != nil || msg.RequestID != start.RequestID || msg.EpisodeNumber != start.EpisodeNumber || (msg.Type != "audio" && msg.Type != "finalize") {
			writeStreamError(ctx, c, start, "component_request")
			return
		}
		if (msg.Type == "audio" || msg.Type == "finalize") && msg.Revision < 1 {
			writeStreamError(ctx, c, start, "component_request")
			return
		}
		expected := "hypothesis"
		if msg.Type == "finalize" {
			expected = "final"
		}
		if err := exchangeStream(ctx, c, worker, start, data, expected, msg.Revision); err != nil {
			if !errors.Is(err, errStreamChild) {
				writeStreamExchangeError(ctx, c, start, worker.child)
			}
			return
		}
		if msg.Type == "finalize" {
			// A normal final returns the lease only. The next WS supplies a fresh
			// start and reuses the loaded native model and VAD contexts.
			reusable = true
			return
		}
	}
}

func (s *Server) acquireStream(start componentprotocol.StreamMessage) (*streamWorker, error) {
	args := []string{streamArgument, "--model", start.Models["whisper-asr"]}
	if start.VAD {
		args = append(args, "--vad", "--vad-model", start.Models["whisper-vad"])
	}
	duration := *start.DurationSec
	s.streamMu.Lock()
	if s.isClosed() {
		s.streamMu.Unlock()
		return nil, errStreamBusy
	}
	if worker := s.streamWorker; worker != nil {
		if worker.busy {
			s.streamMu.Unlock()
			return nil, errStreamBusy
		}
		if !slices.Equal(worker.args, args) {
			s.streamMu.Unlock()
			return nil, errStreamIdentity
		}
		if worker.episodes >= maxStreamEpisodes || worker.declaredDuration+duration > 4*worker.firstDuration {
			s.streamWorker = nil
			s.streamMu.Unlock()
			_ = worker.Close()
			return nil, errStreamBusy
		}
		worker.busy = true
		worker.episodes++
		worker.declaredDuration += duration
		s.streamMu.Unlock()
		return worker, nil
	}

	// The process belongs to the Server, not to the first WebSocket request.
	child, err := s.startChild(s.streamCtx, s.cfg.Target, args, streamLimits(4*duration))
	if err != nil {
		s.streamMu.Unlock()
		return nil, err
	}
	worker := &streamWorker{
		child: child, reader: bufio.NewReaderSize(child.Stdout(), componentprotocol.MaxWSFrame+2),
		args: args, firstDuration: duration, declaredDuration: duration, episodes: 1, busy: true,
	}
	s.streamWorker = worker
	s.streamMu.Unlock()
	go func() { _, _ = io.Copy(io.Discard, child.Stderr()) }()
	return worker, nil
}

func (s *Server) releaseStream(worker *streamWorker, reusable bool) {
	s.streamMu.Lock()
	if s.streamWorker == worker {
		if reusable {
			worker.busy = false
		} else {
			s.streamWorker = nil
		}
	}
	s.streamMu.Unlock()
	if !reusable {
		_ = worker.Close()
	}
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// exchangeStream validates the native response before exposing it to the WS.
// Any native error or protocol/read/write failure invalidates the worker lease.
func exchangeStream(ctx context.Context, c *websocket.Conn, worker *streamWorker, start componentprotocol.StreamMessage, raw []byte, expected string, revision uint64) error {
	if err := writeChildLine(worker.child.Stdin(), childMessage(raw)); err != nil {
		return err
	}
	line, err := readChildLine(worker.reader)
	if err != nil {
		return err
	}
	line = childLine(line)
	var response struct {
		Protocol      string `json:"protocol"`
		Type          string `json:"type"`
		RequestID     string `json:"request_id"`
		EpisodeNumber int    `json:"episode_number"`
		Revision      uint64 `json:"revision"`
	}
	if json.Unmarshal(line, &response) != nil || response.Protocol != componentprotocol.StreamWSv1 ||
		response.RequestID != start.RequestID || response.EpisodeNumber != start.EpisodeNumber {
		return errors.New("shim_response_invalid")
	}
	if response.Type == "error" {
		if err := c.Write(ctx, websocket.MessageText, line); err != nil {
			return err
		}
		_ = c.Close(websocket.StatusInternalError, "component failed")
		return errStreamChild
	}
	if response.Type != expected || response.Revision != revision {
		return errors.New("shim_response_invalid")
	}
	return c.Write(ctx, websocket.MessageText, line)
}

func streamLimits(durationSec float64) Limits {
	samples := int64(durationSec * 16000)
	chunks := (samples + 31999) / 32000
	return Limits{In: samples*3 + chunks*1024 + 4096, Out: (chunks + 2) * (1 << 20), Err: 4 << 20, Buffer: 2 << 20}
}

func writeChildLine(w io.Writer, raw []byte) error {
	if len(raw) > componentprotocol.MaxWSFrame {
		return errors.New("shim_frame_too_large")
	}
	if _, err := w.Write(raw); err != nil {
		return err
	}
	_, err := w.Write([]byte("\n"))
	return err
}

// childStartMessage converts the WS envelope to the legacy NDJSON start message.
// Model bindings stay shim-owned and are not forwarded to the child.
func childMessage(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	delete(fields, "models")
	delete(fields, "vad")
	fields["protocol"], _ = json.Marshal(transcript.StreamProtocolVersion)
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}

func childLine(raw []byte) []byte {
	return bytes.ReplaceAll(raw, []byte(transcript.StreamProtocolVersion), []byte(componentprotocol.StreamWSv1))
}

func readChildLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, err
	}
	if len(line) > componentprotocol.MaxWSFrame {
		return nil, errors.New("shim_frame_too_large")
	}
	if n := len(line); n >= 2 && line[n-2] == '\r' && line[n-1] == '\n' {
		line = line[:n-2]
	} else if n >= 1 && line[n-1] == '\n' {
		line = line[:n-1]
	}
	if len(line) == 0 || !json.Valid(line) {
		return nil, errors.New("shim_frame_invalid")
	}
	return line, nil
}

func writeStreamExchangeError(ctx context.Context, c *websocket.Conn, start componentprotocol.StreamMessage, child Child) {
	waited := make(chan error, 1)
	go func() { waited <- child.Wait() }()
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case err := <-waited:
		var exit *runtimeprocess.ExitError
		if errors.As(err, &exit) && exit != nil {
			writeStreamError(ctx, c, start, "component_failed", exit.Code)
			return
		}
	case <-timer.C:
	}
	writeStreamError(ctx, c, start, "component_failed")
}

func writeStreamError(ctx context.Context, c *websocket.Conn, start componentprotocol.StreamMessage, code string, exitCode ...uint32) {
	fields := map[string]any{
		"protocol":       componentprotocol.StreamWSv1,
		"type":           "error",
		"request_id":     start.RequestID,
		"episode_number": start.EpisodeNumber,
		"error_code":     code,
	}
	if len(exitCode) == 1 {
		fields["exit_code"] = exitCode[0]
	}
	msg, _ := json.Marshal(fields)
	_ = c.Write(ctx, websocket.MessageText, msg)
	c.Close(websocket.StatusInternalError, "stream failed")
}
