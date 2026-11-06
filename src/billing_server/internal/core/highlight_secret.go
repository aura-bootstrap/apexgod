package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	redimo "github.com/aura-studio/redimo/v2"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

const HighlightSecretMask = "********"

type HighlightSecretStatus struct {
	IsSet     bool   `json:"is_set"`
	MaskedKey string `json:"masked_key,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

type HighlightSecretStatuses struct {
	Volcano  HighlightSecretStatus `json:"volcano"`
	DeepSeek HighlightSecretStatus `json:"deepseek"`
}

type highlightSecretPointer struct {
	Track     string            `json:"track"`
	Provider  HighlightProvider `json:"provider"`
	Revision  string            `json:"revision,omitempty"`
	UpdatedAt int64             `json:"updated_at"`
}

type highlightSecretRevision struct {
	Track           string            `json:"track"`
	Kind            string            `json:"kind"`
	Provider        HighlightProvider `json:"provider"`
	Revision        string            `json:"revision"`
	SecretARN       string            `json:"secret_arn"`
	SecretVersionID string            `json:"secret_version_id"`
	UpdatedAt       int64             `json:"updated_at"`
}

func validHighlightProvider(provider HighlightProvider) bool {
	return provider == HighlightProviderVolcano || provider == HighlightProviderDeepSeek
}

func (s *Server) ConfigureHighlightSecrets(writer ProviderSecretWriter, volcanoARN, deepSeekARN string) {
	s.highlightSecrets = writer
	s.highlightSecretARNs = map[HighlightProvider]string{
		HighlightProviderVolcano: volcanoARN, HighlightProviderDeepSeek: deepSeekARN,
	}
}

func (st *store) getHighlightSecretPointer(ctx context.Context, provider HighlightProvider) (*highlightSecretPointer, bool, error) {
	if !validHighlightProvider(provider) {
		return nil, false, cerr(CodeBadRequest, "高光 provider 须为 volcano 或 deepseek")
	}
	value, err := st.cli.WithContext(ctx).GET(keyHighlightSecretCurrent + string(provider))
	if err != nil {
		return nil, false, err
	}
	if value.Empty() {
		return nil, false, nil
	}
	var pointer highlightSecretPointer
	if err := json.Unmarshal([]byte(value.String()), &pointer); err != nil {
		return nil, false, err
	}
	if pointer.Track != HighlightTrackTraditional || pointer.Provider != provider || pointer.UpdatedAt <= 0 ||
		(pointer.Revision != "" && !highlightRevisionPattern.MatchString(pointer.Revision)) {
		return nil, false, errors.New("highlight secret pointer is invalid")
	}
	return &pointer, true, nil
}

func (st *store) casHighlightSecretPointer(ctx context.Context, old *highlightSecretPointer, next highlightSecretPointer, firstWrite bool) (bool, error) {
	key := keyHighlightSecretCurrent + string(next.Provider)
	newJSON := mustMarshal(next)
	if firstWrite {
		return st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, nil, false)
	}
	if old == nil {
		return false, errors.New("highlight secret CAS baseline is required")
	}
	return st.cli.WithContext(ctx).SETCAS(key, redimo.StringValue{S: newJSON}, redimo.StringValue{S: mustMarshal(*old)}, true)
}

func (st *store) createHighlightSecretRevision(ctx context.Context, next highlightSecretRevision) error {
	key := keyHighlightSecretRevision + string(next.Provider) + ":" + next.Revision
	encoded := mustMarshal(next)
	if _, err := st.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, next.UpdatedAt); err != nil {
		return err
	}
	created, err := st.cli.WithContext(ctx).SET(key, encoded, redimo.IfNotExists)
	if err != nil {
		return err
	}
	if created {
		return nil
	}
	return cerr(CodeConflict, "高光秘密修订已存在")
}

func (st *store) getHighlightSecretRevision(ctx context.Context, provider HighlightProvider, revision string) (*highlightSecretRevision, bool, error) {
	if !validHighlightProvider(provider) || !highlightRevisionPattern.MatchString(revision) {
		return nil, false, nil
	}
	value, err := st.cli.WithContext(ctx).GET(keyHighlightSecretRevision + string(provider) + ":" + revision)
	if err != nil {
		return nil, false, err
	}
	if value.Empty() {
		return nil, false, nil
	}
	var stored highlightSecretRevision
	if err := json.Unmarshal([]byte(value.String()), &stored); err != nil {
		return nil, false, err
	}
	if stored.Track != HighlightTrackTraditional || stored.Kind != "highlight" || stored.Provider != provider ||
		stored.Revision != revision || stored.SecretARN == "" || stored.SecretVersionID == "" || stored.UpdatedAt <= 0 {
		return nil, false, errors.New("highlight secret revision is invalid")
	}
	return &stored, true, nil
}

func highlightRevisionID(provider HighlightProvider, arn, versionID string) string {
	digest := sha256.Sum256([]byte("traditional-highlight-secret-v1\x00" + string(provider) + "\x00" + arn + "\x00" + versionID))
	return hex.EncodeToString(digest[:16])
}

func (s *Server) SetHighlightSecret(ctx context.Context, provider HighlightProvider, key, actor string) (HighlightSecretStatus, error) {
	if !validHighlightProvider(provider) {
		return HighlightSecretStatus{}, cerr(CodeBadRequest, "高光 provider 须为 volcano 或 deepseek")
	}
	if err := validateProviderKey(key); err != nil {
		return HighlightSecretStatus{}, err
	}
	if s.highlightSecrets == nil || s.highlightSecretARNs[provider] == "" {
		return HighlightSecretStatus{}, cerr(CodeServerBusy, "高光秘密存储尚未配置")
	}
	old, found, err := s.store.getHighlightSecretPointer(ctx, provider)
	if err != nil {
		return HighlightSecretStatus{}, err
	}
	arn := s.highlightSecretARNs[provider]
	written, err := s.highlightSecrets.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId: aws.String(arn), SecretString: aws.String(key),
	})
	if err != nil {
		return HighlightSecretStatus{}, cerr(CodeServerBusy, "高光 Key 写入失败,请稍后重试")
	}
	if written == nil || written.VersionId == nil || *written.VersionId == "" {
		return HighlightSecretStatus{}, cerr(CodeServerBusy, "高光秘密存储未返回版本标识")
	}
	now := s.Now().Unix()
	revision := highlightRevisionID(provider, arn, aws.ToString(written.VersionId))
	if err := s.store.createHighlightSecretRevision(ctx, highlightSecretRevision{
		Track: HighlightTrackTraditional, Kind: "highlight", Provider: provider, Revision: revision,
		SecretARN: arn, SecretVersionID: aws.ToString(written.VersionId), UpdatedAt: now,
	}); err != nil {
		return HighlightSecretStatus{}, err
	}
	next := highlightSecretPointer{Track: HighlightTrackTraditional, Provider: provider, Revision: revision, UpdatedAt: now}
	ok, err := s.store.casHighlightSecretPointer(ctx, old, next, !found)
	if err != nil {
		return HighlightSecretStatus{}, err
	}
	if !ok {
		return HighlightSecretStatus{}, cerr(CodeConflict, "高光 Key 状态被并发修改,请刷新后重试")
	}
	s.appendAuditLog(ctx, auditParamsHighlight, auditEntry{
		Actor: actor, Action: "highlight_secret_update", CardKey: auditParamsHighlight,
		Detail: "track=traditional kind=highlight provider=" + string(provider) + " revision=" + revision,
	})
	return HighlightSecretStatus{IsSet: true, MaskedKey: HighlightSecretMask, UpdatedAt: now}, nil
}

func (s *Server) ClearHighlightSecret(ctx context.Context, provider HighlightProvider, actor string) (HighlightSecretStatus, error) {
	if !validHighlightProvider(provider) {
		return HighlightSecretStatus{}, cerr(CodeBadRequest, "高光 provider 须为 volcano 或 deepseek")
	}
	old, found, err := s.store.getHighlightSecretPointer(ctx, provider)
	if err != nil {
		return HighlightSecretStatus{}, err
	}
	now := s.Now().Unix()
	if !found {
		return HighlightSecretStatus{UpdatedAt: now}, nil
	}
	next := highlightSecretPointer{Track: HighlightTrackTraditional, Provider: provider, UpdatedAt: now}
	ok, err := s.store.casHighlightSecretPointer(ctx, old, next, false)
	if err != nil {
		return HighlightSecretStatus{}, err
	}
	if !ok {
		return HighlightSecretStatus{}, cerr(CodeConflict, "高光 Key 状态被并发修改,请刷新后重试")
	}
	s.appendAuditLog(ctx, auditParamsHighlight, auditEntry{
		Actor: actor, Action: "highlight_secret_clear", CardKey: auditParamsHighlight,
		Detail: "track=traditional kind=highlight provider=" + string(provider) + " revision=" + old.Revision,
	})
	return HighlightSecretStatus{UpdatedAt: now}, nil
}

func (s *Server) HighlightSecretStatuses(ctx context.Context) (HighlightSecretStatuses, error) {
	var out HighlightSecretStatuses
	for _, provider := range []HighlightProvider{HighlightProviderVolcano, HighlightProviderDeepSeek} {
		pointer, found, err := s.store.getHighlightSecretPointer(ctx, provider)
		if err != nil {
			return out, err
		}
		status := HighlightSecretStatus{}
		if found {
			status.UpdatedAt = pointer.UpdatedAt
			if pointer.Revision != "" {
				if _, revisionFound, err := s.store.getHighlightSecretRevision(ctx, provider, pointer.Revision); err != nil {
					return out, err
				} else if !revisionFound {
					return out, errors.New("highlight current secret revision is missing")
				}
				status.IsSet = true
				status.MaskedKey = HighlightSecretMask
			}
		}
		switch provider {
		case HighlightProviderVolcano:
			out.Volcano = status
		case HighlightProviderDeepSeek:
			out.DeepSeek = status
		}
	}
	return out, nil
}

func (s *Server) highlightCurrentSecret(ctx context.Context, provider HighlightProvider) (*highlightSecretRevision, error) {
	pointer, found, err := s.store.getHighlightSecretPointer(ctx, provider)
	if err != nil {
		return nil, err
	}
	if !found || pointer.Revision == "" {
		return nil, cerr(CodeProviderNotConfigured, "高光 Provider Key 尚未配置")
	}
	stored, revisionFound, err := s.store.getHighlightSecretRevision(ctx, provider, pointer.Revision)
	if err != nil {
		return nil, err
	}
	if !revisionFound {
		return nil, cerr(HighlightConfigNotFound, "高光秘密修订不存在")
	}
	return stored, nil
}

func (s *Server) highlightExactSecret(ctx context.Context, provider HighlightProvider, revision string) (*highlightSecretRevision, error) {
	stored, found, err := s.store.getHighlightSecretRevision(ctx, provider, revision)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, cerr(HighlightConfigNotFound, "高光秘密修订不存在")
	}
	return stored, nil
}

func highlightConfigResponse(version HighlightConfigVersion, statuses HighlightSecretStatuses) string {
	payload, _ := json.Marshal(map[string]any{
		"version": version.Version, "sha256": version.SHA256, "config": version.Config,
		"saved_at": version.SavedAt, "actor": version.Actor, "secrets": statuses,
	})
	return string(payload)
}

func highlightVersionHistoryDetail(version HighlightConfigVersion) string {
	payload, _ := json.Marshal(version)
	return string(payload)
}

func highlightVersionConflictMessage(version int64) string {
	return "高光配置版本 " + strconv.FormatInt(version, 10) + " 已存在"
}
