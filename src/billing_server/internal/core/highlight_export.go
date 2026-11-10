package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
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
	return HighlightExportPolicy{1, ExportDurationSeconds{20, 120, 60}}
}
func (p HighlightExportPolicy) Validate() error {
	d := p.ExportDurationSeconds
	if p.Schema != 1 || d.Min < 1 || d.Min > d.Default || d.Default > d.Max || d.Max > 600 {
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
func (s *Server) GetHighlightExportPolicy(ctx context.Context, version int64) (HighlightExportPolicyVersion, error) {
	var zero HighlightExportPolicyVersion
	if version < 0 {
		return zero, cerr(CodeBadRequest, "策略版本非法")
	}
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
func (s *Server) PutHighlightExportPolicy(ctx context.Context, payload json.RawMessage, actor string, baseVersion int64) (HighlightExportPolicyVersion, error) {
	var zero HighlightExportPolicyVersion
	policy, err := decodeHighlightExportPolicy(payload)
	if err != nil {
		return zero, cerr(CodeBadRequest, "highlight_export_duration_invalid: "+err.Error())
	}
	current, err := s.highlightExportCurrent(ctx)
	if err != nil {
		return zero, err
	}
	version := int64(0)
	if current != nil {
		version = current.Version
		if _, err = s.GetHighlightExportPolicy(ctx, 0); err != nil {
			return zero, err
		}
	}
	if baseVersion != version || version == int64(9223372036854775807) {
		return zero, cerr(CodeConflict, "导出策略版本冲突")
	}
	_, hash, _ := canonicalHighlightExportPolicy(policy)
	next := HighlightExportPolicyVersion{version + 1, hash, policy, s.Now().Unix(), actor}
	key := keyHighlightExportVersion + strconv.FormatInt(next.Version, 10)
	// Publish the immutable history and its CAS pointer in one transaction.
	// Failed or uncertain requests cannot leave a reserved history version behind.
	item := func(key string, sort byte, value string) map[string]ddbtypes.AttributeValue {
		out := map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberB{Value: []byte(key)}, "sk": &ddbtypes.AttributeValueMemberB{Value: []byte{sort}}}
		if sort == 0 {
			out["val"] = &ddbtypes.AttributeValueMemberS{Value: value}
		} else {
			out["t"] = &ddbtypes.AttributeValueMemberS{Value: "str"}
			out["cnt"] = &ddbtypes.AttributeValueMemberN{Value: "0"}
		}
		return out
	}
	pointer := &ddbtypes.Put{TableName: aws.String(s.store.tableName), Item: item(keyHighlightExportCurrent, 0, mustMarshal(highlightConfigCurrent{next.Version, hash})), ConditionExpression: aws.String("attribute_not_exists(#val)"), ExpressionAttributeNames: map[string]string{"#val": "val"}}
	if current != nil {
		pointer.ConditionExpression = aws.String("#val = :old")
		pointer.ExpressionAttributeValues = map[string]ddbtypes.AttributeValue{":old": &ddbtypes.AttributeValueMemberS{Value: mustMarshal(*current)}}
	}
	_, err = s.store.ddb.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []ddbtypes.TransactWriteItem{
		{Put: pointer},
		{Put: &ddbtypes.Put{TableName: aws.String(s.store.tableName), Item: item(keyHighlightExportCurrent, 2, "")}},
		{Put: &ddbtypes.Put{TableName: aws.String(s.store.tableName), Item: item(key, 0, mustMarshal(next)), ConditionExpression: aws.String("attribute_not_exists(#val)"), ExpressionAttributeNames: map[string]string{"#val": "val"}}},
		{Put: &ddbtypes.Put{TableName: aws.String(s.store.tableName), Item: item(key, 2, "")}},
	}})
	if transactionConditionFailed(err) {
		return zero, cerr(CodeConflict, "导出策略并发冲突")
	}
	if err != nil {
		return zero, err
	}
	s.appendAuditLog(ctx, "__params__:highlight_export_policy", auditEntry{Actor: actor, Action: "highlight_export_policy_update", CardKey: "__params__:highlight_export_policy", Detail: "version=" + strconv.FormatInt(next.Version, 10) + " sha256=" + hash})
	return next, nil
}
func (s *Server) handleHighlightExportAdmin(ctx context.Context, method string, parts []string, payload json.RawMessage, actor string, base int64) Resp {
	var result any
	var err error
	var version HighlightExportPolicyVersion
	switch {
	case len(parts) == 2 && method == "GET":
		version, err = s.GetHighlightExportPolicy(ctx, 0)
		result = version
	case len(parts) == 2 && method == "PUT":
		version, err = s.PutHighlightExportPolicy(ctx, payload, actor, base)
		result = version
	case len(parts) == 3 && parts[2] == "history" && method == "GET":
		result, err = s.HighlightExportPolicyHistory(ctx)
	case len(parts) == 4 && parts[2] == "history" && method == "GET":
		n, e := strconv.ParseInt(parts[3], 10, 64)
		if e != nil || n < 1 {
			return toResp(cerr(CodeBadRequest, "策略历史版本非法"))
		}
		version, err = s.GetHighlightExportPolicy(ctx, n)
		result = version
	default:
		return toResp(cerr(CodeBadRequest, "策略路由或方法非法"))
	}
	if err != nil {
		return toResp(err)
	}
	data, _ := json.Marshal(result)
	return Resp{OK: true, ParamVersion: version.Version, Message: string(data)}
}
func (s *Server) HighlightExportPolicyHistory(ctx context.Context) ([]ParamsHistoryEntry, error) {
	current, err := s.highlightExportCurrent(ctx)
	if err != nil {
		return nil, err
	}
	out := []ParamsHistoryEntry{}
	if current == nil {
		return out, nil
	}
	for version := current.Version; version >= 1; version-- {
		stored, err := s.GetHighlightExportPolicy(ctx, version)
		if err != nil {
			return nil, err
		}
		out = append(out, ParamsHistoryEntry{Version: stored.Version, SavedAt: stored.SavedAt, Actor: stored.Actor})
	}
	return out, nil
}
