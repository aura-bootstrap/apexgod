package main

import "net/http"

// handleTools reports local tool discovery only. V3 has no download, install,
// recheck pipeline or network-backed ffmpeg state machine.
func (s *server) handleTools(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.toolStatus)
}
