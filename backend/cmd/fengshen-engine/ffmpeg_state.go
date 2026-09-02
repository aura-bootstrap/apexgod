package main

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
	"time"

	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/engine"
	"fengshen-slicer/internal/ffmpeg"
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
func (s *server) ffReadyNow() {
	s.ffSet(ffReady, "")
	s.startNextQueued()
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
	phase, errStr, pct := s.ffPhase, s.ffErr, s.ffPct
	s.ffMu.Unlock()

	resp := map[string]any{"phase": phase, "ready": phase == ffReady, "pct": pct}
	if phase == ffReady {
		ff, fp, src := s.runner.Snapshot()
		resp["bin"] = s.binDir
		resp["source"] = src
		resp["ffmpeg"] = ff
		resp["ffprobe"] = fp
	}
	if errStr != "" {
		resp["error"] = errStr
	}
	if s.taskMode {
		if v, err := s.taskDB.GetKV("ffmpeg_state"); err == nil && v != "" {
			var m map[string]any
			if json.Unmarshal([]byte(v), &m) == nil {
				resp["last"] = m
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
	go s.ffPipeline(0)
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

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		writeErr(w, http.StatusConflict, "任务运行中,暂不能下载")
		return
	}
	s.mu.Unlock()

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
