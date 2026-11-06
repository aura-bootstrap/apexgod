package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"

	redimo "github.com/aura-studio/redimo/v2"
)

const (
	keyHighlightCurrent        = keyNS + "params:traditional:highlight:current"
	keyHighlightVersion        = keyNS + "params:traditional:highlight:hist:"
	keyHighlightSecretCurrent  = keyNS + "params:traditional:highlight:secret:current:"
	keyHighlightSecretRevision = keyNS + "params:traditional:highlight:secret:revision:"
	keyHighlightRequest        = keyNS + "params:traditional:highlight:request:"
	keyHighlightQuota          = keyNS + "params:traditional:highlight:quota:"
	auditParamsHighlight       = "__params__:traditional:highlight"
	auditHighlightUsage        = "__highlight__:"
)

type highlightConfigStored struct {
	Version int64           `json:"version"`
	SHA256  string          `json:"sha256"`
	Config  json.RawMessage `json:"config"`
	SavedAt int64           `json:"saved_at"`
	Actor   string          `json:"actor"`
}

func (st *store) getHighlightCurrent(ctx context.Context) (*highlightConfigCurrent, bool, error) {
	value, err := st.cli.WithContext(ctx).GET(keyHighlightCurrent)
	if err != nil {
		return nil, false, err
	}
	if value.Empty() {
		return nil, false, nil
	}
	var current highlightConfigCurrent
	if err := json.Unmarshal([]byte(value.String()), &current); err != nil {
		return nil, false, err
	}
	if current.Version < 1 || !highlightSHA256Pattern.MatchString(current.SHA256) {
		return nil, false, errors.New("highlight current pointer is invalid")
	}
	return &current, true, nil
}

func (st *store) casHighlightCurrent(ctx context.Context, old *highlightConfigCurrent, next highlightConfigCurrent, firstWrite bool) (bool, error) {
	newJSON := mustMarshal(next)
	if firstWrite {
		return st.cli.WithContext(ctx).SETCAS(keyHighlightCurrent, redimo.StringValue{S: newJSON}, nil, false)
	}
	if old == nil {
		return false, errors.New("highlight current CAS baseline is required")
	}
	return st.cli.WithContext(ctx).SETCAS(keyHighlightCurrent, redimo.StringValue{S: newJSON}, redimo.StringValue{S: mustMarshal(*old)}, true)
}

func (st *store) getHighlightVersion(ctx context.Context, version int64) (*highlightConfigStored, bool, error) {
	if version < 1 {
		return nil, false, nil
	}
	value, err := st.cli.WithContext(ctx).GET(keyHighlightVersion + strconv.FormatInt(version, 10))
	if err != nil {
		return nil, false, err
	}
	if value.Empty() {
		return nil, false, nil
	}
	var stored highlightConfigStored
	if err := json.Unmarshal([]byte(value.String()), &stored); err != nil {
		return nil, false, err
	}
	if stored.Version != version || !highlightSHA256Pattern.MatchString(stored.SHA256) || stored.SavedAt <= 0 {
		return nil, false, errors.New("highlight config version is invalid")
	}
	return &stored, true, nil
}

func (st *store) createHighlightVersion(ctx context.Context, next highlightConfigStored) error {
	key := keyHighlightVersion + strconv.FormatInt(next.Version, 10)
	encoded := mustMarshal(next)
	if _, err := st.cli.WithContext(ctx).CreateTypeIfAbsent(key, redimo.TypeString, 0, next.SavedAt); err != nil {
		return err
	}
	created, err := st.cli.WithContext(ctx).SET(key, encoded, redimo.IfNotExists)
	if err != nil {
		return err
	}
	if created {
		return nil
	}
	// 重复提交同一不可变记录是幂等成功；同版本不同内容永不覆盖。
	value, err := st.cli.WithContext(ctx).GET(key)
	if err != nil {
		return err
	}
	if !value.Empty() && bytes.Equal([]byte(value.String()), []byte(encoded)) {
		return nil
	}
	return cerr(CodeConflict, "高光配置历史版本已存在且内容不同")
}

func (st *store) highlightHistory(ctx context.Context) ([]ParamsHistoryEntry, error) {
	current, found, err := st.getHighlightCurrent(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		return []ParamsHistoryEntry{}, nil
	}
	keys := make([]string, 0, current.Version)
	for version := current.Version; version >= 1; version-- {
		keys = append(keys, keyHighlightVersion+strconv.FormatInt(version, 10))
	}
	values, err := st.cli.WithContext(ctx).BatchGET(keys...)
	if err != nil {
		return nil, err
	}
	out := make([]ParamsHistoryEntry, 0, len(values))
	for _, value := range values {
		var stored highlightConfigStored
		if err := json.Unmarshal([]byte(value.String()), &stored); err != nil {
			return nil, err
		}
		out = append(out, ParamsHistoryEntry{Version: stored.Version, SavedAt: stored.SavedAt, Actor: stored.Actor})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version > out[j].Version })
	return out, nil
}
