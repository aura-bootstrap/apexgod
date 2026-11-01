package core

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

const developmentV3AuthorizationTTL = 5 * time.Minute

// DevelopmentV3Proof binds the installation, replay fields and raw task_info to
// the independent development credential. It never shares the card/device proof.
func DevelopmentV3Proof(key []byte, installationID string, ts int64, nonce string, taskInfo json.RawMessage) string {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "development-v3\x00%s\x00%d\x00%s\x00", installationID, ts, nonce)
	_, _ = mac.Write(taskInfo)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// DevelopmentV3ParamKey derives a per-installation key for the encrypted V3 config.
func DevelopmentV3ParamKey(key []byte, installationID string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("fengshen-slicer:development:param:v3\x00" + installationID))
	return mac.Sum(nil)
}

func (s *Server) authorizeDevelopmentV3(ctx context.Context, env Envelope, sourceIP string) (string, int64, error) {
	if len(s.DevelopmentKey) != 32 {
		return "", 0, cerr(CodeServerBusy, "开发生成服务未配置")
	}
	if env.Auth.CardKey != "" || env.Auth.MachineHash != "" {
		return "", 0, cerr(CodeBadRequest, "开发信封不得携带用户卡密或机器码")
	}
	installationID, err := NormalizeMachineHash(env.Auth.DevelopmentID)
	if err != nil {
		return "", 0, cerr(CodeBadRequest, "开发安装标识非法")
	}
	env.Auth.DevelopmentID = installationID
	if err := s.CheckTS(env.Auth); err != nil {
		return "", 0, err
	}
	if resp, limited := s.envelopeRateLimit(ctx, "development-v3-preauth", "", sourceIP); limited {
		return "", 0, &codedError{code: resp.Code, msg: resp.Message}
	}
	expected := DevelopmentV3Proof(s.DevelopmentKey, installationID, env.Auth.TS, env.Auth.Nonce, env.TaskInfo)
	if !hmac.Equal([]byte(expected), []byte(env.Auth.DevelopmentSignature)) {
		return "", 0, cerr(CodeUnauthorized, "开发凭证校验失败")
	}
	if resp, limited := s.envelopeRateLimit(ctx, env.Action, installationID, sourceIP); limited {
		return "", 0, &codedError{code: resp.Code, msg: resp.Message}
	}
	if err := s.CheckNonce(ctx, env.Auth); err != nil {
		return "", 0, err
	}
	return installationID, s.Now().Add(developmentV3AuthorizationTTL).Unix(), nil
}

func (s *Server) handleDevelopmentV3(ctx context.Context, env Envelope, sourceIP string) Resp {
	resolved, err := s.verifyAndResolveConfigForClient(ctx, env, sourceIP, "")
	if err != nil {
		return toRespForTrack(err, ConfigTrackV3)
	}
	if resolved.Unchanged {
		return Resp{
			OK: true, ParamVersion: resolved.ParamVersion,
			ConfigTrack: resolved.Track, ContractVersion: resolved.ContractVersion,
			ExpiresAt: resolved.ExpiresAt,
		}
	}
	paramKey := DevelopmentV3ParamKey(s.DevelopmentKey, resolved.DevelopmentID)
	defer ZeroizeBytes(paramKey)
	aad, err := ParamAADForTrack(resolved.Track, resolved.DevelopmentID, env.Auth.Nonce, resolved.ParamVersion)
	if err != nil {
		return toResp(err)
	}
	pack, err := PackParams(paramKey, resolved.ClientParams, aad)
	if err != nil {
		return errResp(CodeServerBusy, "服务端错误,请稍后重试")
	}
	return Resp{
		OK: true, ParamPack: pack, ParamVersion: resolved.ParamVersion,
		ConfigTrack: resolved.Track, ContractVersion: resolved.ContractVersion,
		ExpiresAt: resolved.ExpiresAt,
	}
}
