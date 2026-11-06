package transcript

import (
	"path/filepath"
	"strings"

	"fengshen-slicer/generation_server/highlight/domain"
	"fengshen-slicer/generation_server/highlight/subtitle"
)

func LoadSidecar(episode domain.Episode) (domain.Transcript, bool) {
	base := strings.TrimSuffix(episode.VideoPath, filepath.Ext(episode.VideoPath))
	for _, extension := range []string{".srt", ".vtt"} {
		path := base + extension
		result, err := subtitle.Parse(path, "sidecar:"+path)
		if err == nil && usable(result) {
			return result, true
		}
	}
	return domain.Transcript{}, false
}
