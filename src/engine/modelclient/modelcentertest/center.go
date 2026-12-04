// Package modelcentertest 提供 HTTP 级假模型中心:只实现客户端 runtime 传输协议,
// 不做任何推理。应用层全链仿真用它替换真实中心,推理由调用方注入的 Handler 决定。
// 生产代码不得导入本包。
package modelcentertest

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	integration "fengshen-slicer/engine/modelclient"
)

// Request 是一次已准入的提交。Body 已通过客户端严格解码,与冻结字节一致。
type Request struct {
	Scene     string
	RequestID string
	SessionID string
	TaskID    string
	Binding   integration.ExecutionBindingRef
	Body      integration.RuntimeBody
}

// Response 描述假中心的终态与产物。Code 非空即终态 failed;Hold 让任务停在
// running 直到被取消,用于验证取消路径。Commits 走 SSE,Stream 是结果里的累计终值。
type Response struct {
	Items   []integration.RuntimeTranscriptItem
	Events  []*integration.RuntimeRawEvent
	Commits []integration.RuntimeStreamCommit
	Stream  *integration.RuntimeStreamCommit
	Rewrite *integration.RuntimeRewriteResult
	Code    string
	Hold    bool
}

type Options struct {
	Handler              func(Request) Response
	DropFirstEventStream bool
	EventHTTPStatus      int
}

type Center struct {
	URL string

	server               *httptest.Server
	mu                   sync.Mutex
	jobs                 map[string]*job
	assets               map[string][]byte
	seen                 []Request
	eventRequests        int
	eventCursors         []uint64
	eventHTTPStatus      int
	dropFirstEventStream bool
	droppedEventStream   bool
}

type job struct {
	id, session, task, requestID string
	binding                      integration.ExecutionBindingRef
	bodySHA                      string
	body                         integration.RuntimeBody
	createdAt                    time.Time
	finishedAt                   time.Time
	cursor                       uint64
	state                        integration.RuntimeState
	code                         string
	acknowledged                 bool
	cancelCalls                  int
	response                     Response
	release                      chan struct{}
	released                     bool
}

func New(options Options) *Center {
	c := &Center{jobs: map[string]*job{}, assets: map[string][]byte{}, dropFirstEventStream: options.DropFirstEventStream, eventHTTPStatus: options.EventHTTPStatus}
	handler := options.Handler
	if handler == nil {
		handler = func(Request) Response { return Response{Code: "center_executor_failed"} }
	}
	c.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.serve(w, r, handler)
	}))
	c.URL = c.server.URL
	return c
}

func (c *Center) Close() { c.server.Close() }

// Requests 返回已准入提交的顺序副本,供断言「哪些场景真的被调用过」。
func (c *Center) Requests() []Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Request(nil), c.seen...)
}

func (c *Center) EventRequests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.eventRequests
}

// EventCursors returns the Last-Event-ID value observed on each connection.
// A missing header is the initial cursor zero.
func (c *Center) EventCursors() []uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint64(nil), c.eventCursors...)
}

// Snapshot exposes server-side lifecycle evidence for a submitted request. The
// cancel count proves that the client sent POST /cancel; a local context error
// alone cannot satisfy cancellation tests.
func (c *Center) Snapshot(requestID string) (integration.RuntimeSnapshot, int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	j := c.jobs["job-"+requestID]
	if j == nil {
		return integration.RuntimeSnapshot{}, 0, false
	}
	return j.snapshot(), j.cancelCalls, true
}

func (c *Center) serve(w http.ResponseWriter, r *http.Request, handler func(Request) Response) {
	path := r.URL.Path
	switch {
	case path == integration.StatePath && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, struct{}{})
	case path == integration.RuntimeAssetsPath && r.Method == http.MethodPost:
		c.upload(w, r)
	case path == integration.RuntimeJobsPath && r.Method == http.MethodPost:
		c.submit(w, r, handler)
	case strings.HasPrefix(path, integration.RuntimeJobsPath+"/"):
		c.jobRoute(w, r, strings.TrimPrefix(path, integration.RuntimeJobsPath+"/"))
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	raw, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "encode", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// upload 回读真实 WAV 头派生元数据:客户端会逐项比对采样率/声道/时长与 prepared 身份。
func (c *Center) upload(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<30))
	if err != nil {
		http.Error(w, "read", http.StatusBadRequest)
		return
	}
	sum := sha256.Sum256(raw)
	id := "asset-" + hex.EncodeToString(sum[:8])
	metadata := integration.RuntimeAssetMetadata{Kind: "image", Bytes: strconv.Itoa(len(raw)), SHA256: hex.EncodeToString(sum[:]), Width: 2, Height: 2}
	if r.Header.Get("Content-Type") == "audio/wav" {
		rate, channels, samples, ok := wavShape(raw)
		if !ok {
			http.Error(w, "wav", http.StatusBadRequest)
			return
		}
		metadata = integration.RuntimeAssetMetadata{Kind: "wav", Bytes: strconv.Itoa(len(raw)), SHA256: hex.EncodeToString(sum[:]), SampleRate: rate, Channels: channels, DurationSeconds: float64(samples) / float64(rate)}
	}
	c.mu.Lock()
	c.assets[id] = raw
	c.mu.Unlock()
	writeJSON(w, http.StatusCreated, integration.RuntimeAsset{ID: id, Metadata: metadata})
}

func wavShape(raw []byte) (rate uint32, channels uint16, samples int64, ok bool) {
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return 0, 0, 0, false
	}
	for pos := 12; pos+8 <= len(raw); {
		size := int(binary.LittleEndian.Uint32(raw[pos+4 : pos+8]))
		body := raw[pos+8:]
		if size > len(body) {
			return 0, 0, 0, false
		}
		switch string(raw[pos : pos+4]) {
		case "fmt ":
			if size < 16 {
				return 0, 0, 0, false
			}
			channels = binary.LittleEndian.Uint16(body[2:4])
			rate = binary.LittleEndian.Uint32(body[4:8])
		case "data":
			if channels == 0 || rate == 0 {
				return 0, 0, 0, false
			}
			return rate, channels, int64(size) / (int64(channels) * 2), true
		}
		pos += 8 + size
		if size%2 == 1 {
			pos++
		}
	}
	return 0, 0, 0, false
}

func (c *Center) submit(w http.ResponseWriter, r *http.Request, handler func(Request) Response) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, "read", http.StatusBadRequest)
		return
	}
	var envelope struct {
		RequestID string          `json:"request_id"`
		Binding   json.RawMessage `json:"binding"`
		Body      json.RawMessage `json:"body"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.RequestID == "" {
		http.Error(w, "request", http.StatusBadRequest)
		return
	}
	var body integration.RuntimeBody
	if json.Unmarshal(envelope.Body, &body) != nil {
		http.Error(w, "body", http.StatusBadRequest)
		return
	}
	var binding integration.ExecutionBindingRef
	if json.Unmarshal(envelope.Binding, &binding) != nil {
		http.Error(w, "binding", http.StatusBadRequest)
		return
	}
	// 冻结字节与客户端同构:Binding/Body 按 Go 字段名与顺序,取wire原样压缩。
	frozen := append(append(append([]byte(`{"Binding":`), compact(envelope.Binding)...), `,"Body":`...), compact(envelope.Body)...)
	frozen = append(frozen, '}')
	sum := sha256.Sum256(frozen)
	session, task := r.Header.Get(integration.RuntimeSessionHeader), r.Header.Get(integration.RuntimeTaskHeader)
	request := Request{Scene: binding.Scene, RequestID: envelope.RequestID, SessionID: session, TaskID: task, Binding: binding, Body: body}
	response := handler(request)
	j := &job{
		id: "job-" + envelope.RequestID, session: session, task: task, requestID: envelope.RequestID,
		binding: binding, bodySHA: hex.EncodeToString(sum[:]), body: body,
		createdAt: time.Now().UTC(), cursor: 1, state: "queued", response: response, release: make(chan struct{}),
	}
	c.mu.Lock()
	c.jobs[j.id] = j
	c.seen = append(c.seen, request)
	snapshot := j.snapshot()
	c.mu.Unlock()
	writeJSON(w, http.StatusAccepted, snapshot)
}

func compact(raw json.RawMessage) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return raw
	}
	return buf.Bytes()
}

func (j *job) snapshot() integration.RuntimeSnapshot {
	snapshot := integration.RuntimeSnapshot{
		ID: j.id, SessionID: j.session, TaskID: j.task, RequestID: j.requestID,
		Binding: j.binding, BodySHA256: j.bodySHA, State: j.state, Code: j.code,
		CreatedAt: j.createdAt, Cursor: j.cursor, Acknowledged: j.acknowledged,
	}
	if j.state.Terminal() {
		snapshot.FinishedAt = j.finishedAt
	}
	return snapshot
}

func (c *Center) jobRoute(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")
	c.mu.Lock()
	j := c.jobs[parts[0]]
	c.mu.Unlock()
	if j == nil || j.session != r.Header.Get(integration.RuntimeSessionHeader) || j.task != r.Header.Get(integration.RuntimeTaskHeader) {
		http.NotFound(w, r)
		return
	}
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		c.mu.Lock()
		snapshot := j.snapshot()
		c.mu.Unlock()
		writeJSON(w, http.StatusOK, snapshot)
	case len(parts) == 2 && parts[1] == "events" && r.Method == http.MethodGet:
		cursor, _ := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64)
		c.mu.Lock()
		c.eventRequests++
		c.eventCursors = append(c.eventCursors, cursor)
		status := c.eventHTTPStatus
		c.mu.Unlock()
		if status != 0 {
			code := "center_request_invalid"
			if status == http.StatusGone {
				code = integration.ErrRuntimeEventCursorExpired.Error()
			}
			writeJSON(w, status, map[string]string{"code": code})
			return
		}
		c.events(w, r, j)
	case len(parts) == 2 && parts[1] == "ack" && r.Method == http.MethodPost:
		c.mu.Lock()
		j.state, j.acknowledged = "succeeded", true
		j.cursor++
		snapshot := j.snapshot()
		c.mu.Unlock()
		writeJSON(w, http.StatusOK, snapshot)
	case len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost:
		c.mu.Lock()
		j.cancelCalls++
		if !j.state.Terminal() {
			if !j.released {
				j.released = true
				close(j.release)
			}
			j.state, j.code = "cancelled", "center_job_cancelled"
			j.cursor++
			j.finishedAt = time.Now().UTC()
		}
		snapshot := j.snapshot()
		c.mu.Unlock()
		writeJSON(w, http.StatusOK, snapshot)
	case len(parts) == 3 && parts[1] == "results" && r.Method == http.MethodGet:
		c.mu.Lock()
		state, response, body := j.state, j.response, j.body
		c.mu.Unlock()
		if state != "succeeded" {
			http.Error(w, "unavailable", http.StatusConflict)
			return
		}
		result := integration.RuntimeResult{Component: body.Component, Items: response.Items, Stream: response.Stream, Rewrite: response.Rewrite}
		if body.Score != nil || body.Vision != nil {
			result.Events = response.Events
			if result.Events == nil {
				result.Events = []*integration.RuntimeRawEvent{}
			}
		}
		writeJSON(w, http.StatusOK, result)
	default:
		http.NotFound(w, r)
	}
}

// events 只发一条连接。批处理/评分发一个终态帧;流式逐条发 commit 再发终态帧。
func (c *Center) events(w http.ResponseWriter, r *http.Request, j *job) {
	cursor, _ := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	emit := func(state integration.RuntimeState, code string, commit *integration.RuntimeStreamCommit) bool {
		cursor++
		event := integration.RuntimeEvent{Sequence: cursor, At: time.Now().UTC(), State: state, Code: code, Commit: commit}
		raw, err := json.Marshal(event)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "id: %d\nevent: runtime\ndata: %s\n\n", cursor, raw); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		c.mu.Lock()
		j.cursor = cursor
		drop := c.dropFirstEventStream && !c.droppedEventStream
		if drop {
			c.droppedEventStream = true
		}
		c.mu.Unlock()
		return !drop && r.Context().Err() == nil
	}
	c.mu.Lock()
	response := j.response
	c.mu.Unlock()
	if response.Hold {
		c.mu.Lock()
		j.state = "running"
		c.mu.Unlock()
		if cursor == 0 && !emit("running", "", nil) {
			return
		}
		select {
		case <-j.release:
		case <-r.Context().Done():
			return
		}
		c.mu.Lock()
		state, code := j.state, j.code
		c.mu.Unlock()
		emit(state, code, nil)
		return
	}
	// Non-stream jobs normally emit only a terminal frame. In drop-first mode,
	// precede it with a running frame so the test exercises an actual reconnect
	// instead of accepting the first terminal snapshot without another stream.
	if len(response.Commits) == 0 && cursor == 0 && c.dropFirstEventStream {
		if !emit("running", "", nil) {
			return
		}
	}
	for i := range response.Commits {
		if uint64(i) < cursor {
			continue
		}
		if !emit("running", "", &response.Commits[i]) {
			return
		}
	}
	state, code := integration.RuntimeState("succeeded"), ""
	if response.Code != "" {
		state, code = "failed", response.Code
	}
	c.mu.Lock()
	j.state, j.code, j.finishedAt = state, code, time.Now().UTC()
	c.mu.Unlock()
	emit(state, code, nil)
}
