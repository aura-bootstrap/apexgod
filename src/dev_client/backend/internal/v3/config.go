// Package v3 implements the development client's offline V3 experiment chain.
// It deliberately imports only the public generation contracts, fake, sliceplan
// and renderer packages. No billing, generation API, upstream credential or V2
// pipeline is part of this boundary.
package v3

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/sliceplan"
)

const (
	ConfigSchemaVersion = 1

	SubmitImmediate = "immediate"
	SubmitPending   = "pending"

	FakeErrorNone      = "none"
	FakeErrorFailure   = "failure"
	FakeErrorUnknown   = "unknown"
	FakeErrorTemporary = "temporary"

	CancelSupported   = "supported"
	CancelUnsupported = "unsupported"
	CancelError       = "error"
)

type FakePolicy struct {
	SubmitMode   string `json:"submit_mode"`
	ArtifactKind string `json:"artifact_kind"`
	PendingPolls int    `json:"pending_polls"`
	SubmitError  string `json:"submit_error"`
	StatusError  string `json:"status_error"`
	FinalError   string `json:"final_error"`
	CancelMode   string `json:"cancel_mode"`
}

type GenerationConfig struct {
	DefaultPrompt string `json:"default_prompt"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	FPS           int    `json:"fps"`
}

type RenderConfig struct {
	PollIntervalMS      int   `json:"poll_interval_ms"`
	MaxPolls            int   `json:"max_polls"`
	MaxArtifactBytes    int64 `json:"max_artifact_bytes"`
	MaxMaterials        int   `json:"max_materials"`
	MaxSourceDurationMS int64 `json:"max_source_duration_ms"`
	MaxPlanSegments     int   `json:"max_plan_segments"`
	MaxOutputDurationMS int64 `json:"max_output_duration_ms"`
	MaxWidth            int   `json:"max_width"`
	MaxHeight           int   `json:"max_height"`
	MaxFPS              int   `json:"max_fps"`
}

type Config struct {
	ContractVersion int              `json:"contract_version"`
	Fake            FakePolicy       `json:"fake"`
	Generation      GenerationConfig `json:"generation"`
	Render          RenderConfig     `json:"render"`
}

func DefaultConfig() Config {
	return Config{
		ContractVersion: ConfigSchemaVersion,
		Fake: FakePolicy{
			SubmitMode: SubmitImmediate, ArtifactKind: string(contracts.ArtifactVideo),
			PendingPolls: 2, SubmitError: FakeErrorNone, StatusError: FakeErrorNone,
			FinalError: FakeErrorNone, CancelMode: CancelSupported,
		},
		Generation: GenerationConfig{
			DefaultPrompt: "离线 V3 视频实验", Width: 640, Height: 360, FPS: 30,
		},
		Render: RenderConfig{
			PollIntervalMS: 10, MaxPolls: 20, MaxArtifactBytes: 64 << 20,
			MaxMaterials: 8, MaxSourceDurationMS: 10 * 60 * 1000,
			MaxPlanSegments: 16, MaxOutputDurationMS: 10 * 60 * 1000,
			MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
		},
	}
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func (c Config) Validate() error {
	if c.ContractVersion != ConfigSchemaVersion {
		return fmt.Errorf("contract_version must be %d", ConfigSchemaVersion)
	}
	if !oneOf(c.Fake.SubmitMode, SubmitImmediate, SubmitPending) {
		return errors.New("fake.submit_mode must be immediate or pending")
	}
	if !oneOf(c.Fake.ArtifactKind, string(contracts.ArtifactVideo), string(contracts.ArtifactSlicePlan)) {
		return errors.New("fake.artifact_kind must be video or slice_plan")
	}
	if c.Fake.PendingPolls < 0 || c.Fake.PendingPolls > 100000 {
		return errors.New("fake.pending_polls must be between 0 and 100000")
	}
	if !oneOf(c.Fake.SubmitError, FakeErrorNone, FakeErrorFailure, FakeErrorUnknown) {
		return errors.New("fake.submit_error must be none, failure or unknown")
	}
	if !oneOf(c.Fake.StatusError, FakeErrorNone, FakeErrorFailure, FakeErrorTemporary) {
		return errors.New("fake.status_error must be none, failure or temporary")
	}
	if !oneOf(c.Fake.FinalError, FakeErrorNone, FakeErrorFailure, FakeErrorTemporary) {
		return errors.New("fake.final_error must be none, failure or temporary")
	}
	if !oneOf(c.Fake.CancelMode, CancelSupported, CancelUnsupported, CancelError) {
		return errors.New("fake.cancel_mode must be supported, unsupported or error")
	}
	if len(c.Generation.DefaultPrompt) > 4096 || strings.ContainsRune(c.Generation.DefaultPrompt, '\x00') {
		return errors.New("generation.default_prompt is too long or contains NUL")
	}
	if c.Generation.Width <= 0 || c.Generation.Height <= 0 || c.Generation.FPS <= 0 ||
		c.Generation.Width > c.Render.MaxWidth || c.Generation.Height > c.Render.MaxHeight ||
		c.Generation.FPS > c.Render.MaxFPS {
		return errors.New("generation output exceeds render policy")
	}
	if c.Generation.Width%2 != 0 || c.Generation.Height%2 != 0 {
		return errors.New("generation width and height must be even")
	}
	if c.Render.PollIntervalMS < 1 || c.Render.PollIntervalMS > 60000 {
		return errors.New("render.poll_interval_ms must be between 1 and 60000")
	}
	if c.Render.MaxPolls < 1 || c.Render.MaxPolls > 100000 {
		return errors.New("render.max_polls must be between 1 and 100000")
	}
	if c.Render.MaxArtifactBytes < 1 || c.Render.MaxArtifactBytes > 1<<30 {
		return errors.New("render.max_artifact_bytes must be between 1 and 1 GiB")
	}
	if c.Render.MaxMaterials < 1 || c.Render.MaxMaterials > 1000 {
		return errors.New("render.max_materials must be between 1 and 1000")
	}
	if c.Render.MaxSourceDurationMS < 1 || c.Render.MaxSourceDurationMS > 7*24*60*60*1000 ||
		c.Render.MaxOutputDurationMS < 1 || c.Render.MaxOutputDurationMS > 7*24*60*60*1000 {
		return errors.New("render duration limits must be positive and no more than seven days")
	}
	if c.Render.MaxPlanSegments < 1 || c.Render.MaxPlanSegments > 10000 {
		return errors.New("render.max_plan_segments must be between 1 and 10000")
	}
	if c.Render.MaxWidth < 2 || c.Render.MaxHeight < 2 || c.Render.MaxWidth > 16384 || c.Render.MaxHeight > 16384 ||
		c.Render.MaxFPS < 1 || c.Render.MaxFPS > 1000 {
		return errors.New("render output limits are outside supported bounds")
	}
	return nil
}

func (c Config) Policy() contracts.PolicySnapshot {
	return contracts.PolicySnapshot{
		Provider:             "fake",
		AllowedArtifactKinds: []contracts.ArtifactKind{contracts.ArtifactVideo, contracts.ArtifactSlicePlan},
		MaxJobsPerPrincipal:  1000, QuotaUnits: 1, MaxActiveQuotaUnits: 1000,
		MaxInputBytes: 1 << 30, MaxOutputDurationMS: c.Render.MaxOutputDurationMS,
		MaxWidth: c.Render.MaxWidth, MaxHeight: c.Render.MaxHeight, MaxFPS: c.Render.MaxFPS,
		MaxArtifacts: 1, MaxArtifactBytes: c.Render.MaxArtifactBytes,
		MaxSubmitAttempts: 1, SubmitLeaseMS: 30000,
		PollInitialMS: int64(c.Render.PollIntervalMS), PollMaxMS: int64(c.Render.PollIntervalMS),
		PollLeaseMS: 60000, MaxPolls: c.Render.MaxPolls,
		ArtifactRetentionSeconds: 30 * 24 * 60 * 60,
	}
}

func (c Config) SliceLimits() sliceplan.Limits {
	return sliceplan.Limits{
		MaxMaterials: c.Render.MaxMaterials, MaxSourceDurationMS: c.Render.MaxSourceDurationMS,
		MaxSegments: c.Render.MaxPlanSegments, MaxTotalDurationMS: c.Render.MaxOutputDurationMS,
		MaxWidth: c.Render.MaxWidth, MaxHeight: c.Render.MaxHeight, MaxFPS: c.Render.MaxFPS,
	}
}

func requireKeys(object map[string]json.RawMessage, path string, keys ...string) error {
	if object == nil {
		return fmt.Errorf("%s must be an object", path)
	}
	expected := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		expected[key] = struct{}{}
		raw, ok := object[key]
		if !ok {
			return fmt.Errorf("%s is missing field %s", path, key)
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("%s.%s must not be null", path, key)
		}
	}
	for key := range object {
		if _, ok := expected[key]; !ok {
			return fmt.Errorf("%s contains unsupported field %s", path, key)
		}
	}
	return nil
}

func DecodeConfig(data []byte) (Config, error) {
	var cfg Config
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return cfg, fmt.Errorf("invalid V3 config JSON: %w", err)
	}
	if err := requireKeys(top, "config", "contract_version", "fake", "generation", "render"); err != nil {
		return cfg, err
	}
	for _, section := range []struct {
		name string
		keys []string
	}{
		{"fake", []string{"submit_mode", "artifact_kind", "pending_polls", "submit_error", "status_error", "final_error", "cancel_mode"}},
		{"generation", []string{"default_prompt", "width", "height", "fps"}},
		{"render", []string{"poll_interval_ms", "max_polls", "max_artifact_bytes", "max_materials", "max_source_duration_ms", "max_plan_segments", "max_output_duration_ms", "max_width", "max_height", "max_fps"}},
	} {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(top[section.name], &object); err != nil {
			return cfg, fmt.Errorf("config.%s must be an object", section.name)
		}
		if err := requireKeys(object, "config."+section.name, section.keys...); err != nil {
			return cfg, err
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("invalid V3 config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return cfg, errors.New("V3 config must contain one JSON value")
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

type ConfigStore struct {
	path string
	mu   sync.Mutex
}

func OpenConfigStore(path string) *ConfigStore { return &ConfigStore{path: path} }

func (s *ConfigStore) Path() string { return s.path }

func (s *ConfigStore) Load() (Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return loadConfigFile(s.path)
}

func loadConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return Config{}, err
	}
	cfg, err := DecodeConfig(data)
	if err != nil {
		return Config{}, fmt.Errorf("invalid independent V3 config: %w", err)
	}
	return cfg, nil
}

func (s *ConfigStore) Save(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	// Round-trip through the same strict schema used on startup. This keeps the
	// HTTP API, file format and tests on one contract instead of a merge/migration.
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	if _, err := DecodeConfig(data); err != nil {
		return err
	}
	pretty, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	pretty = append(pretty, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeAtomic(s.path, pretty, 0o600)
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			file.Close()
			os.Remove(temporary)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		return err
	}
	ok = true
	return nil
}
