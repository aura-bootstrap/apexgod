package userapp

// Phase 3 依赖检查端点:POST /api/deps/check {"mode":"traditional"|"ai"} ——
// 对该模式清单里的每项依赖各起一个 goroutine 单趟并发真跑探针,结果随完成逐项以
// SSE(event: dep-result,载荷 {id,status,detail})增量回传,全部完成后发终止
// event: done。路由挂在 unifiedRoutes(不包 traditionalOnly):两模式都可达;
// 鉴权走 routes() 的本地令牌统一门禁(X-Fengshen-Token / Bearer),与其他端点同约定。
//
// 用户版引擎恒为 EditionUser:cardkey/generation/facedetect 走真实远端往返(与出片链
// 同一 Guard/API 实例),不做开发版本地能力项替换(spec 需求 5「开发版全本地」仅限开发版)。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/deps"
)

func (s *server) handleDepsCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	mode := strings.TrimSpace(strings.ToLower(req.Mode))
	edition := s.depsEdition()
	ids, err := deps.ChecksFor(mode, edition)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "mode 须为 traditional 或 ai")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming is unavailable")
		return
	}
	registry := s.depsOverride
	if registry == nil {
		env := s.depsEnv(edition)
		env.Mode = mode
		registry = deps.NewProductionRegistry(env)
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	// 请求 ctx 即取消边界:客户端断开后停止回传,探针 goroutine 经 ctx 收敛。
	ctx := r.Context()
	results := registry.Run(ctx, ids)
	for {
		select {
		case <-ctx.Done():
			return
		case result, open := <-results:
			if ctx.Err() != nil {
				return
			}
			if !open {
				_, _ = fmt.Fprint(w, "event: done\ndata: {}\n\n")
				flusher.Flush()
				return
			}
			data, err := json.Marshal(result)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: dep-result\ndata: %s\n\n", data)
			flusher.Flush()
			if ctx.Err() != nil {
				return
			}
		}
	}
}

// depsEdition 用户版引擎恒为 EditionUser(远端 cardkey/生成服务真实往返)。
// 用户版不注入开发凭证、不做本地能力项替换,故不随环境翻转(与开发版引擎判定相反)。
func (s *server) depsEdition() deps.Edition { return deps.EditionUser }

// depsEnv 生产接线:全部取真实子系统句柄(共享 Runner/Guard/API,与出片链同一实例)。
// ffmpeg Runner 已由启动状态机(ffmpeg_state.go)钉住路径,无需再惰性解析工具链。
func (s *server) depsEnv(edition deps.Edition) deps.Env {
	env := deps.Env{
		ModelCenter: s.readModelCenterDependencies,
		Edition:     edition,
		ExeDir:      s.exeDir,
		FontsDir:    assetDirOr(s.fontsDir, s.exeDir, "fonts"),
		Runner:      s.runner,
		Guard:       s.guard,
		Assets:      s.assets,
		AssetsErr:   s.assetsErr,
	}
	if cfg, err := config.Load(s.cfgPath); err == nil && cfg != nil {
		env.FontPath = cfg.Env.Font
		env.TimbreSeparationRequired = cfg.Dedup.AudioTimbre.NeedsSeparation()
		env.TimbreConvertRequired = cfg.Dedup.AudioTimbre.Enabled && cfg.Dedup.AudioTimbre.VoiceConversion.Enabled
	}
	if s.v3 != nil {
		env.GenAPI = s.v3.API
	}
	return env
}
