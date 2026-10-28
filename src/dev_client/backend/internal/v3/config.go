// Package v3 implements the development client's offline V3 experiment chain.
// Only public generation contracts and secret-free fakes cross this boundary.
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
)

const (
	ConfigSchemaVersion = contracts.ContractVersionV3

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
	PendingPolls int    `json:"pending_polls"`
	ImageError   string `json:"image_error"`
	RefineError  string `json:"refine_error"`
	SubmitError  string `json:"submit_error"`
	StatusError  string `json:"status_error"`
	FinalError   string `json:"final_error"`
	CancelMode   string `json:"cancel_mode"`
}

type GenerationConfig struct {
	Resolution      string `json:"resolution"`
	DurationSeconds int    `json:"duration_seconds"`
	Ratio           string `json:"ratio"`
}

type RenderConfig struct {
	PollIntervalMS   int   `json:"poll_interval_ms"`
	MaxPolls         int   `json:"max_polls"`
	MaxImageBytes    int64 `json:"max_image_bytes"`
	MaxArtifactBytes int64 `json:"max_artifact_bytes"`
}

type Config struct {
	ContractVersion int                      `json:"contract_version"`
	Fake            FakePolicy               `json:"fake"`
	Templates       []contracts.TextTemplate `json:"templates"`
	Generation      GenerationConfig         `json:"generation"`
	Render          RenderConfig             `json:"render"`
}

func DefaultConfig() Config {
	return Config{
		ContractVersion: ConfigSchemaVersion,
		Fake: FakePolicy{
			SubmitMode: SubmitImmediate, PendingPolls: 2,
			ImageError: FakeErrorNone, RefineError: FakeErrorNone,
			SubmitError: FakeErrorNone, StatusError: FakeErrorNone,
			FinalError: FakeErrorNone, CancelMode: CancelSupported,
		},
		Templates: []contracts.TextTemplate{{
			ID: "portrait-default", Version: 1, Name: "正脸口播模板",
			VisualRequirement: "人物处于明亮室内，保持正脸和自然表情。",
			CameraRequirement: "固定机位，中近景，镜头不移动。",
			DialogueText:      "你好，这是一段离线 fake 文本微调演示。",
		}},
		Generation: GenerationConfig{Resolution: "768P", DurationSeconds: 4, Ratio: "9:16"},
		Render: RenderConfig{
			PollIntervalMS: 10, MaxPolls: 20, MaxImageBytes: 15 << 20, MaxArtifactBytes: 64 << 20,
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
	if c.Fake.PendingPolls < 0 || c.Fake.PendingPolls > 100000 {
		return errors.New("fake.pending_polls must be between 0 and 100000")
	}
	if !oneOf(c.Fake.ImageError, FakeErrorNone, FakeErrorFailure) {
		return errors.New("fake.image_error must be none or failure")
	}
	if !oneOf(c.Fake.RefineError, FakeErrorNone, FakeErrorFailure) {
		return errors.New("fake.refine_error must be none or failure")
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
	if len(c.Templates) == 0 || len(c.Templates) > 100 {
		return errors.New("templates must contain between 1 and 100 entries")
	}
	seen := make(map[string]struct{}, len(c.Templates))
	for _, template := range c.Templates {
		if err := template.Validate(); err != nil {
			return fmt.Errorf("invalid template: %w", err)
		}
		if _, exists := seen[template.ID]; exists {
			return fmt.Errorf("duplicate template id %q", template.ID)
		}
		seen[template.ID] = struct{}{}
	}
	output := contracts.PortraitVideoInput{
		Image:      contracts.ImageRef{ImageID: "config-check", SHA256: strings.Repeat("0", 64)},
		TemplateID: c.Templates[0].ID, TemplateVersion: c.Templates[0].Version,
		Resolution: c.Generation.Resolution, DurationSeconds: c.Generation.DurationSeconds, Ratio: c.Generation.Ratio,
	}
	if err := output.Validate(); err != nil {
		return fmt.Errorf("generation output is invalid: %w", err)
	}
	if c.Render.PollIntervalMS < 1 || c.Render.PollIntervalMS > 60000 {
		return errors.New("render.poll_interval_ms must be between 1 and 60000")
	}
	if c.Render.MaxPolls < 1 || c.Render.MaxPolls > 100000 {
		return errors.New("render.max_polls must be between 1 and 100000")
	}
	if c.Render.MaxImageBytes < 1 || c.Render.MaxImageBytes > 64<<20 {
		return errors.New("render.max_image_bytes must be between 1 and 64 MiB")
	}
	if c.Render.MaxArtifactBytes < 1 || c.Render.MaxArtifactBytes > 1<<30 {
		return errors.New("render.max_artifact_bytes must be between 1 and 1 GiB")
	}
	return nil
}

func (c Config) Template(id string, version int64) (contracts.TextTemplate, error) {
	for _, template := range c.Templates {
		if template.ID == id && template.Version == version {
			return template, nil
		}
	}
	return contracts.TextTemplate{}, errors.New("selected template id/version is unavailable")
}

func (c Config) Policy() contracts.PolicySnapshot {
	return contracts.PolicySnapshot{
		Provider: "fake", AllowedArtifactKinds: []contracts.ArtifactKind{contracts.ArtifactVideo},
		MaxJobsPerPrincipal: 1000, QuotaUnits: 1, MaxActiveQuotaUnits: 1000,
		MaxInputBytes: c.Render.MaxImageBytes, MaxOutputDurationMS: 15000,
		MaxWidth: 2560, MaxHeight: 2560, MaxFPS: 60,
		MaxArtifacts: 1, MaxArtifactBytes: c.Render.MaxArtifactBytes,
		MaxRefinementAttempts: 1, RefineLeaseMS: 30000,
		MaxSubmitAttempts: 1, SubmitLeaseMS: 30000,
		PollInitialMS: int64(c.Render.PollIntervalMS), PollMaxMS: int64(c.Render.PollIntervalMS),
		PollLeaseMS: 60000, MaxPolls: c.Render.MaxPolls,
		ArtifactRetentionSeconds: 30 * 24 * 60 * 60,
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
	if err := requireKeys(top, "config", "contract_version", "fake", "templates", "generation", "render"); err != nil {
		return cfg, err
	}
	for _, section := range []struct {
		name string
		keys []string
	}{
		{"fake", []string{"submit_mode", "pending_polls", "image_error", "refine_error", "submit_error", "status_error", "final_error", "cancel_mode"}},
		{"generation", []string{"resolution", "duration_seconds", "ratio"}},
		{"render", []string{"poll_interval_ms", "max_polls", "max_image_bytes", "max_artifact_bytes"}},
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
