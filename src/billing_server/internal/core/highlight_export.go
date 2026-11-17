package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

const (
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
		return zero, cerr(HighlightExportPolicyMissing, "导出策略尚未显式创建")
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
