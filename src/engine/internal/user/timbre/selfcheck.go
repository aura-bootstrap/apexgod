package timbre

// selfcheck.go Phase 3 依赖检查的薄包装:把出片链内部用的 sidecar 定位与音色库加载
// 暴露为可独立真跑的自检入口(供 internal/deps 探针调用),复用同一套目录契约与解析逻辑。

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// SidecarSelfCheck 真启动一次 sidecar venv python 解释器(--version),证明本地模型运行时就位。
// 只验解释器可启动,不跑分离/转换模型(那属出片链职责,成本过高)。exeDir 契约同 locateSidecar。
func SidecarSelfCheck(ctx context.Context, exeDir string) error {
	sc, err := locateSidecar(exeDir)
	if err != nil {
		return err
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := ffmpeg.HiddenCommand(tctx, sc.python, "--version").Run(); err != nil {
		if tctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("sidecar python 自检超时")
		}
		return fmt.Errorf("sidecar python 启动失败: %v", err)
	}
	return nil
}

// VoicesSelfCheck 加载音色库清单并用 ffprobe 真解码首个样本(证明库可用而非仅存在)。
// voiceDir 相对路径相对 exeDir 解析(同出片链 resolveVoiceDir)。返回被抽样音色 id。
func VoicesSelfCheck(ctx context.Context, r *ffmpeg.Runner, exeDir, voiceDir string) (string, error) {
	if voiceDir == "" {
		voiceDir = "voices"
	}
	lib, err := loadLibrary(resolveVoiceDir(exeDir, voiceDir))
	if err != nil {
		return "", err
	}
	v := lib.voices[0]
	sample := filepath.Join(lib.dir, v.File)
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dur, err := r.ProbeDuration(tctx, sample)
	if err != nil {
		return "", fmt.Errorf("音色样本 %s 解码失败: %v", v.ID, err)
	}
	if dur <= 0 {
		return "", fmt.Errorf("音色样本 %s 时长非法: %.3fs", v.ID, dur)
	}
	return v.ID, nil
}
