package core

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type Provider string

const (
	ProviderDeepSeek Provider = "deepseek"
	ProviderMiniMax  Provider = "minimax"
)

type ProviderSecretWriter interface {
	PutSecretValue(context.Context, *secretsmanager.PutSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.PutSecretValueOutput, error)
}

type ProviderSecretStatus struct {
	IsSet     bool   `json:"is_set"`
	MaskedKey string `json:"masked_key,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

type ProviderSecretStatuses struct {
	DeepSeek ProviderSecretStatus `json:"deepseek"`
	MiniMax  ProviderSecretStatus `json:"minimax"`
}

type providerSecretMetadata struct {
	Track           ConfigTrack `json:"track"`
	Provider        Provider    `json:"provider"`
	SecretARN       string      `json:"secret_arn"`
	SecretVersionID string      `json:"secret_version_id"`
	MaskedKey       string      `json:"masked_key"`
	UpdatedAt       int64       `json:"updated_at"`
}

func (m providerSecretMetadata) status() ProviderSecretStatus {
	return ProviderSecretStatus{IsSet: true, MaskedKey: m.MaskedKey, UpdatedAt: m.UpdatedAt}
}

func (s *Server) ConfigureProviderSecrets(writer ProviderSecretWriter, deepSeekARN, miniMaxARN string) {
	s.providerSecrets = writer
	s.providerSecretARNs = map[Provider]string{
		ProviderDeepSeek: deepSeekARN,
		ProviderMiniMax:  miniMaxARN,
	}
}

func validProvider(provider Provider) bool {
	return provider == ProviderDeepSeek || provider == ProviderMiniMax
}

func MaskProviderKey(key string) string {
	if len(key) < 4 || !utf8.ValidString(key) {
		return "***"
	}
	for i := 0; i < 4; i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "***"
		}
	}
	return key[:4] + "***"
}

func validateProviderKey(key string) error {
	if key == "" || len(key) > 4096 || !utf8.ValidString(key) {
		return cerr(CodeBadRequest, "Key 须为 1～4096 字节的有效 UTF-8 文本")
	}
	for _, r := range key {
		if r == 0 || r == '\r' || r == '\n' {
			return cerr(CodeBadRequest, "Key 不得包含 NUL 或换行")
		}
	}
	return nil
}

func (s *Server) SetProviderKey(ctx context.Context, track ConfigTrack, provider Provider, key, actor string) (ProviderSecretStatus, error) {
	if track != ConfigTrackV3 {
		return ProviderSecretStatus{}, cerr(CodeBadRequest, "Provider Key 仅支持 V3 配置轨道")
	}
	if !validProvider(provider) {
		return ProviderSecretStatus{}, cerr(CodeBadRequest, "provider 须为 deepseek 或 minimax")
	}
	if err := validateProviderKey(key); err != nil {
		return ProviderSecretStatus{}, err
	}
	if s.providerSecrets == nil || s.providerSecretARNs[provider] == "" {
		return ProviderSecretStatus{}, cerr(CodeServerBusy, "Provider 秘密存储尚未配置")
	}
	old, found, err := s.store.getProviderSecret(ctx, track, provider)
	if err != nil {
		return ProviderSecretStatus{}, err
	}
	arn := s.providerSecretARNs[provider]
	written, err := s.providerSecrets.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId:     aws.String(arn),
		SecretString: aws.String(key),
	})
	if err != nil {
		return ProviderSecretStatus{}, cerr(CodeServerBusy, "Provider Key 写入失败,请稍后重试")
	}
	if written == nil || written.VersionId == nil || *written.VersionId == "" {
		return ProviderSecretStatus{}, cerr(CodeServerBusy, "Provider 秘密存储未返回版本标识")
	}
	next := providerSecretMetadata{
		Track: track, Provider: provider, SecretARN: arn,
		SecretVersionID: aws.ToString(written.VersionId), MaskedKey: MaskProviderKey(key),
		UpdatedAt: s.Now().Unix(),
	}
	ok, err := s.store.casProviderSecret(ctx, old, next, !found)
	if err != nil {
		return ProviderSecretStatus{}, err
	}
	if !ok {
		return ProviderSecretStatus{}, cerr(CodeConflict, "Provider Key 状态被并发修改,请刷新后重试")
	}
	auditPK, err := paramsAuditKey(track)
	if err != nil {
		return ProviderSecretStatus{}, err
	}
	s.appendAuditLog(ctx, auditPK, auditEntry{
		Actor: actor, Action: "provider_key_update", CardKey: auditPK,
		Detail: "track=" + string(track) + " provider=" + string(provider),
	})
	return next.status(), nil
}

func (s *Server) ProviderSecretStatuses(ctx context.Context, track ConfigTrack) (ProviderSecretStatuses, error) {
	var out ProviderSecretStatuses
	if track != ConfigTrackV3 {
		return out, cerr(CodeBadRequest, "Provider Key 状态仅支持 V3 配置轨道")
	}
	for _, provider := range []Provider{ProviderDeepSeek, ProviderMiniMax} {
		metadata, found, err := s.store.getProviderSecret(ctx, track, provider)
		if err != nil {
			return out, err
		}
		if !found {
			continue
		}
		if metadata.SecretARN == "" || metadata.SecretVersionID == "" || metadata.MaskedKey == "" || metadata.UpdatedAt <= 0 {
			return out, errors.New("provider secret metadata is incomplete")
		}
		switch provider {
		case ProviderDeepSeek:
			out.DeepSeek = metadata.status()
		case ProviderMiniMax:
			out.MiniMax = metadata.status()
		}
	}
	return out, nil
}

func (s *Server) providerExecutionSecretARN(ctx context.Context, provider Provider) (string, error) {
	metadata, found, err := s.store.getProviderSecret(ctx, ConfigTrackV3, provider)
	if err != nil {
		return "", err
	}
	if !found || metadata.Track != ConfigTrackV3 || metadata.Provider != provider ||
		metadata.SecretARN == "" || len(metadata.SecretARN) > 2048 || strings.ContainsAny(metadata.SecretARN, " \t\r\n") ||
		metadata.SecretVersionID == "" || metadata.MaskedKey == "" || metadata.UpdatedAt <= 0 {
		return "", cerr(CodeProviderNotConfigured, "DeepSeek/MiniMax URL 与 Key 必须全部配置")
	}
	return metadata.SecretARN, nil
}
