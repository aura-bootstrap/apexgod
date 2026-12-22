package compose

import (
	"path/filepath"

	"apexgod/engine/assetclient"
	"apexgod/engine/internal/channel"
	"apexgod/engine/internal/shared/dataroot"
	"apexgod/engine/internal/shared/subtitleproc"
	"apexgod/engine/internal/user/ffmpeg"
)

func NewSubtitleProcessor(r *ffmpeg.Runner, workDir string) (*subtitleproc.Processor, error) {
	configRoot, err := dataroot.ConfigRoot(channel.User)
	if err != nil {
		return nil, err
	}
	manifestPath, err := assetclient.DefaultManifestPath(configRoot)
	if err != nil {
		return nil, err
	}
	assets, err := assetclient.Load(manifestPath)
	if err != nil {
		return nil, err
	}
	revision, err := subtitleproc.FileSHA256(manifestPath)
	if err != nil {
		return nil, err
	}
	cache, err := subtitleproc.NewCache(filepath.Join(workDir, "subtitle-cache"))
	if err != nil {
		return nil, err
	}
	ffmpegPath, ffprobePath, _ := r.Snapshot()
	return &subtitleproc.Processor{
		Cache: cache, Cleaner: subtitleproc.CoreCleaner{FFmpeg: ffmpegPath, FFprobe: ffprobePath},
		FontSourceManifest: filepath.Join(assets.FontsDir, "manifest.json"),
		RuntimeManifest:    manifestPath, FontsDir: assets.FontsDir,
		ResourceRevision: revision, BurnRunner: r,
	}, nil
}
