package userapp

// ffmpeg 就绪状态机:启动后后台静默推进,不阻塞 UI 启动。
// 流水线: 1) 检查程序内置 exe 对 → 2) 检查系统 PATH(Exist 内部回退)
// → 3) 后台静默下载安装到 bin\,装好再连接(Exist 重检命中内置)。
// 每次状态迁移: 落 SQLite kv 记忆(键 ffmpeg_state) + 广播 SSE「ffmpeg」事件。
// 就绪时唤醒排队任务(startNextQueued)。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/engine"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// ffmpeg 状态机阶段(/api/ffmpeg/status 的 phase 字段)。
const (
	ffChecking    = "checking"    // 正在检查内置/系统
	ffDownloading = "downloading" // 后台静默下载安装中
	ffReady       = "ready"       // 已连接(内置/系统 PATH/静默安装命中内置)
	ffFailed      = "failed"      // 全部途径失败
)

// ffTryStart 原子抢占流水线启动权:检查/安装进行中返回 false,否则置 checking 返回 true。
// 防止 recheck 与 download 并发双跑(同时下载同一 zip 会互踩)。
func (s *server) ffTryStart() bool {
	s.ffMu.Lock()
	defer s.ffMu.Unlock()
	if s.ffPhase == ffChecking || s.ffPhase == ffDownloading {
		return false
	}
	s.ffPhase = ffChecking
	s.ffErr = ""
	s.ffPct = 0
	return true
}

// ffSet 迁移状态机:更新内存态 → 落 kv 记忆 → 广播 SSE。
// errStr 仅 failed 时携带;非 downloading 阶段重置进度。
func (s *server) ffSet(phase, errStr string) {
	s.ffMu.Lock()
	s.ffPhase = phase
	s.ffErr = errStr
	s.ffOpenCL = false
	s.ffOpenCLChecked = false
	switch phase {
	case ffReady:
		s.ffPct = 1
	case ffDownloading:
		// 保留调用方已推进的百分比
	default:
		s.ffPct = 0
	}
	s.ffMu.Unlock()

	if s.taskMode {
		rec := map[string]any{"phase": phase, "at": time.Now().Format(time.RFC3339)}
		if phase == ffReady {
			ff, fp, src := s.runner.Snapshot()
			rec["source"] = src
			rec["ffmpeg"] = ff
			rec["ffprobe"] = fp
		}
		if errStr != "" {
			rec["error"] = errStr
		}
		if b, err := json.Marshal(rec); err == nil {
			if err := s.taskDB.SetKV("ffmpeg_state", string(b)); err != nil {
				fmt.Println("ffmpeg 状态记忆落库失败:", err)
			}
		}
	}
	s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
}

// ffReadyNow 置就绪并唤醒排队任务(ffmpeg 就绪前入队的任务此刻自动开跑)。
// 就绪后随即判定编码模式(GPU/CPU,见 resolveEncodeMode),判定完再唤醒,
// 让首批任务直接按记录的模式走,不必各自再赔一次探测。
func (s *server) ffReadyNow() {
	s.ffSet(ffReady, "")
	// OpenCL 一次性探测(once 缓存,与 hw 上报共用同一次真跑):结果记忆在
	// ffOpenCL 供状态栏轮询,不能放在 /api/ffmpeg/status 快照路径上
	ocl := s.openclAvailable()
	s.ffSetOpenCL(ocl)
	if ocl {
		s.hub.publish(engine.Event{Type: engine.EvLog, Msg: "OpenCL 探测: 可用(GPU 色彩流水线可开)"})
	} else {
		s.hub.publish(engine.Event{Type: engine.EvLog, Msg: "OpenCL 探测: 不可用(GPU 色彩流水线将回退 CPU)"})
	}
	s.resolveEncodeMode()
	s.startNextQueued()
}

func (s *server) ffSetOpenCL(available bool) {
	s.ffMu.Lock()
	s.ffOpenCL = available
	s.ffOpenCLChecked = true
	s.ffMu.Unlock()
	s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
}

// resolveEncodeMode 编码模式判定(启动检查的一部分,--version 自检通过后调用):
// 配置的编码器是硬编时,用一次简单图像编码试跑(lavfi 探针)判定本机 GPU 可用性,
// 结果记录进 Runner(codecCap 缓存)与 kv 记忆;后续转码统一按此模式,
// 模式内真跑失败再由 RunEncode 切换(见 internal/ffmpeg/fallback.go)。
// 源编码器本就是软编时直接记录 CPU 模式,不跑探针。
// 判定完成补发一次 EvFfmpeg:ffSet(ready) 的广播发生在判定前,UI 拿到的是
// 未判定快照,不补广播状态条的模式徽章会一直空着(实测时序坑)。
func (s *server) resolveEncodeMode() {
	cfg, err := s.loadConfig()
	if err != nil || cfg == nil {
		return
	}
	defer s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
	codec, preset := cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset
	// 用户版本地配置不含秘方核心域(DecodeLocal 末尾 ZeroizeCore),编码器由服务端在
	// 任务期下发。此处 codec 恒空,既不能据此判定模式,也不能把空模式写进 kv 记忆。
	if strings.TrimSpace(codec) == "" {
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: "编码模式判定: 待任务参数下发后判定(本地配置不含编码器)"})
		return
	}
	if !ffmpeg.IsHardwareCodec(codec) {
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: fmt.Sprintf("编码模式判定: CPU 软编(%s)", codec)})
		s.rememberEncodeMode(codec)
		return
	}
	actual, _, fellBack := s.runner.ResolveEncode(context.Background(), codec, preset)
	switch {
	case !fellBack:
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: fmt.Sprintf("编码模式判定: GPU 硬编(%s)", actual)})
	case actual == ffmpeg.MFCodec:
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: fmt.Sprintf("编码模式判定: 兼容 GPU 硬编(%s)——原硬编 %s 探测不可用", actual, codec)})
	default:
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: fmt.Sprintf("编码模式判定: CPU 软编(%s)——所有硬编探测不可用", actual)})
	}
	s.rememberEncodeMode(codec)
}

// rememberEncodeMode 把已判定的编码模式合入 kv 记忆(客服排查可见上次模式)。
func (s *server) rememberEncodeMode(codec string) {
	if !s.taskMode {
		return
	}
	v, err := s.taskDB.GetKV("ffmpeg_state")
	if err != nil || v == "" {
		return
	}
	var m map[string]any
	if json.Unmarshal([]byte(v), &m) != nil {
		return
	}
	m["encode_mode"] = s.runner.EncodeMode(codec)
	m["encode_codec"] = s.runner.ActualCodec(codec)
	m["encode_requested_codec"] = codec
	if b, err := json.Marshal(m); err == nil {
		if err := s.taskDB.SetKV("ffmpeg_state", string(b)); err != nil {
			fmt.Println("编码模式记忆落库失败:", err)
		}
	}
}

func (s *server) encodeModeChanged(codec string) {
	s.rememberEncodeMode(codec)
	s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
}

// ffPipeline 完整就绪流水线(启动自检与手动重试共用):
// 内置/系统检查 →(失败)后台静默安装 → 连接安装的 exe。
// build 仅下载阶段使用(自动流水线固定 0=默认构建)。
func (s *server) ffPipeline(build int) {
	s.ffSet(ffChecking, "")
	// 1)+2):内置对 → 系统 PATH(Exist 内部依次尝试)
	if err := s.runner.Exist(); err == nil {
		s.ffReadyNow()
		return
	}
	// 3):后台静默安装,装好再连接(解压到 bin\ 后 Exist 命中内置对)
	s.ffSet(ffDownloading, "")
	s.hub.publish(engine.Event{Type: engine.EvLog,
		Msg: "未检测到可用的 ffmpeg/ffprobe,开始后台静默安装…"})
	lastPct := -1.0
	err := s.ffInstall(context.Background(), build, func(pct float64) {
		s.ffMu.Lock()
		s.ffPct = pct
		s.ffMu.Unlock()
		// 下载回调每 chunk 一次,节流到每 1% 推一次状态事件
		if pct-lastPct >= 0.01 || pct >= 1 {
			lastPct = pct
			s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
		}
	})
	if err != nil {
		s.ffSet(ffFailed, err.Error())
		s.hub.publish(engine.Event{Type: engine.EvLog,
			Msg: "ffmpeg 静默安装失败: " + err.Error()})
		return
	}
	s.hub.publish(engine.Event{Type: engine.EvLog, Msg: "ffmpeg 静默安装完成,自检通过"})
	s.ffReadyNow()
}

// ffPipelineV3 keeps the existing readiness/download shell and V2's startup
// OpenCL probe, but never reads V2 config, probes encoder policy, or schedules a V2 queue.
func (s *server) ffPipelineV3(build int) {
	s.ffSet(ffChecking, "")
	if err := s.runner.Exist(); err == nil {
		s.ffReadyV3()
		return
	}
	s.ffSet(ffDownloading, "")
	s.hub.publish(engine.Event{Type: engine.EvLog, Msg: "V3 SlicePlan renderer: 正在准备 ffmpeg/ffprobe"})
	lastPct := -1.0
	err := s.ffInstallV3(context.Background(), build, func(pct float64) {
		s.ffMu.Lock()
		s.ffPct = pct
		s.ffMu.Unlock()
		if pct-lastPct >= 0.01 || pct >= 1 {
			lastPct = pct
			s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
		}
	})
	if err != nil {
		s.ffSet(ffFailed, err.Error())
		return
	}
	s.ffReadyV3()
}

func (s *server) ffReadyV3() {
	s.ffSet(ffReady, "")
	s.ffSetOpenCL(s.openclAvailable())
}

func (s *server) ffInstallV3(ctx context.Context, build int, cb func(float64)) error {
	if build < 0 || build >= len(config.FFmpegBuilds) {
		build = 0
	}
	selected := config.FFmpegBuilds[build]
	if err := os.MkdirAll(s.binDir, 0o755); err != nil {
		return err
	}
	temporary := filepath.Join(s.binDir, "ffmpeg-download.zip")
	defer os.Remove(temporary)
	downloader := &ffmpeg.Downloader{}
	if err := downloader.Download(ctx, selected.URL, temporary, cb); err != nil {
		return err
	}
	if err := ffmpeg.ExtractFFmpeg(temporary, s.binDir); err != nil {
		return err
	}
	return s.runner.Exist()
}

// ffInstall 下载指定构建并解压到 bin 目录,随后重连(Exist)。
// 界面配置的自定义下载地址/代理优先于内置构建;cb 报下载进度 0~1。
func (s *server) ffInstall(ctx context.Context, build int, cb func(float64)) error {
	if build < 0 || build >= len(config.FFmpegBuilds) {
		build = 0
	}
	b := config.FFmpegBuilds[build]
	proxy := ""
	if cfg, err := s.loadConfig(); err == nil && cfg != nil {
		proxy = cfg.Env.Proxy
		if cfg.Env.FFmpegURL != "" {
			b.URL = cfg.Env.FFmpegURL // 自定义下载地址优先于内置构建
		}
	}
	os.MkdirAll(s.binDir, 0o755)
	tmpZip := filepath.Join(s.binDir, "ffmpeg-download.zip")
	defer os.Remove(tmpZip)
	dl := &ffmpeg.Downloader{Proxy: proxy}
	if err := dl.Download(ctx, b.URL, tmpZip, cb); err != nil {
		return err
	}
	if err := ffmpeg.ExtractFFmpeg(tmpZip, s.binDir); err != nil {
		return err
	}
	return s.runner.Exist()
}

// ffSnapshot 状态机快照:/api/ffmpeg/status 响应主体。
// ready 兼容字段保持旧前端可用;last 为 sqlite 里的上次连接记忆。
func (s *server) ffSnapshot() map[string]any {
	s.ffMu.Lock()
	phase, errStr, pct, opencl, openclChecked := s.ffPhase, s.ffErr, s.ffPct, s.ffOpenCL, s.ffOpenCLChecked
	s.ffMu.Unlock()

	resp := map[string]any{"phase": phase, "ready": phase == ffReady, "pct": pct, "opencl": opencl, "opencl_checked": openclChecked}
	usage := s.runner.ResourceUsage()
	resp["cpu_usage"] = usage.CPU
	resp["gpu_usage"] = usage.GPU
	resp["mem_usage"] = usage.Memory
	resp["process_count"] = usage.Processes
	if phase == ffReady {
		ff, fp, src := s.runner.Snapshot()
		resp["bin"] = s.binDir
		resp["source"] = src
		resp["ffmpeg"] = ff
		resp["ffprobe"] = fp
		// V2 编码模式只属于传统模式；AI模式状态不读取 config.json。
		if !s.aiActive() {
			if cfg, err := s.loadConfig(); err == nil && cfg != nil {
				resp["encode_mode"] = s.runner.EncodeMode(cfg.Encoding.Encoder.Codec)
				resp["encode_codec"] = s.runner.ActualCodec(cfg.Encoding.Encoder.Codec)
				resp["encode_requested_codec"] = cfg.Encoding.Encoder.Codec
			}
		}
	}
	if errStr != "" {
		resp["error"] = errStr
	}
	if s.taskMode {
		if v, err := s.taskDB.GetKV("ffmpeg_state"); err == nil && v != "" {
			var m map[string]any
			if json.Unmarshal([]byte(v), &m) == nil {
				resp["last"] = m
				if codec, _ := resp["encode_requested_codec"].(string); codec == "" {
					for _, key := range []string{"encode_mode", "encode_codec", "encode_requested_codec"} {
						if value, ok := m[key]; ok {
							resp[key] = value
						}
					}
				}
			}
		}
	}
	return resp
}

// handleFFStatus GET /api/ffmpeg/status — 读状态机快照(秒回,不同步跑自检)。
func (s *server) handleFFStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ffSnapshot())
}

// handleFFRecheck POST /api/ffmpeg/recheck — 手动重试:重跑完整流水线。
// 检查/安装进行中时 409;ready 也可重跑(用户换了 exe 想重连)。
func (s *server) handleFFRecheck(w http.ResponseWriter, r *http.Request) {
	if !s.ffTryStart() {
		writeErr(w, http.StatusConflict, "ffmpeg 检查/安装进行中,请稍候")
		return
	}
	if s.aiActive() {
		go s.ffPipelineV3(0)
	} else {
		go s.ffPipeline(0)
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "rechecking"})
}

// handleFFDownload POST /api/ffmpeg/download {build} — 手动下载指定构建。
// 与自动流水线共用安装逻辑,同样驱动状态机(下载中重复请求 409)。
func (s *server) handleFFDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Build int `json:"build"`
	}
	json.NewDecoder(r.Body).Decode(&req)
	if req.Build < 0 || req.Build >= len(config.FFmpegBuilds) {
		req.Build = 0
	}
	if s.aiActive() {
		s.mu.Lock()
		running := len(s.v3Runs) > 0
		s.mu.Unlock()
		if running {
			writeErr(w, http.StatusConflict, "V3 任务运行中，暂不能替换 renderer 工具")
			return
		}
		if !s.ffTryStart() {
			writeErr(w, http.StatusConflict, "ffmpeg 检查/安装进行中，请稍候")
			return
		}
		go s.ffPipelineV3(req.Build)
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "downloading", "name": config.FFmpegBuilds[req.Build].Name})
		return
	}

	s.mu.Lock()
	running := len(s.runs) > 0
	s.mu.Unlock()
	if running {
		writeErr(w, http.StatusConflict, "任务运行中,暂不能下载")
		return
	}

	if !s.ffTryStart() {
		writeErr(w, http.StatusConflict, "ffmpeg 检查/安装进行中,请稍候")
		return
	}

	b := config.FFmpegBuilds[req.Build]
	go func() {
		s.ffSet(ffDownloading, "")
		s.hub.publish(engine.Event{Type: engine.EvStage, Msg: "下载 ffmpeg " + b.Name})
		lastPct := -1.0
		err := s.ffInstall(context.Background(), req.Build, func(pct float64) {
			s.ffMu.Lock()
			s.ffPct = pct
			s.ffMu.Unlock()
			if pct-lastPct >= 0.01 || pct >= 1 {
				lastPct = pct
				s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
				s.hub.publish(engine.Event{Type: engine.EvStageProgress, Pct: pct})
			}
		})
		if err != nil {
			s.ffSet(ffFailed, err.Error())
			s.hub.publish(engine.Event{Type: engine.EvError, Msg: "ffmpeg 下载失败: " + err.Error()})
			return
		}
		s.hub.publish(engine.Event{Type: engine.EvAllDone, Msg: "ffmpeg 下载完成,自检通过"})
		s.ffReadyNow()
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "downloading", "name": b.Name})
}
