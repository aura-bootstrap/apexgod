package devapp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/generationapi"
	"fengshen-slicer/engine/internal/dev/v3"
	"fengshen-slicer/engine/internal/dev/v3engine"
)

const generationURLEnv = "FENGSHEN_GENERATION_URL"

// resolveGenerationEndpoint 解析本地生成服务端点,优先级:数据根 generation-config.json 的
// provider.endpoint(开发者就地配置的本地生成服务/devlocal)> FENGSHEN_GENERATION_URL(沙盒注入)> 空。
// 端点在启动时一次性解析,不做运行期热切换:v3engine.Engine.API 被多 goroutine 无锁读取
// (delivery/engine 多处),换端点会数据竞争;生成参数经 LocalV3Guard 每次 FetchV3 重读即时生效,
// 端点改向则需重启引擎(spec 需求 5「开发版全本地」/ T4.10)。
func (s *server) resolveGenerationEndpoint() string {
	if config, err := cardkey.LoadLocalGenerationConfig(s.dataRoot); err == nil {
		if endpoint := strings.TrimSpace(config.Provider.Endpoint); endpoint != "" {
			return endpoint
		}
	}
	return strings.TrimSpace(os.Getenv(generationURLEnv))
}

// newGenerationClient 构造全本地客户端:基地址、签名上传/下载及重定向均只允许回环地址。
func newGenerationClient(endpoint string) (*generationapi.Client, error) {
	client, err := generationapi.NewClient(endpoint)
	if err != nil {
		return nil, fmt.Errorf("本地生成端点无效: %w", err)
	}
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return nil, fmt.Errorf("本地生成端点无效: %w", err)
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("本地生成端点必须指向本机回环地址(127.0.0.1、localhost 或 ::1),不允许连接远端")
	}
	client.AllowInsecure = true
	client.RequireLoopback()
	return client, nil
}

func (s *server) handleGenerationStatus(w http.ResponseWriter, r *http.Request) {
	connected := false
	available := false
	if s.v3 != nil && s.v3.API != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		health, err := s.v3.API.Health(ctx)
		cancel()
		if err == nil {
			connected = true
			available = health.FaceDetection.Ready && health.FaceDetection.Engine == "opencv_haar"
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{
		"connected": connected, "face_detection_available": available,
	})
}

type localVideoConverter struct {
	exeDir   string
	injected v3.Toolchain
}

func (c *localVideoConverter) Convert(ctx context.Context, sourcePath, partPath, outputResolution string) error {
	heights := map[string]int{"720P": 720, "1080P": 1080, "2K": 1440, "4K": 2160}
	height, ok := heights[outputResolution]
	if !ok {
		return errors.New("local output resolution is unsupported")
	}
	tools, err := v3.ResolveToolchain(c.exeDir, c.injected)
	if err != nil {
		return err
	}
	logFile, err := os.OpenFile(partPath+".ffmpeg.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	scale := fmt.Sprintf(`scale=if(gt(iw\,ih)\,-2\,%d):if(gt(iw\,ih)\,%d\,-2)`, height, height)
	command := exec.CommandContext(ctx, tools.FFmpegPath,
		"-y", "-i", sourcePath, "-map", "0:v:0", "-map", "0:a:0?", "-vf", scale,
		"-c:v", "libx264", "-preset", "medium", "-crf", "18", "-pix_fmt", "yuv420p",
		"-c:a", "copy", "-movflags", "+faststart", "-f", "mp4", partPath,
	)
	command.Stdout = logFile
	command.Stderr = logFile
	if err := command.Run(); err != nil {
		return fmt.Errorf("local ffmpeg conversion failed: %w", err)
	}
	return nil
}

func (s *server) requireV3Store() error {
	if s.v3 == nil || s.v3Store == nil {
		return errors.New("V3 任务引擎不可用")
	}
	return nil
}

func (s *server) requireV3() error {
	if err := s.requireV3Store(); err != nil {
		return err
	}
	return s.v3Err
}

func (s *server) startV3Job(localID string) error {
	if err := s.requireV3(); err != nil {
		return err
	}
	job, err := s.v3Store.Get(context.Background(), localID)
	if err != nil {
		return err
	}
	if !job.RunRequested {
		return errors.New("V3 任务尚未请求运行")
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return errors.New("V3 引擎正在关闭")
	}
	if _, exists := s.v3Runs[localID]; exists {
		s.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.v3Runs[localID] = cancel
	s.v3WG.Add(1)
	s.mu.Unlock()
	go s.runV3Job(ctx, localID)
	return nil
}

func (s *server) finishV3Job(localID string) {
	s.mu.Lock()
	delete(s.v3Runs, localID)
	closing := s.closing
	s.mu.Unlock()
	if closing {
		return
	}
	job, err := s.v3Store.Get(context.Background(), localID)
	if err == nil && job.RunRequested && job.DownloadRequested && job.RemoteStatus == contracts.JobSucceeded && job.Status.Active() {
		_ = s.startV3Job(localID)
	}
}

func (s *server) runV3Job(ctx context.Context, localID string) {
	defer s.v3WG.Done()
	defer s.finishV3Job(localID)
	backoff := time.Second
	for {
		err := s.v3.Run(ctx, localID)
		if ctx.Err() != nil {
			return
		}
		job, getErr := s.v3Store.Get(context.Background(), localID)
		if getErr != nil || !job.Status.Active() && !job.CreateUnknown {
			return
		}
		if err == nil {
			return
		}
		s.hub.publishV3(v3engine.Event{Type: "job", JobID: localID, Job: job})
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (s *server) startV3Recovery() {
	if s.requireV3() != nil {
		return
	}
	jobs, err := s.v3Store.RecoveryJobs(context.Background())
	if err != nil {
		s.hub.publishV3(v3engine.Event{Type: "error", Error: &contracts.JobError{Code: string(contracts.CodeInternal), Message: "V3 恢复任务读取失败"}})
		return
	}
	for _, job := range jobs {
		_ = s.startV3Job(job.ID)
	}
}
