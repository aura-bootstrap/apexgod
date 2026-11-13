package v3

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/engine/contracts"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/v3engine"
)

const RepositorySchemaVersion = 1

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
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

var (
	ErrTemplateNotFound  = errors.New("local V3 template not found")
	ErrTemplateExists    = errors.New("local V3 template id already exists")
	ErrInvalidRepository = errors.New("invalid local V3 repository")
)

// DevelopmentGenerationConfig deliberately contains only generation choices.
// Provider endpoints, models and credentials do not belong in this local file.
type DevelopmentGenerationConfig struct {
	Resolution       string `json:"resolution"`
	Credits          int    `json:"credits"`
	DurationSeconds  int    `json:"duration_seconds"`
	Ratio            string `json:"ratio"`
	OutputResolution string `json:"output_resolution"`
	AutoDownload     bool   `json:"auto_download"`
}

func DefaultDevelopmentGenerationConfig() DevelopmentGenerationConfig {
	return DevelopmentGenerationConfig{
		Resolution: "768P", Credits: 1, DurationSeconds: 8, Ratio: "9:16",
		OutputResolution: "original", AutoDownload: true,
	}
}

// Validate 按出片链协议完整允许范围校验（历史修订落盘时的超集判据）。
// 新修订另经 ValidateWithin 按当前本地生成策略收紧校验。
func (c DevelopmentGenerationConfig) Validate() error {
	if !oneOf(c.Resolution, "480p", "768P", "1080p", "2K") {
		return errors.New("generation resolution must be 480p, 768P, 1080p or 2K")
	}
	if c.Credits < 1 || c.Credits > 1000000 {
		return errors.New("generation credits must be between 1 and 1000000")
	}
	if c.DurationSeconds < 4 || c.DurationSeconds > 30 {
		return errors.New("generation duration_seconds must be from 4 through 30")
	}
	if !oneOf(c.Ratio, "adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16") {
		return errors.New("generation ratio is unsupported")
	}
	if !oneOf(c.OutputResolution, "original", "720P", "1080P", "2K", "4K") {
		return errors.New("generation output_resolution is unsupported")
	}
	return nil
}

// ValidateWithin 按本地生成策略的允许范围校验模板生成选择，使策略收紧可传导。
// credit/任务是模板层 dev 增强（策略层为 credit/秒），范围不随策略变化。
func (c DevelopmentGenerationConfig) ValidateWithin(policy cardkey.LocalGenerationConfig) error {
	if c.Credits < 1 || c.Credits > 1000000 {
		return errors.New("generation credits must be between 1 and 1000000")
	}
	if !oneOf(c.Resolution, policy.Resolutions...) {
		return errors.New("generation resolution is not allowed by the local generation policy")
	}
	if c.DurationSeconds < policy.DurationSeconds.Min || c.DurationSeconds > policy.DurationSeconds.Max {
		return fmt.Errorf("generation duration_seconds must be from %d through %d", policy.DurationSeconds.Min, policy.DurationSeconds.Max)
	}
	if !oneOf(c.Ratio, policy.AllowedRatios...) {
		return errors.New("generation ratio is not allowed by the local generation policy")
	}
	if !oneOf(c.OutputResolution, policy.AllowedOutputResolutions...) {
		return errors.New("generation output_resolution is not allowed by the local generation policy")
	}
	return nil
}

// TemplateInput is the editable portion of a template. Repository-owned version
// and timestamp fields cannot be supplied by a caller.
type TemplateInput struct {
	ID                string                      `json:"id"`
	Name              string                      `json:"name"`
	VisualRequirement string                      `json:"visual_requirement"`
	CameraRequirement string                      `json:"camera_requirement"`
	DialogueText      string                      `json:"dialogue_text"`
	Generation        DevelopmentGenerationConfig `json:"generation"`
}

func (i TemplateInput) withVersion(version int64) TemplateDetail {
	return TemplateDetail{
		Template: contracts.TextTemplate{
			ID: i.ID, Version: version, Name: i.Name,
			VisualRequirement: i.VisualRequirement, CameraRequirement: i.CameraRequirement,
			DialogueText: i.DialogueText,
		},
		Generation: i.Generation,
	}
}

// TemplateDetail is one immutable, complete template/config revision.
type TemplateDetail struct {
	Template   contracts.TextTemplate      `json:"template"`
	Generation DevelopmentGenerationConfig `json:"generation"`
	SavedAt    time.Time                   `json:"saved_at"`
}

type TemplateSummary struct {
	ID      string    `json:"id"`
	Version int64     `json:"version"`
	Name    string    `json:"name"`
	SavedAt time.Time `json:"saved_at"`
}

type TemplatePage struct {
	Templates []TemplateSummary `json:"templates"`
	Total     int               `json:"total"`
	Page      int               `json:"page"`
	PageSize  int               `json:"page_size"`
}

type HistorySummary struct {
	ID      string    `json:"id"`
	Version int64     `json:"version"`
	Name    string    `json:"name"`
	SavedAt time.Time `json:"saved_at"`
}

type repositoryDisk struct {
	SchemaVersion int              `json:"schema_version"`
	Templates     []TemplateDetail `json:"templates"`
	History       []TemplateDetail `json:"history"`
}

// Repository owns one local JSON file. Every mutation is written atomically
// before becoming visible, and all historical revisions are retained on delete.
type Repository struct {
	path string
	mu   sync.Mutex
	disk repositoryDisk
	now  func() time.Time
}

func RepositoryDataPath(root string) string { return filepath.Join(root, "repository.json") }

func OpenRepository(path string) (*Repository, error) {
	repository := &Repository{path: path, now: time.Now}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		repository.disk = repositoryDisk{
			SchemaVersion: RepositorySchemaVersion,
			Templates:     make([]TemplateDetail, 0), History: make([]TemplateDetail, 0),
		}
		return repository, nil
	}
	if err != nil {
		return nil, err
	}
	var disk repositoryDisk
	if err := decodeRepositoryValue(data, "repository", &disk, "schema_version", "templates", "history"); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRepository, err)
	}
	if err := validateRepositoryDisk(disk); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRepository, err)
	}
	normalizeRepositoryDisk(&disk)
	repository.disk = disk
	return repository, nil
}

// OpenLocalRepository is an explicit alias for callers that host more than one
// catalog implementation.
func OpenLocalRepository(path string) (*Repository, error) { return OpenRepository(path) }

func (r *Repository) Path() string { return r.path }

// generationPolicy 读数据根（repository.json 所在目录）的本地生成策略。
// 缺失时 LoadLocalGenerationConfig 落默认值；读取/解析失败回退默认完整范围，
// 保证模板仓库始终可校验（策略文件错误由 generation-config API 单独暴露）。
func (r *Repository) generationPolicy() cardkey.LocalGenerationConfig {
	policy, err := cardkey.LoadLocalGenerationConfig(filepath.Dir(r.path))
	if err != nil {
		return cardkey.DefaultLocalGenerationConfig()
	}
	return policy
}

func decodeRepositoryValue(data []byte, name string, destination any, keys ...string) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return fmt.Errorf("invalid %s JSON: %w", name, err)
	}
	if err := requireKeys(top, name, keys...); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("invalid %s: %w", name, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s must contain one JSON value", name)
	}
	return nil
}

func cloneRepositoryDisk(disk repositoryDisk) repositoryDisk {
	copy := disk
	copy.Templates = append([]TemplateDetail(nil), disk.Templates...)
	copy.History = append([]TemplateDetail(nil), disk.History...)
	return copy
}

func normalizeRepositoryDisk(disk *repositoryDisk) {
	sort.Slice(disk.Templates, func(i, j int) bool {
		return disk.Templates[i].Template.ID < disk.Templates[j].Template.ID
	})
	sort.Slice(disk.History, func(i, j int) bool {
		if disk.History[i].Template.ID == disk.History[j].Template.ID {
			return disk.History[i].Template.Version < disk.History[j].Template.Version
		}
		return disk.History[i].Template.ID < disk.History[j].Template.ID
	})
}

func validateDetail(detail TemplateDetail) error {
	if err := detail.Template.Validate(); err != nil {
		return err
	}
	if err := detail.Generation.Validate(); err != nil {
		return err
	}
	if detail.SavedAt.IsZero() {
		return errors.New("template revision has no save timestamp")
	}
	return nil
}

func validateRepositoryDisk(disk repositoryDisk) error {
	if disk.SchemaVersion != RepositorySchemaVersion {
		return fmt.Errorf("unsupported repository schema %d", disk.SchemaVersion)
	}
	if disk.Templates == nil || disk.History == nil {
		return errors.New("repository templates and history must be arrays")
	}
	history := make(map[string]TemplateDetail, len(disk.History))
	versions := make(map[string]int64)
	for _, detail := range disk.History {
		if err := validateDetail(detail); err != nil {
			return fmt.Errorf("invalid template history: %w", err)
		}
		id := detail.Template.ID
		key := fmt.Sprintf("%s@%d", id, detail.Template.Version)
		if _, exists := history[key]; exists {
			return fmt.Errorf("duplicate template revision %s", key)
		}
		if detail.Template.Version != versions[id]+1 {
			return fmt.Errorf("template %s history is not contiguous", id)
		}
		versions[id] = detail.Template.Version
		history[key] = detail
	}
	current := make(map[string]struct{}, len(disk.Templates))
	for _, detail := range disk.Templates {
		if err := validateDetail(detail); err != nil {
			return fmt.Errorf("invalid current template: %w", err)
		}
		id := detail.Template.ID
		if _, exists := current[id]; exists {
			return fmt.Errorf("duplicate current template id %q", id)
		}
		current[id] = struct{}{}
		key := fmt.Sprintf("%s@%d", id, detail.Template.Version)
		saved, exists := history[key]
		if !exists || saved.Template != detail.Template || saved.Generation != detail.Generation || !saved.SavedAt.Equal(detail.SavedAt) {
			return fmt.Errorf("current template %s is not an immutable history revision", key)
		}
		if detail.Template.Version != versions[id] {
			return fmt.Errorf("current template %s is not its latest revision", id)
		}
	}
	return nil
}

func findRevision(disk repositoryDisk, id string, version int64) (TemplateDetail, bool) {
	for _, detail := range disk.History {
		if detail.Template.ID == id && detail.Template.Version == version {
			return detail, true
		}
	}
	return TemplateDetail{}, false
}

func findCurrent(disk repositoryDisk, id string) (TemplateDetail, bool) {
	for _, detail := range disk.Templates {
		if detail.Template.ID == id {
			return detail, true
		}
	}
	return TemplateDetail{}, false
}

func revisionNotFound(id string, version int64) error {
	return fmt.Errorf("%w: %s@%d", ErrTemplateNotFound, id, version)
}

func (r *Repository) persistLocked(next repositoryDisk) error {
	normalizeRepositoryDisk(&next)
	if err := validateRepositoryDisk(next); err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(r.path, append(data, '\n'), 0o600); err != nil {
		return err
	}
	r.disk = next
	return nil
}

func (r *Repository) Summaries(query string, page, pageSize int) (TemplatePage, error) {
	if page < 1 {
		return TemplatePage{}, errors.New("template page must be at least 1")
	}
	if pageSize == 0 {
		pageSize = 20
	}
	if pageSize < 1 || pageSize > 100 {
		return TemplatePage{}, errors.New("template page_size must be between 1 and 100")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	query = strings.ToLower(strings.TrimSpace(query))
	matches := make([]TemplateSummary, 0, len(r.disk.Templates))
	for _, detail := range r.disk.Templates {
		if query != "" && !strings.Contains(strings.ToLower(detail.Template.ID), query) &&
			!strings.Contains(strings.ToLower(detail.Template.Name), query) {
			continue
		}
		matches = append(matches, TemplateSummary{
			ID: detail.Template.ID, Version: detail.Template.Version,
			Name: detail.Template.Name, SavedAt: detail.SavedAt,
		})
	}
	result := TemplatePage{Templates: make([]TemplateSummary, 0), Total: len(matches), Page: page, PageSize: pageSize}
	if page > 1 && page-1 > len(matches)/pageSize {
		return result, nil
	}
	start := (page - 1) * pageSize
	if start >= len(matches) {
		return result, nil
	}
	end := start + pageSize
	if end > len(matches) {
		end = len(matches)
	}
	result.Templates = append(result.Templates, matches[start:end]...)
	return result, nil
}

func (r *Repository) Detail(id string, version int64) (TemplateDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	detail, exists := findRevision(r.disk, id, version)
	if !exists {
		return TemplateDetail{}, revisionNotFound(id, version)
	}
	return detail, nil
}

func inputFromDetail(detail TemplateDetail) TemplateInput {
	return TemplateInput{
		ID: detail.Template.ID, Name: detail.Template.Name,
		VisualRequirement: detail.Template.VisualRequirement,
		CameraRequirement: detail.Template.CameraRequirement,
		DialogueText:      detail.Template.DialogueText, Generation: detail.Generation,
	}
}

func idKnown(disk repositoryDisk, id string) bool {
	for _, detail := range disk.History {
		if detail.Template.ID == id {
			return true
		}
	}
	return false
}

func (r *Repository) createLocked(input TemplateInput) (TemplateDetail, error) {
	if idKnown(r.disk, input.ID) {
		return TemplateDetail{}, fmt.Errorf("%w: %s", ErrTemplateExists, input.ID)
	}
	if err := input.Generation.ValidateWithin(r.generationPolicy()); err != nil {
		return TemplateDetail{}, err
	}
	detail := input.withVersion(1)
	detail.SavedAt = r.now().UTC()
	if err := validateDetail(detail); err != nil {
		return TemplateDetail{}, err
	}
	next := cloneRepositoryDisk(r.disk)
	next.Templates = append(next.Templates, detail)
	next.History = append(next.History, detail)
	if err := r.persistLocked(next); err != nil {
		return TemplateDetail{}, err
	}
	return detail, nil
}

func (r *Repository) Create(input TemplateInput) (TemplateDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.createLocked(input)
}

func (r *Repository) updateCurrentLocked(current TemplateDetail, input TemplateInput) (TemplateDetail, error) {
	if input.ID != "" && input.ID != current.Template.ID {
		return TemplateDetail{}, errors.New("template id cannot be changed by an edit")
	}
	input.ID = current.Template.ID
	if current.Template.Version == math.MaxInt64 {
		return TemplateDetail{}, errors.New("template version is exhausted")
	}
	if err := input.Generation.ValidateWithin(r.generationPolicy()); err != nil {
		return TemplateDetail{}, err
	}
	detail := input.withVersion(current.Template.Version + 1)
	detail.SavedAt = r.now().UTC()
	if err := validateDetail(detail); err != nil {
		return TemplateDetail{}, err
	}
	next := cloneRepositoryDisk(r.disk)
	for index := range next.Templates {
		if next.Templates[index].Template.ID == input.ID {
			next.Templates[index] = detail
			break
		}
	}
	next.History = append(next.History, detail)
	if err := r.persistLocked(next); err != nil {
		return TemplateDetail{}, err
	}
	return detail, nil
}

func (r *Repository) Update(id string, input TemplateInput) (TemplateDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, exists := findCurrent(r.disk, id)
	if !exists {
		return TemplateDetail{}, revisionNotFound(id, 0)
	}
	return r.updateCurrentLocked(current, input)
}

func (r *Repository) SaveGeneration(id string, generation DevelopmentGenerationConfig) (TemplateDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, exists := findCurrent(r.disk, id)
	if !exists {
		return TemplateDetail{}, revisionNotFound(id, 0)
	}
	input := inputFromDetail(current)
	input.Generation = generation
	return r.updateCurrentLocked(current, input)
}

func (r *Repository) Delete(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := findCurrent(r.disk, id); !exists {
		return revisionNotFound(id, 0)
	}
	next := cloneRepositoryDisk(r.disk)
	kept := next.Templates[:0]
	for _, detail := range next.Templates {
		if detail.Template.ID != id {
			kept = append(kept, detail)
		}
	}
	next.Templates = kept
	return r.persistLocked(next)
}

func (r *Repository) History(id string) ([]HistorySummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !idKnown(r.disk, id) {
		return nil, revisionNotFound(id, 0)
	}
	history := make([]HistorySummary, 0)
	for _, detail := range r.disk.History {
		if detail.Template.ID == id {
			history = append(history, HistorySummary{
				ID: id, Version: detail.Template.Version, Name: detail.Template.Name, SavedAt: detail.SavedAt,
			})
		}
	}
	sort.Slice(history, func(i, j int) bool { return history[i].Version > history[j].Version })
	return history, nil
}

// DiffSnapshots returns both complete immutable sides needed by a JSON or field diff.
func (r *Repository) DiffSnapshots(id string, fromVersion, toVersion int64) (TemplateDetail, TemplateDetail, error) {
	from, err := r.Detail(id, fromVersion)
	if err != nil {
		return TemplateDetail{}, TemplateDetail{}, err
	}
	to, err := r.Detail(id, toVersion)
	if err != nil {
		return TemplateDetail{}, TemplateDetail{}, err
	}
	return from, to, nil
}

func (r *Repository) DetailJSON(id string, version int64) ([]byte, error) {
	detail, err := r.Detail(id, version)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(detail, "", "  ")
}

func (r *Repository) Duplicate(id, newID string) (TemplateDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, exists := findCurrent(r.disk, id)
	if !exists {
		return TemplateDetail{}, revisionNotFound(id, 0)
	}
	input := inputFromDetail(current)
	input.ID = newID
	return r.createLocked(input)
}

func (r *Repository) DuplicateVersion(id string, version int64, newID string) (TemplateDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	detail, exists := findRevision(r.disk, id, version)
	if !exists {
		return TemplateDetail{}, revisionNotFound(id, version)
	}
	input := inputFromDetail(detail)
	input.ID = newID
	return r.createLocked(input)
}

// Rollback copies an old revision into a newly appended current revision; it
// never rewrites or moves the existing history entries.
func (r *Repository) Rollback(id string, version int64) (TemplateDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	current, exists := findCurrent(r.disk, id)
	if !exists {
		return TemplateDetail{}, revisionNotFound(id, 0)
	}
	old, exists := findRevision(r.disk, id, version)
	if !exists {
		return TemplateDetail{}, revisionNotFound(id, version)
	}
	return r.updateCurrentLocked(current, inputFromDetail(old))
}

const templateExportSchemaVersion = 1

type templateExport struct {
	SchemaVersion int                         `json:"schema_version"`
	Template      contracts.TextTemplate      `json:"template"`
	Generation    DevelopmentGenerationConfig `json:"generation"`
}

func decodeTemplateExport(data []byte) (templateExport, error) {
	var exported templateExport
	if err := decodeRepositoryValue(data, "template export", &exported, "schema_version", "template", "generation"); err != nil {
		return exported, err
	}
	if exported.SchemaVersion != templateExportSchemaVersion {
		return templateExport{}, fmt.Errorf("unsupported template export schema %d", exported.SchemaVersion)
	}
	if err := exported.Template.Validate(); err != nil {
		return templateExport{}, err
	}
	if err := exported.Generation.Validate(); err != nil {
		return templateExport{}, err
	}
	return exported, nil
}

func (r *Repository) Export(id string, version int64) ([]byte, error) {
	detail, err := r.Detail(id, version)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(templateExport{
		SchemaVersion: templateExportSchemaVersion, Template: detail.Template, Generation: detail.Generation,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func (r *Repository) Import(data []byte) (TemplateDetail, error) {
	exported, err := decodeTemplateExport(data)
	if err != nil {
		return TemplateDetail{}, err
	}
	return r.Create(TemplateInput{
		ID: exported.Template.ID, Name: exported.Template.Name,
		VisualRequirement: exported.Template.VisualRequirement,
		CameraRequirement: exported.Template.CameraRequirement,
		DialogueText:      exported.Template.DialogueText, Generation: exported.Generation,
	})
}

// Paste creates a v1 template under a new ID from exported clipboard JSON.
func (r *Repository) Paste(data []byte, newID string) (TemplateDetail, error) {
	exported, err := decodeTemplateExport(data)
	if err != nil {
		return TemplateDetail{}, err
	}
	return r.Create(TemplateInput{
		ID: newID, Name: exported.Template.Name,
		VisualRequirement: exported.Template.VisualRequirement,
		CameraRequirement: exported.Template.CameraRequirement,
		DialogueText:      exported.Template.DialogueText, Generation: exported.Generation,
	})
}

// Snapshot implements v3engine.DevelopmentCatalog. The configuration JSON and
// template always come from the same immutable revision, including after delete.
func (r *Repository) Snapshot(id string, version int64) (v3engine.DevelopmentSnapshot, error) {
	detail, err := r.Detail(id, version)
	if err != nil {
		return v3engine.DevelopmentSnapshot{}, err
	}
	config, err := json.Marshal(detail.Generation)
	if err != nil {
		return v3engine.DevelopmentSnapshot{}, err
	}
	return v3engine.DevelopmentSnapshot{
		Template: detail.Template, Config: json.RawMessage(config), AutoDownload: detail.Generation.AutoDownload,
	}, nil
}
