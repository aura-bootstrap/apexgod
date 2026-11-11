package api

import (
	"net/http"
	"os"
	"strings"

	"fengshen-slicer/generation_server/contracts"
)

// GenerationModeEnabled reports whether the retired V3 generation data plane is
// re-enabled. The Lambda entry defaults to disabled.
func GenerationModeEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("FENGSHEN_GENERATION_MODE")), "enabled")
}

// SetGenerationDisabled turns create/cancel/upload paths into the stable
// generation_mode_disabled response while health and legacy job reads stay usable.
func (s *Server) SetGenerationDisabled(disabled bool) { s.generationDisabled = disabled }

func (s *Server) writeGenerationDisabled(response http.ResponseWriter) {
	s.writeError(response, http.StatusGone, contracts.CodeGenerationDisabled, "generation mode is disabled")
}