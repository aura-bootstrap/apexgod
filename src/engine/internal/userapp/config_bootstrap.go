package userapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"fengshen-slicer/engine/internal/user/cardkey"
	"fengshen-slicer/engine/internal/user/config"
	"fengshen-slicer/engine/internal/user/store"
)

// configBootstrapState marks the exact bootstrap payload last written by the
// server. Only an untouched payload may be refreshed by a newer server config;
// any local edit breaks the hash and becomes a user-owned configuration.
type configBootstrapState struct {
	Schema int    `json:"schema"`
	SHA256 string `json:"sha256"`
}

func configBootstrapStatePath(cfgPath string) string {
	return filepath.Join(filepath.Dir(cfgPath), "config-bootstrap.json")
}

func configBytesSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func applyCoreToBootstrapConfig(cfg *config.Config, core *config.CoreProfile) {
	// master -> 前段; overlay -> 蒙版. These are the only locally editable leaves.
	cfg.Master.Bookends = core.Master.Bookends
	cfg.Master.Cropping = core.Master.Cropping
	cfg.Overlay = core.Overlay
	// highlight -> 高光: only UI-editable fields are persisted. Server-managed
	// thresholds, recall, stream and media settings remain outside the local file.
	minimum := core.Highlight.Quality.MinHighlightsPerEpisode
	fastMode := false // the local initial opt-in stays off even if the server enables it.
	cfg.HighlightOverride.Quality.MinHighlightsPerEpisode = &minimum
	cfg.HighlightOverride.Quality.MaxHighlightsPerEpisode = core.Highlight.Quality.MaxHighlightsPerEpisode
	cfg.HighlightOverride.Quality.ScoringSelectionDisabled = &fastMode
	if core.Highlight.Export != nil {
		export := *core.Highlight.Export
		export.Schema = 0 // export.schema 是协议元数据，不属于当前 UI，不进入本地初始配置。
		cfg.HighlightExportOverride = &export
	}
}

// bootstrapConfigFile applies the latest public server configuration only when
// the file is absent, matches the built-in factory payload, or exactly matches
// the previous server bootstrap payload. It never overwrites a local edit.
func bootstrapConfigFile(cfgPath string, core *config.CoreProfile) (bool, error) {
	if core == nil {
		return false, nil
	}
	current, err := os.ReadFile(cfgPath)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	factory, err := config.MarshalLocal(config.DefaultLocal())
	if err != nil {
		return false, err
	}
	stateRaw, stateErr := os.ReadFile(configBootstrapStatePath(cfgPath))
	stateExists := stateErr == nil
	if stateErr != nil && !os.IsNotExist(stateErr) {
		return false, stateErr
	}
	if stateExists {
		var state configBootstrapState
		if err := json.Unmarshal(stateRaw, &state); err != nil || state.Schema != 1 || state.SHA256 != configBytesSHA256(current) {
			return false, nil
		}
	} else if len(current) > 0 && string(current) != string(factory) {
		return false, nil
	}

	next := config.DefaultLocal()
	applyCoreToBootstrapConfig(next, core)
	nextRaw, err := config.MarshalLocal(next)
	if err != nil {
		return false, err
	}
	updated := string(current) != string(nextRaw)
	if updated {
		if err := next.Save(cfgPath); err != nil {
			return false, err
		}
	}
	state := configBootstrapState{Schema: 1, SHA256: configBytesSHA256(nextRaw)}
	if updated || !stateExists {
		if err := store.SaveJSON(configBootstrapStatePath(cfgPath), state); err != nil {
			return false, err
		}
	}
	return updated, nil
}

func (s *server) bootstrapConfigFromServer(ctx context.Context) error {
	if s.highlightServerReader == nil && s.guard == nil {
		return nil
	}
	read := s.highlightServerReader
	if read == nil {
		read = func(ctx context.Context, info json.RawMessage) (*config.CoreProfile, error) {
			core, _, err := s.guard.FetchCore(ctx, info)
			return core, err
		}
	}
	core, err := read(ctx, withClientVer(map[string]any{"band": true, "target": 1, "task_mode": "highlight", "task_id": "config-bootstrap"}))
	if err != nil {
		return err
	}
	defer cardkey.Zeroize(core)
	_, err = bootstrapConfigFile(s.cfgPath, core)
	return err
}

// ensureConfigBootstrap retries offline failures until one server initialization
// succeeds in this process. Later process starts check the online version again.
func (s *server) ensureConfigBootstrap(ctx context.Context) {
	s.bootstrapMu.Lock()
	defer s.bootstrapMu.Unlock()
	if s.bootstrapDone {
		return
	}
	if err := s.bootstrapConfigFromServer(ctx); err == nil {
		s.bootstrapDone = true
	}
}
