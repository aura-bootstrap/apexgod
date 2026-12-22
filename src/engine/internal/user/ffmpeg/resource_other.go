//go:build !windows

package ffmpeg

import "apexgod-slicer/engine/internal/shared/sysusage"

// ResourceUsage 为整机平均值;非 Windows 暂无采样实现。
type ResourceUsage = sysusage.Usage

func (r *Runner) ResourceUsage() ResourceUsage { return ResourceUsage{} }