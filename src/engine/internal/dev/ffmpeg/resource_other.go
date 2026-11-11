//go:build !windows

package ffmpeg

type ResourceUsage struct {
	CPU       float64
	GPU       float64
	Memory    float64
	Processes int
}

type resourceSampler struct{}

func (r *Runner) ResourceUsage() ResourceUsage { return ResourceUsage{} }
