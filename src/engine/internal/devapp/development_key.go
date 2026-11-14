package devapp

import (
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/engine/internal/shared/build"
)

const developmentKeyEnv = "FENGSHEN_DEVELOPMENT_KEY"

// loadDevelopmentKey resolves the dev entitlement without embedding it in the
// shared binary: environment override, then development.key at the config root,
// then the install-dir fallback (installer drop point), then the legacy
// build-time value (empty in unified builds).
func loadDevelopmentKey(configRoot, exeDir string) string {
	if override := strings.TrimSpace(os.Getenv(developmentKeyEnv)); override != "" {
		return override
	}
	for _, root := range []string{configRoot, exeDir} {
		if raw, err := os.ReadFile(filepath.Join(root, "development.key")); err == nil {
			if key := strings.TrimSpace(string(raw)); key != "" {
				return key
			}
		}
	}
	return strings.TrimSpace(build.DevelopmentKey)
}