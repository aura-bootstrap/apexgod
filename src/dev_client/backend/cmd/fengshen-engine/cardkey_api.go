package main

import (
	"errors"
	"net/http"
	"strings"

	"fengshen-slicer/internal/cardkey"
)

func hashMask(hash string) string {
	value := strings.ToUpper(strings.TrimSpace(hash))
	if len(value) > 16 {
		value = value[:16]
	}
	var grouped strings.Builder
	for index := 0; index < len(value); index++ {
		if index > 0 && index%4 == 0 {
			grouped.WriteByte('-')
		}
		grouped.WriteByte(value[index])
	}
	return grouped.String()
}

func cardkeyActiveJSON(key *cardkey.KeyFile) map[string]any {
	machine := key.DeviceID
	if machine == "" {
		machine = key.MachineHash
	}
	return map[string]any{
		"status": "active", "activated": true, "card_key": "****",
		"activated_at": key.ActivatedAt, "expires_at": key.ExpiresAt,
		"param_version": key.ParamVersion, "machine_hash": hashMask(machine),
	}
}

func cardkeyStatusJSON(guard *cardkey.Guard) map[string]any {
	key, err := guard.Status()
	if err == nil && key != nil {
		return cardkeyActiveJSON(key)
	}
	if errors.Is(err, cardkey.ErrNotActivated) {
		return map[string]any{"status": "inactive", "activated": false}
	}
	code := "LOCAL_AUTH_ERROR"
	if errors.Is(err, cardkey.ErrCredentialInvalid) {
		code = "CREDENTIAL_INVALID"
	}
	return map[string]any{
		"status": "error", "activated": false, "code": code, "message": cardkey.Hint(err),
	}
}

func (s *server) handleCardkeyStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, cardkeyStatusJSON(s.guard))
}

func (s *server) handleCardkeyActivate(w http.ResponseWriter, r *http.Request) {
	var request struct {
		CardKey string `json:"card_key"`
	}
	if err := decodeBody(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	key := strings.ToUpper(strings.TrimSpace(request.CardKey))
	if key == "" {
		writeErr(w, http.StatusUnprocessableEntity, "请输入授权码")
		return
	}
	activated, err := s.guard.Activate(r.Context(), key)
	if err != nil {
		writeErr(w, http.StatusConflict, cardkey.Hint(err))
		return
	}
	writeJSON(w, http.StatusOK, cardkeyActiveJSON(activated))
}

func (s *server) handleCardkeyReconcile(w http.ResponseWriter, r *http.Request) {
	key, err := s.guard.Reconcile(r.Context())
	if err == nil && key != nil {
		writeJSON(w, http.StatusOK, cardkeyActiveJSON(key))
		return
	}
	if errors.Is(err, cardkey.ErrNotActivated) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "inactive", "activated": false})
		return
	}
	if key != nil {
		result := cardkeyActiveJSON(key)
		result["notice"] = cardkey.Hint(err)
		writeJSON(w, http.StatusOK, result)
		return
	}
	writeJSON(w, http.StatusOK, cardkeyStatusJSON(s.guard))
}

func (s *server) handleCardkeyDeactivate(w http.ResponseWriter, r *http.Request) {
	if err := s.guard.Clear(); err != nil && !errors.Is(err, cardkey.ErrNotActivated) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cardkeyStatusJSON(s.guard))
}
