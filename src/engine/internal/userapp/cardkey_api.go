package userapp

// /api/cardkey 本地授权端点:Flutter 壳激活对话框与 LicenseCard 经此驱动。
// 授权码出参脱敏(前4后4);机器码出参为前 16 位分组明文(不打码),param_key 永不出此面。

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"fengshen-slicer/engine/internal/user/cardkey"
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

// hashMask 机器码展示值:取前 16 位按 XXXX-XXXX-XXXX-XXXX 分组明文,不打码,
// 与管理端 groupMachine16 同则、两端显示同一串便于报障核对。
// 仅作用于展示出口;协议与存储仍为全长 64 位。不足 16 位按实际长度分组。
func hashMask(h string) string {
	s := strings.ToUpper(strings.TrimSpace(h))
	if len(s) > 16 {
		s = s[:16]
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(s[i])
	}
	return b.String()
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
	// Activation may be the first online point of a fresh install. Initialization
	// still preserves any configuration the user has already edited.
	s.ensureConfigBootstrap(r.Context())
	writeJSON(w, http.StatusOK, cardkeyActiveJSON(kf))
}

// handleCardkeyReconcile POST /api/cardkey/reconcile — 与服务端对账一次绑定关系。
// status 是纯本地读,管理端解绑后读不出来;这里打一次 verify,仅在服务端明确
// 「已不绑本机」时自愈清凭据,出参与 status 同构,前端按同一套状态机渲染。
// 网络不可达/限频/服务端故障一律保留凭据并回原激活态——绝不把离线误判成未激活。
func (s *server) handleCardkeyReconcile(w http.ResponseWriter, r *http.Request) {
	kf, err := s.guard.Reconcile(r.Context())
	if err == nil && kf != nil {
		writeJSON(w, http.StatusOK, cardkeyActiveJSON(kf))
		return
	}
	if errors.Is(err, cardkey.ErrNotActivated) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "inactive", "activated": false})
		return
	}
	// 判不出绑定关系:凭据还在就照原样回已激活(附 notice 供日志/排障),
	// 否则退回本地状态读的三态表达。
	if kf != nil {
		out := cardkeyActiveJSON(kf)
		out["notice"] = cardkey.Hint(err)
		writeJSON(w, http.StatusOK, out)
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
