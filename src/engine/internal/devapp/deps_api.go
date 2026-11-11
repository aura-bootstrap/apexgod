package devapp

// Phase 3 依赖检查端点:POST /api/deps/check {"mode":"traditional"|"ai"} ——
// 对该模式清单里的每项依赖各起一个 goroutine 单趟并发真跑探针,结果随完成逐项以
// SSE(event: dep-result,载荷 {id,status,detail})增量回传,全部完成后发终止
// event: done。路由挂在 unifiedRoutes(不包 traditionalOnly):两模式都可达;
// 鉴权走 routes() 的本地令牌统一门禁(X-Fengshen-Token / Bearer),与其他端点同约定。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"fengshen-slicer/engine/internal/dev/build"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/deps"
	"fengshen-slicer/engine/internal/dev/ffmpeg"
	"fengshen-slicer/engine/internal/dev/v3"
)

// developmentKeyEnv 与 newServer 的开发凭证环境覆盖同名(main.go 内为字面量)。
const developmentKeyEnv = "FENGSHEN_DEVELOPMENT_KEY"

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

// depsEdition dev/user 版判定:引擎没有专门的版本旗标,按「远端 cardkey/生成配置在不在」判 ——
// 用户版必须配置了远端生成服务(FENGSHEN_GENERATION_URL → v3.API 在线)且未注入开发版凭证
// (build.DevelopmentKey / FENGSHEN_DEVELOPMENT_KEY 仅开发版发布构建注入,见 internal/build);
// 其余一律按开发版,AI 清单以本地能力项替换远端往返项(spec 需求 5「开发版全本地」/3.13)。
func (s *server) depsEdition() deps.Edition {
	devKey := strings.TrimSpace(build.DevelopmentKey) != "" ||
		strings.TrimSpace(os.Getenv(developmentKeyEnv)) != ""
	remoteGeneration := strings.TrimSpace(os.Getenv(generationURLEnv)) != "" &&
		s.v3 != nil && s.v3.API != nil
	if remoteGeneration && !devKey {
		return deps.EditionUser
	}
	return deps.EditionDev
}

// depsEnv 生产接线:全部取真实子系统句柄(共享 Runner,与出片链同一实例)。
// 开发版传统模式由 localAuthReady 提供本地授权判据,不注册远端 cardkey 探针。
func (s *server) depsEnv(edition deps.Edition) deps.Env {
	env := deps.Env{
		ModelCenter: s.readModelCenterDependencies,
		Edition:     edition,
		ExeDir:      s.exeDir,
		VoiceDir:    assetDirOr(s.voicesDir, s.exeDir, "voices"),
		FontsDir:    assetDirOr(s.fontsDir, s.exeDir, "fonts"),
		Runner:      s.depsRunner(),
		Local: deps.LocalChecks{
			Auth:        s.localAuthReady,
			Generation:  s.localGenerationReady,
			ModelConfig: s.localModelConfigReady,
			FaceDetect:  s.localFaceDetectReady,
		},
	}
	if cfg, err := config.Load(s.cfgPath); err == nil && cfg != nil {
		env.FontPath = cfg.Env.Font
	}
	if edition == deps.EditionUser && s.v3 != nil {
		env.GenAPI = s.v3.API
	}
	return env
}

// depsRunner 返回共享 ffmpeg Runner;尚未成对自检时先按 V3 工具链解析钉住路径,
// 让 OpenCL/音色样本探针拿到真实 ffmpeg/ffprobe(与 startToolChecks 同接线)。
func (s *server) depsRunner() *ffmpeg.Runner {
	if _, _, source := s.runner.Snapshot(); source == "" {
		if status := v3.InspectToolchain(s.exeDir, s.injected); status.Ready {
			s.runner.FFmpeg = status.FFmpegPath
			s.runner.FFprobe = status.FFprobePath
		}
	}
	return s.runner
}

// localGenerationReady 开发版生成栈本地就绪:V3 引擎/存储/开发模板仓库构造齐全,不做远端往返。
func (s *server) localGenerationReady(_ context.Context) error {
	if s.v3 == nil {
		return errors.New("V3 引擎未构造")
	}
	if s.v3Store == nil {
		return errors.New("V3 存储未就绪")
	}
	if s.repository == nil {
		return errors.New("开发模板仓库未就绪")
	}
	return nil
}

// localModelConfigReady 模型/Provider 配置本地就绪:直读数据根 generation-config.json
// (Load 内含 Validate→ToV3Config 投影校验),并要求已配置本地生成端点(provider.endpoint)。
// 端点为空即报未就绪,不回退远端(spec 需求 5「开发版全本地」)。
func (s *server) localModelConfigReady(_ context.Context) error {
	config, err := cardkey.LoadLocalGenerationConfig(s.dataRoot)
	if err != nil {
		return fmt.Errorf("本地模型/Provider 配置非法: %w", err)
	}
	if strings.TrimSpace(config.Provider.Endpoint) == "" {
		return errors.New("本地生成端点未配置(provider.endpoint 为空),不回退远端")
	}
	if _, err := newGenerationClient(config.Provider.Endpoint); err != nil {
		return err
	}
	return nil
}

// localFaceDetectReady 开发版正脸检测本地信号:s.v3.API 指向本地生成端点(devlocal),
// Health 往返即本地探测;必须取得 opencv_haar 就绪信号,不得以生成栈就绪替代。
func (s *server) localFaceDetectReady(ctx context.Context) error {
	if s.v3 == nil || s.v3.API == nil {
		return errors.New("本地生成服务未配置或未连接,无法取得 opencv_haar 正脸检测信号")
	}
	health, err := s.v3.API.Health(ctx)
	if err != nil {
		return fmt.Errorf("正脸检测健康信号往返失败: %w", err)
	}
	if !health.FaceDetection.Ready || health.FaceDetection.Engine != "opencv_haar" {
		return fmt.Errorf("正脸检测未就绪(ready=%v engine=%q)",
			health.FaceDetection.Ready, health.FaceDetection.Engine)
	}
	return nil
}
