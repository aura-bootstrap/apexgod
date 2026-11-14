//go:build windows

package ffmpeg

import "fengshen-slicer/engine/internal/shared/sysusage"

// ResourceUsage 为整机平均值;采样实现见 shared/sysusage(三端状态栏共用)。
type ResourceUsage = sysusage.Usage

func (r *Runner) ResourceUsage() ResourceUsage {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	if r.usage == nil {
		r.usage = sysusage.New()
	}
	return r.usage.Sample()
}