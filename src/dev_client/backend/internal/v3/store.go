package v3

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fengshen-slicer/generation_server/contracts"
)

const (
	JobStoreSchemaVersion = 2

	PhaseImageUpload        = "image_upload"
	PhasePortraitValidation = "portrait_validation"
	PhaseTextRefinement     = "text_refinement"
	PhaseVideoGeneration    = "video_generation"
	PhaseLocalDownload      = "local_download"
)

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
	ID              string                       `json:"id"`
	Name            string                       `json:"name"`
	ImagePath       string                       `json:"image_path"`
	Input           contracts.PortraitVideoInput `json:"input"`
	Template        contracts.TemplateSnapshot   `json:"template"`
	Config          Config                       `json:"config"`
	Refinement      *contracts.RefinementResult  `json:"refinement,omitempty"`
	Status          contracts.JobStatus          `json:"status"`
	Phase           string                       `json:"phase"`
	Stage           string                       `json:"stage"`
	OfflineFake     bool                         `json:"offline_fake"`
	SubmissionState contracts.SubmissionState    `json:"submission_state"`
	ProviderRef     string                       `json:"provider_ref,omitempty"`
	SubmitAttempts  int                          `json:"submit_attempts"`
	PollAttempts    int                          `json:"poll_attempts"`
	Artifacts       []ArtifactRecord             `json:"artifacts"`
	CancelRequested bool                         `json:"cancel_requested"`
	CancelOutcome   string                       `json:"cancel_outcome,omitempty"`
	CancelError     *contracts.JobError          `json:"cancel_error,omitempty"`
	LastError       *contracts.JobError          `json:"last_error,omitempty"`
	CreatedAt       time.Time                    `json:"created_at"`
	UpdatedAt       time.Time                    `json:"updated_at"`
}

type CreateJobRequest struct {
	Name            string `json:"name"`
	ImagePath       string `json:"image_path"`
	TemplateID      string `json:"template_id"`
	TemplateVersion int64  `json:"template_version"`
	Resolution      string `json:"resolution"`
	DurationSeconds int    `json:"duration_seconds"`
	Ratio           string `json:"ratio"`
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
			if err := validateStoredJob(job); err != nil {
				return nil, err
			}
			if _, exists := s.jobs[job.ID]; exists {
				return nil, errors.New("V3 job store contains a duplicate job")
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
			job.Stage = "进程重启后需要人工核对；未重新提交离线 fake 任务"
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

func validPhase(phase string) bool {
	switch phase {
	case PhaseImageUpload, PhasePortraitValidation, PhaseTextRefinement, PhaseVideoGeneration, PhaseLocalDownload:
		return true
	default:
		return false
	}
}

func validateStoredJob(job *Job) error {
	if job == nil || !contracts.ValidIdentifier(job.ID) || !job.Status.Valid() {
		return errors.New("V3 job store contains an invalid job")
	}
	if !job.OfflineFake || !validPhase(job.Phase) || job.ImagePath == "" || strings.ContainsRune(job.ImagePath, '\x00') {
		return errors.New("V3 job store contains an invalid offline image job")
	}
	if err := job.Config.Validate(); err != nil {
		return fmt.Errorf("job %s has an invalid configuration snapshot: %w", job.ID, err)
	}
	if err := job.Input.Validate(); err != nil {
		return fmt.Errorf("job %s has invalid portrait input: %w", job.ID, err)
	}
	if err := job.Template.Validate(); err != nil {
		return fmt.Errorf("job %s has an invalid template snapshot: %w", job.ID, err)
	}
	if job.Input.TemplateID != job.Template.ID || job.Input.TemplateVersion != job.Template.Version {
		return errors.New("V3 job input and template snapshot do not match")
	}
	configured, err := job.Config.Template(job.Template.ID, job.Template.Version)
	if err != nil || configured != job.Template {
		return errors.New("V3 job template snapshot is not present in its configuration")
	}
	if job.Refinement != nil {
		if err := job.Refinement.ValidateForTemplate(job.Template); err != nil {
			return fmt.Errorf("job %s has an invalid refinement: %w", job.ID, err)
		}
	}
	return nil
}

func (s *JobStore) Path() string { return s.path }

func cloneJob(job *Job) *Job {
	if job == nil {
		return nil
	}
	copy := *job
	copy.Config.Templates = append([]contracts.TextTemplate(nil), job.Config.Templates...)
	copy.Artifacts = append([]ArtifactRecord(nil), job.Artifacts...)
	if job.Refinement != nil {
		value := *job.Refinement
		copy.Refinement = &value
	}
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

func inspectLocalImage(path string, maxBytes int64) (string, error) {
	if path == "" || path == "-" || strings.ContainsRune(path, '\x00') {
		return "", errors.New("a local PNG or JPEG image is required")
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg":
	default:
		return "", errors.New("image file extension must be .png, .jpg or .jpeg")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open local image: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", errors.New("image is not a non-empty regular file")
	}
	if info.Size() > maxBytes {
		return "", fmt.Errorf("image exceeds the %d byte local policy", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) != info.Size() || int64(len(data)) > maxBytes {
		return "", errors.New("image changed or exceeded policy while being read")
	}
	decoded, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || decoded.Width <= 0 || decoded.Height <= 0 || (format != "png" && format != "jpeg") {
		return "", errors.New("image is not a decodable PNG or JPEG")
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func validateCreateRequest(req CreateJobRequest, cfg Config) (contracts.TemplateSnapshot, string, error) {
	if len(req.Name) > 256 || strings.ContainsRune(req.Name, '\x00') {
		return contracts.TemplateSnapshot{}, "", errors.New("name is too long or contains NUL")
	}
	absolute, err := filepath.Abs(req.ImagePath)
	if err != nil {
		return contracts.TemplateSnapshot{}, "", err
	}
	req.ImagePath = absolute
	sha, err := inspectLocalImage(req.ImagePath, cfg.Render.MaxImageBytes)
	if err != nil {
		return contracts.TemplateSnapshot{}, "", err
	}
	template, err := cfg.Template(req.TemplateID, req.TemplateVersion)
	if err != nil {
		return contracts.TemplateSnapshot{}, "", err
	}
	return template, sha, nil
}

func (s *JobStore) Create(req CreateJobRequest, cfg Config) (*Job, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(req.ImagePath)
	if err != nil {
		return nil, err
	}
	req.ImagePath = absolute
	req.Name = strings.TrimSpace(req.Name)
	template, sha, err := validateCreateRequest(req, cfg)
	if err != nil {
		return nil, err
	}
	id, err := newJobID()
	if err != nil {
		return nil, err
	}
	input := contracts.PortraitVideoInput{
		Image:      contracts.ImageRef{ImageID: id + "-image", SHA256: sha},
		TemplateID: req.TemplateID, TemplateVersion: req.TemplateVersion,
		Resolution: req.Resolution, DurationSeconds: req.DurationSeconds, Ratio: req.Ratio,
	}
	if err := input.Validate(); err != nil {
		return nil, err
	}
	now := s.now().UTC()
	name := req.Name
	if name == "" {
		name = "离线 V3 正脸视频实验"
	}
	cfg.Templates = append([]contracts.TextTemplate(nil), cfg.Templates...)
	job := &Job{
		ID: id, Name: name, ImagePath: req.ImagePath, Input: input, Template: template, Config: cfg,
		Status: contracts.JobQueued, Phase: PhaseImageUpload, Stage: "等待离线 fake 图片复核",
		OfflineFake: true, SubmissionState: contracts.SubmissionNone,
		Artifacts: make([]ArtifactRecord, 0), CreatedAt: now, UpdatedAt: now,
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
