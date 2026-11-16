package adminapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	IDModelCenter     = "modelcenter"
	IDModelComponents = "modelcomponents"
	IDModelWeights    = "modelweights"
	IDSession         = "session"
)

// Snapshot is a path/secret-free adapter contract. The integration adapter must
// validate schema, instance/build, credentials and the 256 KiB transport limit.
// No callback may start, scan, execute components, hash weights or read secrets.
type Snapshot struct {
	Schema                               int
	InstanceID, Build                    string
	Installed, Accessible                bool
	Identity, Health                     string // only confirmed / healthy are positive evidence
	ProcessState                         string // running / not_running / unknown; never inferred by probing processes
	ObservedAt                           time.Time
	InventoryID, InventoryInstanceID     string
	FinishedAt                           time.Time
	RegistryRevision, InventoryRevision  uint64
	Complete, Stale, ComponentStale      bool
	Components                           []ComponentSummary
	Models                               []ModelSummary
}

// All positive facts must be independently evidenced, not inferred from a venv,
// manifest declaration or an unbound startup report. Unknown values stay false.
type ComponentSummary struct {
	ID                                                                                            string
	Manifest, Platform, Files, Integrity, Startup, BuildBound, ProtocolDeclared, ProtocolVerified bool
	Stale                                                                                         bool
}

type ModelSummary struct {
	ID                                                              string
	Discovered, NonEmpty, CompositionComplete, DependenciesComplete bool
}

type centerRequest struct {
	once     sync.Once
	snapshot Snapshot
	err      error
}

type Edition string

const (
	EditionAdmin    Edition = "admin"
	ModeTraditional         = "traditional"
	ModeAI                  = "ai"
	StatusPass              = "pass"
	StatusDegraded          = "degraded"
)

type Result struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}
type Env struct {
	Mode        string
	Edition     Edition
	ModelCenter func(context.Context) (Snapshot, error)
	Session     func() (bool, string) // 只读会话快照;nil 明确 degraded
}

func (s *server) modelCenterDepsEnv() Env {
	return Env{Edition: EditionAdmin, ModelCenter: s.readModelCenterDependencies, Session: s.sessionSnapshot}
}

// sessionSnapshot 授权中心探针输入:当前管理会话在场即 pass,否则 degraded(admin 无 fail)。
func (s *server) sessionSnapshot() (bool, string) {
	s.mu.Lock()
	cur := s.current
	s.mu.Unlock()
	if cur == nil || cur.remoteToken() == "" {
		return false, "无有效管理会话；请在管理端登录"
	}
	return true, "管理会话有效"
}

func sessionResult(read func() (bool, string)) Result {
	if read == nil {
		return Result{ID: IDSession, Status: StatusDegraded, Detail: "会话检查未接线"}
	}
	valid, detail := read()
	if !valid {
		return Result{ID: IDSession, Status: StatusDegraded, Detail: detail}
	}
	return Result{ID: IDSession, Status: StatusPass, Detail: detail}
}

func serveModelCenterDeps(w http.ResponseWriter, r *http.Request, env Env) {
	var body struct {
		Mode string `json:"mode"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		writeError(w, 400, "BAD_REQUEST", "请求解析失败")
		return
	}
	env.Mode = strings.ToLower(strings.TrimSpace(body.Mode))
	if env.Mode != ModeTraditional && env.Mode != ModeAI {
		writeError(w, 400, "BAD_REQUEST", "mode 须为 traditional 或 ai")
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "STREAM_UNAVAILABLE", "streaming is unavailable")
		return
	}
	ctx := r.Context()
	if ctx.Err() != nil {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	f.Flush()
	out := make(chan Result, 5)
	req := &centerRequest{}
	var wg sync.WaitGroup
	for _, id := range []string{"engine", IDModelCenter, IDModelComponents, IDModelWeights, IDSession} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			res := Result{ID: id, Status: StatusPass, Detail: "引擎可用"}
			switch id {
			case "engine":
			case IDSession:
				res = sessionResult(env.Session)
			default:
				req.once.Do(func() { req.snapshot, req.err = readModelCenter(ctx, env.ModelCenter) })
				res = projectModelCenter(id, env.Mode, env.Edition, req.snapshot, req.err, time.Now(), false, false)
			}
			if ctx.Err() != nil {
				return
			}
			select {
			case out <- res:
			case <-ctx.Done():
			}
		}(id)
	}
	go func() { wg.Wait(); close(out) }()
	for {
		select {
		case <-ctx.Done():
			return
		case res, open := <-out:
			if ctx.Err() != nil {
				return
			}
			if !open {
				_, _ = fmt.Fprint(w, "event: done\ndata: {}\n\n")
				f.Flush()
				return
			}
			data, _ := json.Marshal(res)
			if _, err := fmt.Fprintf(w, "event: dep-result\ndata: %s\n\n", data); err != nil {
				return
			}
			f.Flush()
		}
	}
}

func readModelCenter(ctx context.Context, read func(context.Context) (Snapshot, error)) (Snapshot, error) {
	if read == nil {
		return Snapshot{}, errors.New("center_callback_missing")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	type response struct {
		s   Snapshot
		err error
	}
	ch := make(chan response, 1)
	go func() {
		result := response{}
		defer func() {
			if recover() != nil {
				result = response{err: errors.New("center_callback_failed")}
			}
			ch <- result
		}()
		result.s, result.err = read(ctx)
	}()
	select {
	case <-ctx.Done():
		return Snapshot{}, ctx.Err()
	case got := <-ch:
		if ctx.Err() != nil {
			return Snapshot{}, ctx.Err()
		}
		return got.s, got.err
	}
}

// pickComponent 同 id 多构建登记时取交付证据最齐全的一条;重复不再整体判降级。
func pickComponent(list []ComponentSummary, want string) (*ComponentSummary, bool) {
	full := func(c ComponentSummary) bool { return c.Manifest && c.Platform && c.Files && !c.Stale }
	var found *ComponentSummary
	duplicated := false
	for i := range list {
		if list[i].ID != want {
			continue
		}
		if found != nil {
			duplicated = true
		}
		if found == nil || (full(list[i]) && !full(*found)) {
			found = &list[i]
		}
	}
	return found, duplicated
}

// centerAutoStartNote 按版如实陈述中心拉起语义:user/dev 引擎启动期经 centerproc
// 自动拉起按端中心;admin 只连接外部中心,不自动拉起。
func centerAutoStartNote(edition Edition) string {
	if edition == EditionAdmin {
		return "；连接外部中心，不自动拉起"
	}
	return "；引擎启动期自动拉起按端中心"
}

// centerReadFailureDetail 按稳定诊断码分流中心不可达原因(projection 以
// "code: message: cause" 包装)。二进制缺席与进程未运行是两类根因,不得笼统报「未安装」。
func centerReadFailureDetail(err error, edition Edition) string {
	switch {
	case err.Error() == "center_callback_missing":
		return "中心只读检查未接线（未知/未检查）"
	case errors.Is(err, context.Canceled):
		return "中心只读检查已取消（未检查）"
	case errors.Is(err, context.DeadlineExceeded):
		return "中心只读检查超时（3秒）"
	case strings.HasPrefix(err.Error(), "center_missing:"), strings.HasPrefix(err.Error(), "center_unbuilt:"):
		if edition == EditionAdmin {
			return "中心二进制未交付" + centerAutoStartNote(edition)
		}
		return "中心二进制未交付；启动期自动拉起失败"
	case strings.HasPrefix(err.Error(), "center_unavailable:"):
		if edition == EditionAdmin {
			return "中心未运行或不可达" + centerAutoStartNote(edition)
		}
		return "中心未运行或不可达；启动期已尝试自动拉起"
	}
	return "中心只读快照不可访问（未知/未检查）" + centerAutoStartNote(edition)
}

func projectModelCenter(id, mode string, edition Edition, s Snapshot, err error, now time.Time, timbreSeparation, timbreConvert bool) Result {
	degraded := func(detail string) Result { return Result{ID: id, Status: StatusDegraded, Detail: detail} }
	if err != nil {
		return degraded(centerReadFailureDetail(err, edition))
	}
	if id != IDModelCenter && id != IDModelComponents && id != IDModelWeights {
		return degraded("未知投影，未检查")
	}
	if edition != EditionAdmin {
		return degraded("发行版未知，适用项未检查")
	}
	if s.Schema != 1 || len(s.Components) > 64 || len(s.Models) > 256 {
		return degraded("中心快照版本或数量不符，未检查")
	}
	if !s.Installed {
		return degraded("中心未安装或二进制未交付（离线判定）" + centerAutoStartNote(edition))
	}
	if id == IDModelCenter {
		if !s.Accessible {
			if s.ProcessState == "not_running" {
				return degraded("中心已安装但未运行" + centerAutoStartNote(edition))
			}
			return degraded("中心已安装但不可访问，运行状态未确认" + centerAutoStartNote(edition))
		}
		if s.Identity == "mismatch" {
			return degraded("中心实例身份不符，不连接未知实例")
		}
		// The external center is addressed by configuration and publishes no
		// instance identity, so a confirmed loopback client is the whole check.
		if s.Identity != "confirmed" {
			return degraded("中心启动身份未确认")
		}
		if s.Health != "healthy" {
			return degraded("中心健康未确认（可能处于只读错误态）")
		}
		if s.ObservedAt.IsZero() || s.ObservedAt.After(now) || now.Sub(s.ObservedAt) > 5*time.Minute {
			return degraded("中心健康快照过期或未知")
		}
		return Result{ID: id, Status: StatusPass, Detail: "管理工具可访问；不代表模型推理可用"}
	}
	if mode != ModeTraditional && mode != ModeAI && edition != EditionAdmin {
		return degraded("模式未知，适用项未检查")
	}
	if s.ComponentStale || s.ObservedAt.IsZero() || s.ObservedAt.After(now) || now.Sub(s.ObservedAt) > 5*time.Minute {
		return degraded("组件元数据或快照已变化/过期，证据未确认")
	}
	// Offline integration may provide bounded component metadata, but never weights.
	if s.Accessible && (s.Identity != "confirmed" || s.Health != "healthy") {
		return degraded("中心身份或健康未确认，证据未知")
	}
	if id == IDModelComponents {
		ids := []string{"demucs-runner", "seedvc-runner", "whisper-batch", "whisper-stream", "llama-runtime"}
		note := "音色组件为可选扩展（启用后必需，失败即中止）；Whisper/VAD 为高光可选项；LLM（llama-runtime/local-text）为高光评分必需；VLM 视觉复核保留未启用"
		if mode == ModeAI {
			ids = []string{"haar-consumer"}
			note = "Haar 数据由 Go 消费；其他本地组件非当前模式，不要求安装；不替代人脸服务探针"
		}
		if edition == EditionAdmin {
			ids = []string{"model-center", "whisper-batch", "whisper-stream", "demucs-runner", "seedvc-runner", "haar-consumer", "llama-runtime"}
			note = "管理版只读交付盘点，无本地推理必需项"
		}
		ok := true
		details := []string{}
		for _, want := range ids {
			found, duplicated := pickComponent(s.Components, want)
			// 中心音色属可选扩展(从未随附离线构建锁);缺席/待构建不阻断盘点。
			// strict 语义:启用音色后为任务必需,任一环节失败即中止,不回落 DSP/原声。
			optional := want == "demucs-runner" || want == "seedvc-runner"
			state := "可选未安装/待构建或未检查"
			if found != nil {
				c := *found
				if c.Manifest && c.Platform && c.Files && !c.Stale {
					state = "交付证据齐全"
					unverified := []string{}
					if !c.Integrity {
						unverified = append(unverified, "摘要未验证")
					}
					if !c.Startup || !c.BuildBound {
						unverified = append(unverified, "入口测试未验证")
					}
					if want == "whisper-stream" && !c.ProtocolVerified {
						if c.ProtocolDeclared {
							unverified = append(unverified, "流式协议已声明未实测")
						} else {
							unverified = append(unverified, "流式协议未声明")
						}
					}
					if len(unverified) > 0 {
						state += "(" + strings.Join(unverified, "、") + "，不阻断)"
					}
					if duplicated {
						state += "(证据重复，取交付齐全记录)"
					}
				} else if optional && !c.Manifest {
					state = "待构建(可选扩展；启用音色后必需，strict 不回落)"
				} else {
					reasons := []string{}
					if !c.Manifest {
						reasons = append(reasons, "待构建/声明未确认")
					}
					if !c.Platform {
						reasons = append(reasons, "平台未确认")
					}
					if !c.Files {
						reasons = append(reasons, "文件未齐全")
					}
					if c.Stale {
						reasons = append(reasons, "证据过期")
					}
					state = strings.Join(reasons, "、")
					ok = false
				}
			} else if optional {
				state = "可选扩展未安装；启用音色分离/变声后为必需，缺席将中止任务（不回落 DSP/原声）"
			} else {
				ok = false
			}
			if optional && !strings.HasPrefix(state, "交付证据齐全") {
				if (want == "demucs-runner" && timbreSeparation) || (want == "seedvc-runner" && timbreConvert) {
					state += "(当前配置已启用音色，本项为任务必需)"
				}
			}
			details = append(details, want+": "+state)
		}
		detail := strings.Join(details, "；") + "；" + note + "；inference=not_tested"
		if !ok {
			return degraded(detail)
		}
		return Result{ID: id, Status: StatusPass, Detail: "交付组件检查通过；" + detail}
	}
	if !s.Accessible || s.InventoryID == "" {
		return degraded("无本次中心盘点：not_checked；权重未知，不自动扫描")
	}
	// 盘点是持久状态:登记变化/重启/不完整才失效;静止环境不以时间窗口判过期。
	if s.InventoryInstanceID != s.InstanceID || !s.Complete || s.Stale || s.RegistryRevision != s.InventoryRevision || s.FinishedAt.IsZero() || s.FinishedAt.After(now) {
		return degraded("上次盘点不完整或已失效（重启/登记变化/盘点缺失），权重未确认")
	}
	ids := []string{"demucs", "demucs-ft", "seed-vc", "seed-whisper", "campplus", "bigvgan", "whisper-asr", "whisper-vad", "local-text"}
	note := "音色权重为可选扩展（启用分离/变声后必需；Demucs FT 四组成；Seed-VC 需 Whisper Small/CAMPPlus/BigVGAN）；Whisper/VAD 高光可选；local-text 为高光评分必需；VLM 视觉复核保留未启用；Haar 非当前模式"
	if mode == ModeAI {
		ids = []string{"haar-frontal", "haar-profile"}
		note = "Haar 数据由 Go 消费，不替代远端/本地生成服务的人脸健康信号；其他本地模型非当前模式，不要求安装；LLM/VLM 本版不启用"
	}
	if edition == EditionAdmin {
		ids = []string{"demucs", "demucs-ft", "seed-vc", "seed-whisper", "campplus", "bigvgan", "whisper-asr", "whisper-vad", "haar-frontal", "haar-profile", "local-text", "local-vision"}
		note = "管理版仅只读盘点，无本地模型必需项；HTTP 模型权重未登记时未知，不探测模型服务"
	}
	ok := true
	details := []string{}
	for _, want := range ids {
		var found *ModelSummary
		for i := range s.Models {
			if s.Models[i].ID == want {
				if found != nil {
					return degraded("模型证据重复，未确认")
				}
				found = &s.Models[i]
			}
		}
		state := "可选未安装/未知或未检查"
		if found != nil && found.Discovered && found.NonEmpty && found.CompositionComplete && found.DependenciesComplete {
			state = "非空组成已发现"
		} else {
			ok = false
			if found != nil {
				reasons := []string{}
				if !found.Discovered {
					reasons = append(reasons, "未发现/身份未知")
				}
				if !found.NonEmpty {
					reasons = append(reasons, "非空文件未确认")
				}
				if !found.CompositionComplete {
					reasons = append(reasons, "组成不完整或未检查")
				}
				if !found.DependenciesComplete {
					reasons = append(reasons, "配套依赖不完整或未检查")
				}
				state = strings.Join(reasons, "、")
			}
		}
		details = append(details, want+": "+state)
	}
	detail := "上次盘点 " + s.FinishedAt.UTC().Format(time.RFC3339Nano) + "；" + strings.Join(details, "；") + "；" + note + "；不保证兼容、可信或推理可用"
	if !ok {
		return degraded(detail)
	}
	return Result{ID: id, Status: StatusPass, Detail: "文件组成已发现；" + detail}
}
