package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/internal/generationapi"
	"fengshen-slicer/internal/v3"
	"fengshen-slicer/internal/v3engine"
)

const (
	generationURLEnv      = "FENGSHEN_GENERATION_URL"
	generationInsecureEnv = "FENGSHEN_GENERATION_ALLOW_INSECURE"
)

func newGenerationClient() (*generationapi.Client, error) {
	endpoint := strings.TrimSpace(os.Getenv(generationURLEnv))
	client, err := generationapi.NewClient(endpoint)
	if err != nil {
		return nil, err
	}
	parsed, parseErr := url.Parse(endpoint)
	if parseErr == nil && os.Getenv(generationInsecureEnv) == "1" {
		host := parsed.Hostname()
		client.AllowInsecure = host == "127.0.0.1" || host == "localhost" || host == "::1"
	}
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
