package deps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"fengshen-slicer/engine/assetclient"
	"fengshen-slicer/engine/internal/shared/subtitlefont"
	"fengshen-slicer/engine/internal/shared/subtitlerender"
	"fengshen-slicer/engine/internal/user/ffmpeg"
)

// libassProbe 与字幕烧录共用 EnsureLibASS 判据，拒绝退回 drawtext 或系统字体。
// 先固定 Runner 已通过成对自检的路径，再读取滤镜能力，避免与并发 ffmpeg 探针争用可写字段。
func libassProbe(runner *ffmpeg.Runner) Probe {
	return func(ctx context.Context) Result {
		if runner == nil {
			return Result{Status: StatusFail, Detail: "ffmpeg 运行器未接线，无法检查 libass"}
		}
		if err := runner.Exist(); err != nil {
			return Result{Status: StatusFail, Detail: "ffmpeg 不可用，无法检查 libass: " + err.Error()}
		}
		path, _, source := runner.Snapshot()
		return libassRunnerProbe(&ffmpeg.Runner{FFmpeg: path}, source)(ctx)
	}
}

// libassRunnerProbe 是可注入完整 FFmpegRunner 的测试缝；生产只由 libassProbe 调用。
func libassRunnerProbe(runner subtitlerender.FFmpegRunner, source string) Probe {
	return func(ctx context.Context) Result {
		if runner == nil {
			return Result{Status: StatusFail, Detail: "ffmpeg 运行器未接线，无法检查 libass"}
		}
		workDir, err := os.MkdirTemp("", "fengshen-deps-libass-")
		if err != nil {
			return Result{Status: StatusFail, Detail: "创建 libass 检查目录失败: " + err.Error()}
		}
		defer os.RemoveAll(workDir)
		if err := subtitlerender.EnsureLibASS(ctx, runner, workDir); err != nil {
			return Result{Status: StatusFail, Detail: err.Error()}
		}
		if source == "" {
			source = "当前 ffmpeg"
		}
		return Result{Status: StatusPass, Detail: fmt.Sprintf("FFmpeg ass 视频滤镜可用，字幕烧录使用 libass(%s)", source)}
	}
}

// subtitleFontsProbe 验证安装后字体清单、稳定 ID、摘要/大小、OpenType 解析及简繁字形。
// 字幕是传统模式的必备能力，因此缺失或损坏必须 fail，不能由通用 fonts 探针的系统字体回落掩盖。
func subtitleFontsProbe(assets assetclient.Assets, manifestErr error) Probe {
	return func(_ context.Context) Result {
		if manifestErr != nil {
			return Result{Status: StatusFail, Detail: "运行时资源清单不可用，无法定位字幕字体: " + manifestErr.Error()}
		}
		if assets.FontsDir == "" {
			return Result{Status: StatusFail, Detail: "运行时资源清单未提供字幕字体目录"}
		}
		manifestPath := filepath.Join(assets.FontsDir, "manifest.json")
		fontID := subtitlefont.DefaultStyle().FontID
		asset, err := subtitlefont.Resolve(manifestPath, assets.FontsDir, fontID)
		if err != nil {
			return Result{Status: StatusFail, Detail: "默认字幕字体校验失败: " + err.Error()}
		}
		if err := subtitlefont.RequireGlyphs(asset, []string{"简体字幕测试", "繁體字幕測試", "ABC 123"}); err != nil {
			return Result{Status: StatusFail, Detail: err.Error()}
		}
		return Result{Status: StatusPass, Detail: fmt.Sprintf("字幕字体清单与简繁字形通过(%s, sha256=%s)", asset.ID, asset.SHA256)}
	}
}
