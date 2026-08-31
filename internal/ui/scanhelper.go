package ui

import (
	"fengshen-slicer/internal/config"
	"fengshen-slicer/internal/scan"
)

// scanEpisodes 扫描剧集（返回集号列表）。
func scanEpisodes(cfg *config.Config) ([]int, error) {
	eps, err := scan.Episodes(cfg.SrcDir, cfg.EpisodeRegex)
	if err != nil {
		return nil, err
	}
	nums := make([]int, len(eps))
	for i, e := range eps {
		nums[i] = e.Num
	}
	return nums, nil
}
