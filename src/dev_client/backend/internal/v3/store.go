package v3

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

const JobStoreSchemaVersion = 1

// LocalMaterial is a development-client input. Path is never copied into a
// SlicePlan or provider input; only the local renderer receives it as an argv.
type LocalMaterial struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	DurationMS int64  `json:"duration_ms"`
}

// ArtifactRecord describes both the provider artifact and its local delivery.
// All paths are generated below the independent V3 data root.
type ArtifactRecord struct {
	ID             string                 `json:"id"`
	Kind           contracts.ArtifactKind `json:"kind"`
	SchemaVersion  int                    `json:"schema_version"`
	Size           int64                  `json:"size"`
	SHA256         string                 `json:"sha256"`
	SourcePath     string                 `json:"source_path"`
	DeliveryPath   string                 `json:"delivery_path"`
	DeliverySize   int64                  `json:"delivery_size"`
	DeliverySHA256 string                 `json:"delivery_sha256"`
}

type Job struct {
	ID              string                    `json:"id"`
	Name            string                    `json:"name"`
	Prompt          string                    `json:"prompt"`
	Materials       []LocalMaterial           `json:"materials"`
	Config          Config                    `json:"config"`
	Status          contracts.JobStatus       `json:"status"`
	Stage           string                    `json:"stage"`
	SubmissionState contracts.SubmissionState `json:"submission_state"`
	ProviderRef     string                    `json:"provider_ref,omitempty"`
	SubmitAttempts  int                       `json:"submit_attempts"`
	PollAttempts    int                       `json:"poll_attempts"`
	Artifacts       []ArtifactRecord          `json:"artifacts"`
	CancelRequested bool                      `json:"cancel_requested"`
	CancelOutcome   string                    `json:"cancel_outcome,omitempty"`
	CancelError     *contracts.JobError       `json:"cancel_error,omitempty"`
	LastError       *contracts.JobError       `json:"last_error,omitempty"`
	CreatedAt       time.Time                 `json:"created_at"`
	UpdatedAt       time.Time                 `json:"updated_at"`
}

type CreateJobRequest struct {
	Name      string          `json:"name"`
	Prompt    string          `json:"prompt"`
	Materials []LocalMaterial `json:"materials"`
}

type jobDisk struct {
	SchemaVersion int    `json:"schema_version"`
	Jobs          []*Job `json:"jobs"`
}

// JobStore owns only the independent V3 jobs.json file. It has no knowledge of
// the V2 config.json, tasks.db or workspace and never repairs an invalid file.
type JobStore struct {
	mu          sync.Mutex
	path        string
	jobs        map[string]*Job
	now         func() time.Time
	persistHook func() error
}

func OpenJobStore(path string) (*JobStore, error) {
	s := &JobStore{path: path, jobs: make(map[string]*Job), now: time.Now}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var disk jobDisk
		if err := decoder.Decode(&disk); err != nil {
			return nil, fmt.Errorf("invalid independent V3 job store: %w", err)
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			return nil, errors.New("V3 job store must contain one JSON value")
		}
		if disk.SchemaVersion != JobStoreSchemaVersion {
			return nil, fmt.Errorf("unsupported V3 job store schema %d", disk.SchemaVersion)
		}
		for _, job := range disk.Jobs {
			if job == nil || !contracts.ValidIdentifier(job.ID) || !job.Status.Valid() {
				return nil, errors.New("V3 job store contains an invalid job")
			}
			if _, exists := s.jobs[job.ID]; exists {
				return nil, errors.New("V3 job store contains a duplicate job")
			}
			if err := job.Config.Validate(); err != nil {
				return nil, fmt.Errorf("job %s has an invalid configuration snapshot: %w", job.ID, err)
			}
			s.jobs[job.ID] = job
		}
	}
	changed := false
	for _, job := range s.jobs {
		if job.Status.Active() {
			if job.Status == contracts.JobQueued {
				continue
			}
			job.Status = contracts.JobNeedsReview
			job.Stage = "进程重启后需要人工核对；未重新提交 fake 任务"
			job.SubmissionState = contracts.SubmissionUnknown
			job.LastError = &contracts.JobError{Code: string(contracts.CodeSubmitUnknown), Message: "local process restarted while the fake job was active"}
			job.UpdatedAt = s.now().UTC()
			changed = true
		}
	}
	if changed {
		if err := s.persistLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *JobStore) Path() string { return s.path }

func cloneJob(job *Job) *Job {
	if job == nil {
		return nil
	}
	copy := *job
	copy.Materials = append([]LocalMaterial(nil), job.Materials...)
	copy.Artifacts = append([]ArtifactRecord(nil), job.Artifacts...)
	if job.LastError != nil {
		value := *job.LastError
		copy.LastError = &value
	}
	if job.CancelError != nil {
		value := *job.CancelError
		copy.CancelError = &value
	}
	return &copy
}

func (s *JobStore) persistLocked() error {
	if s.persistHook != nil {
		if err := s.persistHook(); err != nil {
			return err
		}
	}
	list := make([]*Job, 0, len(s.jobs))
	for _, job := range s.jobs {
		list = append(list, job)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	data, err := json.MarshalIndent(jobDisk{SchemaVersion: JobStoreSchemaVersion, Jobs: list}, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(s.path, append(data, '\n'), 0o600)
}

func newJobID() (string, error) {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return "dev-" + hex.EncodeToString(value[:]), nil
}

func validateCreateRequest(req CreateJobRequest, cfg Config) error {
	if len(req.Prompt) == 0 || len(req.Prompt) > 4096 || strings.ContainsRune(req.Prompt, '\x00') {
		return errors.New("prompt is required, at most 4096 bytes and must not contain NUL")
	}
	if len(req.Name) > 256 || strings.ContainsRune(req.Name, '\x00') {
		return errors.New("name is too long or contains NUL")
	}
	if len(req.Materials) > cfg.Render.MaxMaterials {
		return errors.New("material count exceeds the V3 policy")
	}
	if cfg.Fake.ArtifactKind == string(contracts.ArtifactSlicePlan) && len(req.Materials) == 0 {
		return errors.New("slice_plan experiments require at least one local material")
	}
	seen := make(map[string]struct{}, len(req.Materials))
	for _, material := range req.Materials {
		if !contracts.ValidIdentifier(material.ID) {
			return fmt.Errorf("invalid local material id %q", material.ID)
		}
		if _, ok := seen[material.ID]; ok {
			return fmt.Errorf("duplicate local material %q", material.ID)
		}
		seen[material.ID] = struct{}{}
		if material.Path == "" || material.Path == "-" || strings.ContainsRune(material.Path, '\x00') {
			return fmt.Errorf("material %q needs a local file", material.ID)
		}
		if material.DurationMS < 0 || material.DurationMS > cfg.Render.MaxSourceDurationMS {
			return fmt.Errorf("material %q duration hint is outside policy", material.ID)
		}
		info, err := os.Stat(material.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			return fmt.Errorf("material %q is not a readable regular file", material.ID)
		}
		if material.Size != 0 && material.Size != info.Size() {
			return fmt.Errorf("material %q size changed before submission", material.ID)
		}
	}
	return nil
}

func (s *JobStore) Create(req CreateJobRequest, cfg Config) (*Job, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := validateCreateRequest(req, cfg); err != nil {
		return nil, err
	}
	id, err := newJobID()
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "离线 V3 实验"
	}
	job := &Job{
		ID: id, Name: name, Prompt: req.Prompt,
		Materials: append([]LocalMaterial(nil), req.Materials...), Config: cfg,
		Status: contracts.JobQueued, Stage: "等待本地提交",
		SubmissionState: contracts.SubmissionNone,
		Artifacts:       make([]ArtifactRecord, 0), CreatedAt: now, UpdatedAt: now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[id] = job
	if err := s.persistLocked(); err != nil {
		delete(s.jobs, id)
		return nil, err
	}
	return cloneJob(job), nil
}

func (s *JobStore) Get(id string) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.jobs[id]
	if job == nil {
		return nil, os.ErrNotExist
	}
	return cloneJob(job), nil
}

func (s *JobStore) List() []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := make([]*Job, 0, len(s.jobs))
	for _, job := range s.jobs {
		list = append(list, cloneJob(job))
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID > list[j].ID
		}
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})
	return list
}

func (s *JobStore) Update(id string, update func(*Job) error) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.jobs[id]
	if job == nil {
		return nil, os.ErrNotExist
	}
	before := cloneJob(job)
	if err := update(job); err != nil {
		s.jobs[id] = before
		return nil, err
	}
	job.UpdatedAt = s.now().UTC()
	if err := s.persistLocked(); err != nil {
		s.jobs[id] = before
		return nil, err
	}
	return cloneJob(job), nil
}

func normalizedJobError(err error) *contracts.JobError {
	normalized := contracts.NormalizeError(err)
	return &contracts.JobError{Code: string(normalized.Code), Message: normalized.Message}
}

func (s *JobStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.jobs[id]
	if job == nil {
		return os.ErrNotExist
	}
	if job.Status.Active() {
		return errors.New("active V3 jobs cannot be deleted")
	}
	delete(s.jobs, id)
	if err := s.persistLocked(); err != nil {
		s.jobs[id] = job
		return err
	}
	return nil
}

func DataPaths(root string) (configPath, jobsPath, artifactsRoot string) {
	return filepath.Join(root, "config.json"), filepath.Join(root, "jobs.json"), filepath.Join(root, "artifacts")
}
