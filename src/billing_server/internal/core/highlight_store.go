package core

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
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
