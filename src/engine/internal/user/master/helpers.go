package master

import (
	"context"
	"encoding/json"

	"fengshen-slicer/engine/internal/user/ffmpeg"
)

func execOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return ffmpeg.HiddenCommand(ctx, name, args...).Output()
}

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
