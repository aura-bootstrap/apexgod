package devapp

import (
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/internal/shared/build"
)

const developmentKeyEnv = "FENGSHEN_DEVELOPMENT_KEY"

// loadDevelopmentKey resolves the dev entitlement without embedding it in the
// shared binary: environment override, then development.key beside the engine,
// then the legacy build-time value (empty in unified builds).
func loadDevelopmentKey(exeDir string) string {
	if override := strings.TrimSpace(os.Getenv(developmentKeyEnv)); override != "" {
		return override
	}
	if raw, err := os.ReadFile(filepath.Join(exeDir, "development.key")); err == nil {
		if key := strings.TrimSpace(string(raw)); key != "" {
			return key
		}
	}
	return strings.TrimSpace(build.DevelopmentKey)
}