package main

// /api/cardkey 本地授权端点:Flutter 壳激活对话框与 LicenseCard 经此驱动。
// 授权码/机器码出参一律脱敏(授权码前4后4、机器码前8),param_key 永不出此面。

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

// hashMask 机器码脱敏:前4…后4(源头已大写,不再重复转)。
func hashMask(h string) string {
	if len(h) > 8 {
		return h[:4] + "…" + h[len(h)-4:]
	}
	return h
}

// cardkeyStatusJSON Guard 状态(未激活 activated=false,不带任何敏感字段)。
func cardkeyStatusJSON(g *cardkey.Guard) map[string]any {
	out := map[string]any{"activated": false}
	kf, err := g.Status()
	if err != nil || kf == nil {
		return out
	}
	out["activated"] = true
	out["card_key"] = cardKeyMask(kf.CardKey)
	out["machine_hash"] = hashMask(kf.MachineHash)
	out["activated_at"] = kf.ActivatedAt
	out["expires_at"] = kf.ExpiresAt
	out["param_version"] = kf.ParamVersion
	return out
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
	if _, err := s.guard.Activate(r.Context(), key); err != nil {
		writeErr(w, http.StatusConflict, cardkey.Hint(err))
		return
	}
	writeJSON(w, http.StatusOK, cardkeyStatusJSON(s.guard))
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
