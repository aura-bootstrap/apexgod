package devapp

// ffmpeg 就绪状态机:启动后后台检查,不阻塞 UI 启动。
// 流水线:检查程序内置 exe 对 → 检查系统 PATH(Exist 内部回退)。
// 开发版不联网安装;本地能力缺失直接进入 failed,由用户手动安装后重检。
// 每次状态迁移: 落 SQLite kv 记忆(键 ffmpeg_state) + 广播 SSE「ffmpeg」事件。
// 就绪时唤醒排队任务(startNextQueued)。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"fengshen-slicer/engine/internal/dev/engine"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
)

// ffmpeg 状态机阶段(/api/ffmpeg/status 的 phase 字段)。
const (
	ffChecking    = "checking"    // 正在检查内置/系统
	ffDownloading = "downloading" // 兼容旧状态快照;开发版不再进入联网下载
	ffReady       = "ready"       // 已连接(内置/系统 PATH)
	ffFailed      = "failed"      // 本地检查失败
)

// ffTryStart 原子抢占本地检查启动权:检查中或旧下载态返回 false,否则置 checking。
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
	// OpenCL 一次性探测:结果记忆在 ffOpenCL 供状态栏轮询(探测本身要真跑
	// 一次 program_opencl 管线,不能放在 /api/ffmpeg/status 快照路径上)
	ocl := s.runner.ProbeOpenCL(context.Background())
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
	cfg, err := s.composedConfig()
	if err != nil || cfg == nil {
		return
	}
	defer s.hub.publish(engine.Event{Type: engine.EvFfmpeg})
	codec, preset := cfg.Encoding.Encoder.Codec, cfg.Encoding.Encoder.Preset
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

// ffPipeline 完整就绪流水线(启动自检与手动重试共用):只检查内置与系统 PATH。
func (s *server) ffPipeline() {
	s.ffSet(ffChecking, "")
	if err := s.runner.Exist(); err == nil {
		s.ffReadyNow()
		return
	}
	const message = "未检测到可用的 ffmpeg/ffprobe。请手动安装 ffmpeg 8.x，并将 ffmpeg.exe 与 ffprobe.exe 加入系统 PATH，或放进本程序目录的 bin 文件夹后重新检查；开发版不会联网下载。"
	s.ffSet(ffFailed, message)
	s.hub.publish(engine.Event{Type: engine.EvLog, Msg: message})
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
		// 编码模式判定结果(启动检查时已记录;空串=判定未跑完)
		// 编码器属秘方域,只在本地参数库里,必须取合成视图而非本地投影。
		// V2 编码模式只属于传统模式;AI 模式状态不读取传统配置。
		if !s.aiActive() {
			if cfg, err := s.composedConfig(); err == nil && cfg != nil {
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

// handleFFRecheck POST /api/ffmpeg/recheck — 手动重试:重跑本地检查。
// 检查进行中时 409;ready 也可重跑(用户换了 exe 想重连)。
func (s *server) handleFFRecheck(w http.ResponseWriter, r *http.Request) {
	if !s.ffTryStart() {
		writeErr(w, http.StatusConflict, "ffmpeg 本地检查进行中,请稍候")
		return
	}
	go s.ffPipeline()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "rechecking"})
}
