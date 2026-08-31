package master

import (
	"context"
	"encoding/json"
	"os/exec"
)

func execOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
