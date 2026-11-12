package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
)

const (
	keyHighlightExportCurrent    = keyNS + "params:highlight_export_policy:current"
	keyHighlightExportVersion    = keyNS + "params:highlight_export_policy:hist:"
	HighlightExportPolicyMissing = "highlight_export_policy_missing"
	HighlightExportPolicyChanged = "highlight_export_policy_changed"
)

type ExportDurationSeconds struct {
	Min     int `json:"min"`
	Max     int `json:"max"`
	Default int `json:"default"`
}
type HighlightExportPolicy struct {
	Schema                int                   `json:"schema"`
	ExportDurationSeconds ExportDurationSeconds `json:"export_duration_seconds"`
}
type HighlightExportPolicyRef struct {
	Kind    string `json:"kind"`
	Version int64  `json:"version"`
	SHA256  string `json:"sha256"`
}
type HighlightExportPolicyVersion struct {
	Version int64                 `json:"version"`
	SHA256  string                `json:"sha256"`
	Policy  HighlightExportPolicy `json:"policy"`
	SavedAt int64                 `json:"saved_at"`
	Actor   string                `json:"actor"`
}

func DraftHighlightExportPolicy() HighlightExportPolicy {
	return HighlightExportPolicy{1, ExportDurationSeconds{3, 60, 60}}
}
func (p HighlightExportPolicy) Validate() error {
	d := p.ExportDurationSeconds
	if p.Schema != 1 || d.Min < 3 || d.Min > d.Default || d.Default > d.Max || d.Max > 60 {
		return errors.New("highlight_export_duration_invalid")
	}
	return nil
}
func decodeHighlightExportPolicy(raw json.RawMessage) (HighlightExportPolicy, error) {
	var p HighlightExportPolicy
	// Exact field maps prevent encoding/json's case-insensitive alias matching.
	check := func(raw json.RawMessage, names ...string) (map[string]json.RawMessage, error) {
		var fields map[string]json.RawMessage
		if err := decodeHighlightConfigObject(raw, &fields); err != nil {
			return nil, err
		}
		if len(fields) != len(names) {
			return nil, errors.New("policy fields missing or unknown")
		}
		for _, name := range names {
			v, ok := fields[name]
			if !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return nil, errors.New("policy field missing or null")
			}
		}
		return fields, nil
	}
	fields, err := check(raw, "schema", "export_duration_seconds")
	if err != nil {
		return p, err
	}
	if _, err = check(fields["export_duration_seconds"], "min", "max", "default"); err != nil {
		return p, err
	}
	if err = json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	return p, p.Validate()
}
func canonicalHighlightExportPolicy(p HighlightExportPolicy) (json.RawMessage, string, error) {
	if err := p.Validate(); err != nil {
		return nil, "", err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, "", err
	}
	hash := sha256.Sum256(raw)
	return raw, hex.EncodeToString(hash[:]), nil
}
func (s *Server) highlightExportCurrent(ctx context.Context) (*highlightConfigCurrent, error) {
	value, err := s.store.cli.WithContext(ctx).GET(keyHighlightExportCurrent)
	if err != nil {
		return nil, err
	}
	if value.Empty() {
		return nil, nil
	}
	var current highlightConfigCurrent
	if json.Unmarshal([]byte(value.String()), &current) != nil || current.Version < 1 || !highlightSHA256Pattern.MatchString(current.SHA256) {
		return nil, cerr(HighlightExportPolicyChanged, "导出策略指针无效")
	}
	return &current, nil
}
// GetHighlightExportPolicy 读传统轨道 params payload 的 highlight.export；version 即 params 版本号。
func (s *Server) GetHighlightExportPolicy(ctx context.Context, version int64) (HighlightExportPolicyVersion, error) {
	var zero HighlightExportPolicyVersion
	if version < 0 {
		return zero, cerr(CodeBadRequest, "策略版本非法")
	}
	snapshot, err := s.highlightParamsSnapshot(ctx, version)
	if err != nil {
		return zero, err
	}
	if snapshot == nil {
		return s.legacyHighlightExportPolicy(ctx, version)
	}
	policy, present, err := highlightExportFromDomain(snapshot.domain)
	if err != nil {
		return zero, cerr(HighlightExportPolicyChanged, "导出策略内容无效")
	}
	if !present {
		return zero, cerr(HighlightExportPolicyMissing, "导出策略尚未显式创建")
	}
	_, hash, err := canonicalHighlightExportPolicy(policy)
	if err != nil {
		return zero, cerr(HighlightExportPolicyChanged, "导出策略内容无效")
	}
	return HighlightExportPolicyVersion{snapshot.version, hash, policy, snapshot.savedAt, snapshot.actor}, nil
}

// legacyHighlightExportPolicy 只读旧独立键，供尚未迁移的快照与迁移种子使用。
func (s *Server) legacyHighlightExportPolicy(ctx context.Context, version int64) (HighlightExportPolicyVersion, error) {
	var zero HighlightExportPolicyVersion
	var current *highlightConfigCurrent
	if version == 0 {
		var err error
		current, err = s.highlightExportCurrent(ctx)
		if err != nil {
			return zero, err
		}
		if current == nil {
			return zero, cerr(HighlightExportPolicyMissing, "导出策略尚未显式创建")
		}
		version = current.Version
	}
	value, err := s.store.cli.WithContext(ctx).GET(keyHighlightExportVersion + strconv.FormatInt(version, 10))
	if err != nil {
		return zero, err
	}
	if value.Empty() {
		return zero, cerr(HighlightExportPolicyMissing, "导出策略版本不存在")
	}
	var stored struct {
		Version int64           `json:"version"`
		SHA256  string          `json:"sha256"`
		Policy  json.RawMessage `json:"policy"`
		SavedAt int64           `json:"saved_at"`
		Actor   string          `json:"actor"`
	}
	if json.Unmarshal([]byte(value.String()), &stored) != nil {
		return zero, cerr(HighlightExportPolicyChanged, "导出策略记录无效")
	}
	policy, err := decodeHighlightExportPolicy(stored.Policy)
	if err != nil {
		return zero, cerr(HighlightExportPolicyChanged, "导出策略内容无效")
	}
	_, hash, err := canonicalHighlightExportPolicy(policy)
	if err != nil || stored.Version != version || stored.SavedAt <= 0 || hash != stored.SHA256 || current != nil && current.SHA256 != hash {
		return zero, cerr(HighlightExportPolicyChanged, "导出策略哈希无效")
	}
	return HighlightExportPolicyVersion{stored.Version, hash, policy, stored.SavedAt, stored.Actor}, nil
}
