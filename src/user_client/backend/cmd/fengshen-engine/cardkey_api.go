package main

// /api/cardkey 本地授权端点:Flutter 壳激活对话框与 LicenseCard 经此驱动。
// 授权码/机器码出参一律脱敏(授权码前4后4、机器码取前 16 位分组打码),param_key 永不出此面。

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"fengshen-slicer/internal/cardkey"
)

// cardKeyMask 授权码脱敏:ABCD-EFGH-JKLM-NPQR → ABCD-****-****-NPQR。
func cardKeyMask(k string) string {
	parts := strings.Split(k, "-")
	if len(parts) == 4 {
		return parts[0] + "-****-****-" + parts[3]
	}
	if len(k) > 8 {
		return k[:4] + "…" + k[len(k)-4:]
	}
	return "****"
}

// hashMask 机器码脱敏:取前 16 位按授权码同构形态打码 → XXXX-****-****-XXXX,
// 与 cardKeyMask 同构,首末段可与管理端卡页面的 16 位分组明文逐字对照。
// 短于 16 位无从支撑首末段,统一 ****(与服务端 core.MaskMachine 同则)。
func hashMask(h string) string {
	s := strings.ToUpper(strings.TrimSpace(h))
	if len(s) < 16 {
		return "****"
	}
	return s[:4] + "-****-****-" + s[12:16]
}

// cardkeyActiveJSON renders an already-loaded KeyFile without another Status call.
func cardkeyActiveJSON(kf *cardkey.KeyFile) map[string]any {
	out := map[string]any{
		"status":        "active",
		"activated":     true,
		"card_key":      cardKeyMask(kf.CardKey),
		"activated_at":  kf.ActivatedAt,
		"expires_at":    kf.ExpiresAt,
		"param_version": kf.ParamVersion,
	}
	machine := kf.DeviceID
	if machine == "" {
		machine = kf.MachineHash
	}
	out["machine_hash"] = hashMask(machine)
	return out
}

// cardkeyStatusJSON is local-only. Only an absent cardkey.json is inactive;
// malformed/DPAPI-unreadable data must be visible as an error, never a fake inactive state.
func cardkeyStatusJSON(g *cardkey.Guard) map[string]any {
	kf, err := g.Status()
	if err == nil && kf != nil {
		return cardkeyActiveJSON(kf)
	}
	if errors.Is(err, cardkey.ErrNotActivated) {
		return map[string]any{"status": "inactive", "activated": false}
	}
	code := "LOCAL_AUTH_ERROR"
	if errors.Is(err, cardkey.ErrCredentialInvalid) {
		code = "CREDENTIAL_INVALID"
	}
	return map[string]any{
		"status": "error", "activated": false,
		"code": code, "message": cardkey.Hint(err),
	}
}

func (s *server) handleCardkeyStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, cardkeyStatusJSON(s.guard))
}

// handleCardkeyActivate POST /api/cardkey/activate {card_key}
// 失败 409 + 中文自救提示(错误码映射在 cardkey.Hint)。
func (s *server) handleCardkeyActivate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CardKey string `json:"card_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求解析失败")
		return
	}
	key := strings.ToUpper(strings.TrimSpace(req.CardKey))
	if key == "" {
		writeErr(w, http.StatusUnprocessableEntity, "请输入授权码")
		return
	}
	kf, err := s.guard.Activate(r.Context(), key)
	if err != nil {
		writeErr(w, http.StatusConflict, cardkey.Hint(err))
		return
	}
	writeJSON(w, http.StatusOK, cardkeyActiveJSON(kf))
}

// handleCardkeyDeactivate POST /api/cardkey/deactivate — 清除本地激活(不换绑,
// 换绑须管理端 unbind;本地清除后该授权码仍绑本机,同机重激活幂等)。
func (s *server) handleCardkeyDeactivate(w http.ResponseWriter, r *http.Request) {
	if err := s.guard.Clear(); err != nil && !errors.Is(err, cardkey.ErrNotActivated) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cardkeyStatusJSON(s.guard))
}
