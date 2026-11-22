package master

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/ffmpeg"
	"fengshen-slicer/engine/internal/user/scan"
)

func TestBuildAttributesVideoProbeFailureToEpisode(t *testing.T) {
	root := t.TempDir()
	runner := ffmpeg.NewRunner(filepath.Join(root, "missing-bin"))
	_, err := Build(context.Background(), runner,
		[]scan.Episode{{Num: 7, Path: filepath.Join(root, "E007.mp4"), Dur: 10}},
		map[string]float64{}, config.EncodingCfg{}, config.SpecCfg{}, root, nil, nil)
	var failure *scan.EpisodeFailure
	if !errors.As(err, &failure) || failure.Num != 7 || failure.Stage != "视频参数读取" {
		t.Fatalf("video probe failure was not attributed to its episode: %+v err=%v", failure, err)
	}
}
