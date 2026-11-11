//go:build !windows

package ffmpeg

// ResourceUsage 为整机平均值;非 Windows 暂无采样实现。
type ResourceUsage struct {
	CPU       float64
	GPU       float64
	Memory    float64
	Processes int
}

type resourceSampler struct{}

func (r *Runner) ResourceUsage() ResourceUsage { return ResourceUsage{} }
