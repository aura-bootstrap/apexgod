// Package v3store persists only generic V3 generation jobs. It has no V2 schema,
// migration, configuration, media-algorithm, or data-root dependency.
package v3store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/engine/internal/dev/cardkey"
	"fengshen-slicer/engine/internal/dev/generationapi"

	_ "modernc.org/sqlite"
)

const (
	DefaultFilename = "v3_jobs.db"
	ArtifactPending = "pending"
	ArtifactReady   = "ready"
	ArtifactWorking = "delivering"
	ArtifactDone    = "delivered"
	ArtifactFailed  = "failed"
	ImageUploading  = "uploading"
	ImageUploaded   = "uploaded"
	ImageValidated  = "validated"
	ImageLegacy     = "legacy"
)

var (
	ErrNotFound  = errors.New("V3 job or artifact not found")
	ErrOwnership = errors.New("V3 job or artifact ownership mismatch")
	ErrIntegrity = errors.New("V3 persisted metadata failed integrity checks")
)

type Artifact struct {
	ID            string                 `json:"id"`
	Kind          contracts.ArtifactKind `json:"kind"`
	SchemaVersion int                    `json:"schema_version"`
	Size          int64                  `json:"size"`
	SHA256        string                 `json:"sha256"`
	ExpiresAt     time.Time              `json:"expires_at"`
	State         string                 `json:"state"`
	CachePath     string                 `json:"-"`
	DeliveryPath  string                 `json:"delivery_path,omitempty"`
	DeliverySize  int64                  `json:"delivery_size,omitempty"`
	DeliverySHA   string                 `json:"delivery_sha256,omitempty"`
	Error         string                 `json:"error,omitempty"`
}

func (a Artifact) View() contracts.ArtifactView {
	return contracts.ArtifactView{
		ID: a.ID, Kind: a.Kind, SchemaVersion: a.SchemaVersion, Size: a.Size,
		SHA256: a.SHA256, ExpiresAt: a.ExpiresAt,
	}
}

type Job struct {
	Sequence            int64                        `json:"sequence"`
	ID                  string                       `json:"id"`
	RemoteID            string                       `json:"job_id,omitempty"`
	Name                string                       `json:"name"`
	Status              contracts.JobStatus          `json:"status"`
	RemoteStatus        contracts.JobStatus          `json:"remote_status,omitempty"`
	ConfigRef           contracts.ConfigRef          `json:"config_ref"`
	Input               contracts.PortraitVideoInput `json:"input"`
	LocalImagePath      string                       `json:"local_image_path"`
	ImageSize           int64                        `json:"image_size"`
	ImageState          string                       `json:"image_state"`
	ImageExpiresAt      time.Time                    `json:"image_expires_at,omitempty"`
	TemplateHash        string                       `json:"template_hash"`
	DevelopmentTemplate *contracts.TextTemplate      `json:"development_template,omitempty"`
	DevelopmentConfig   json.RawMessage              `json:"development_config,omitempty"`
	OutputDir           string                       `json:"output_dir"`
	OutputResolution    string                       `json:"output_resolution"`
	Artifacts           []Artifact                   `json:"artifacts"`
	RunRequested        bool                         `json:"run_requested"`
	AutoDownload        bool                         `json:"auto_download"`
	DownloadRequested   bool                         `json:"download_requested,omitempty"`
	CreateUnknown       bool                         `json:"create_unknown,omitempty"`
	LastError           *contracts.JobError          `json:"last_error,omitempty"`
	CreatedAt           time.Time                    `json:"created_at"`
	UpdatedAt           time.Time                    `json:"updated_at"`
	RemoteCreatedAt     time.Time                    `json:"remote_created_at,omitempty"`

	idempotencyKey  string
	plannedRemoteID string
	hasToken        bool
}

type CreateParams struct {
	Name                string
	Input               contracts.PortraitVideoInput
	LocalImagePath      string
	ImageSize           int64
	TemplateHash        string
	DevelopmentTemplate *contracts.TextTemplate
	DevelopmentConfig   json.RawMessage
	OutputDir           string
	OutputResolution    string
	ConfigRef           contracts.ConfigRef
	RunRequested        bool
	AutoDownload        bool
}

type developmentSnapshot struct {
	Template contracts.TextTemplate `json:"template"`
	Config   json.RawMessage        `json:"config"`
}

type Options struct {
	Root      string
	Filename  string
	Protect   func([]byte) ([]byte, error)
	Unprotect func([]byte) ([]byte, error)
	Now       func() time.Time
}

type Store struct {
	db        *sql.DB
	root      string
	filename  string
	protect   func([]byte) ([]byte, error)
	unprotect func([]byte) ([]byte, error)
	now       func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS jobs(
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  remote_id TEXT NOT NULL DEFAULT '',
  planned_remote_id TEXT NOT NULL DEFAULT '',
  idempotency_key TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  input_json TEXT NOT NULL,
  materials_json TEXT NOT NULL,
  local_image_path TEXT NOT NULL DEFAULT '',
  image_size INTEGER NOT NULL DEFAULT 0,
  image_state TEXT NOT NULL DEFAULT '',
  image_expires_at TEXT NOT NULL DEFAULT '',
  template_hash TEXT NOT NULL DEFAULT '',
  output_dir TEXT NOT NULL,
  output_resolution TEXT NOT NULL DEFAULT 'original',
  track TEXT NOT NULL,
  param_version INTEGER NOT NULL,
  contract_version INTEGER NOT NULL,
  status TEXT NOT NULL,
  remote_status TEXT NOT NULL DEFAULT '',
  create_unknown INTEGER NOT NULL DEFAULT 0,
  run_requested INTEGER NOT NULL DEFAULT 0,
  auto_download INTEGER NOT NULL DEFAULT 1,
  download_requested INTEGER NOT NULL DEFAULT 0,
  token_dpapi BLOB,
  last_error_code TEXT NOT NULL DEFAULT '',
  last_error_message TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  remote_created_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS artifacts(
  job_id TEXT NOT NULL,
  artifact_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  schema_version INTEGER NOT NULL,
  size INTEGER NOT NULL,
  sha256 TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  state TEXT NOT NULL,
  cache_path TEXT NOT NULL DEFAULT '',
  delivery_path TEXT NOT NULL DEFAULT '',
  delivery_size INTEGER NOT NULL DEFAULT 0,
  delivery_sha256 TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY(job_id, artifact_id),
  FOREIGN KEY(job_id) REFERENCES jobs(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS jobs_recovery ON jobs(status, create_unknown);
`

func Open(options Options) (*Store, error) {
	root := strings.TrimSpace(options.Root)
	if root == "" {
		return nil, errors.New("V3 data root is required")
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	filename := options.Filename
	if filename == "" {
		filename = DefaultFilename
	}
	if filename == "." || filename == ".." || filepath.Base(filename) != filename || filename == "tasks.db" || filename == "batches.db" {
		return nil, errors.New("V3 database filename must be independent and path-free")
	}
	if err := os.MkdirAll(absoluteRoot, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(absoluteRoot, "work"), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(absoluteRoot, filename))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	closeOnError := func(err error) (*Store, error) { _ = db.Close(); return nil, err }
	if _, err := db.Exec(`PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL; PRAGMA busy_timeout=5000;`); err != nil {
		return closeOnError(err)
	}
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return closeOnError(err)
	}
	if version < 0 || version > 7 {
		return closeOnError(fmt.Errorf("unsupported V3 store schema %d", version))
	}
	tx, err := db.Begin()
	if err != nil {
		return closeOnError(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return closeOnError(err)
	}
	if version == 1 {
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN run_requested INTEGER NOT NULL DEFAULT 0`); err != nil {
			return closeOnError(err)
		}
		if _, err := tx.Exec(`UPDATE jobs SET run_requested=1 WHERE remote_id<>''`); err != nil {
			return closeOnError(err)
		}
	}
	if version == 1 || version == 2 {
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN planned_remote_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return closeOnError(err)
		}
	}
	if version < 3 {
		if _, err := tx.Exec(`UPDATE jobs SET planned_remote_id=remote_id WHERE planned_remote_id='' AND remote_id<>''`); err != nil {
			return closeOnError(err)
		}
	}
	if version > 0 && version < 4 {
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN auto_download INTEGER NOT NULL DEFAULT 1`); err != nil {
			return closeOnError(err)
		}
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN download_requested INTEGER NOT NULL DEFAULT 0`); err != nil {
			return closeOnError(err)
		}
	}
	if version > 0 && version < 5 {
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN local_image_path TEXT NOT NULL DEFAULT ''`); err != nil {
			return closeOnError(err)
		}
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN image_size INTEGER NOT NULL DEFAULT 0`); err != nil {
			return closeOnError(err)
		}
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN image_state TEXT NOT NULL DEFAULT ''`); err != nil {
			return closeOnError(err)
		}
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN template_hash TEXT NOT NULL DEFAULT ''`); err != nil {
			return closeOnError(err)
		}
		legacyInput := `{"image":{"image_id":"","sha256":""},"template_id":"","template_version":0,"resolution":"768P","duration_seconds":4,"ratio":"16:9"}`
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.Exec(`UPDATE jobs SET input_json=?,image_state=?,updated_at=?`, legacyInput, ImageLegacy, now); err != nil {
			return closeOnError(err)
		}
		if _, err := tx.Exec(`UPDATE jobs SET status=?,run_requested=0,last_error_code=?,last_error_message=?,updated_at=?
		  WHERE remote_id='' AND create_unknown=0`, contracts.JobFailed, string(contracts.CodeUnsupported),
			"旧版 V3 纯文本任务不能按截图模板契约恢复", now); err != nil {
			return closeOnError(err)
		}
	}
	if version > 0 && version < 6 {
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN image_expires_at TEXT NOT NULL DEFAULT ''`); err != nil {
			return closeOnError(err)
		}
		if _, err := tx.Exec(`UPDATE jobs SET image_state=? WHERE image_state=? AND remote_id=''`, ImageUploaded, ImageValidated); err != nil {
			return closeOnError(err)
		}
	}
	if version > 0 && version < 7 {
		if _, err := tx.Exec(`ALTER TABLE jobs ADD COLUMN output_resolution TEXT NOT NULL DEFAULT 'original'`); err != nil {
			return closeOnError(err)
		}
	}
	if version != 7 {
		if _, err := tx.Exec(`PRAGMA user_version=7`); err != nil {
			return closeOnError(err)
		}
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS jobs_run_recovery ON jobs(run_requested,status,create_unknown)`); err != nil {
		return closeOnError(err)
	}
	if err := tx.Commit(); err != nil {
		return closeOnError(err)
	}
	protect, unprotect := options.Protect, options.Unprotect
	if protect == nil {
		protect = cardkey.ProtectV3Secret
	}
	if unprotect == nil {
		unprotect = cardkey.UnprotectV3Secret
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	_ = os.Chmod(filepath.Join(absoluteRoot, filename), 0o600)
	return &Store{db: db, root: absoluteRoot, filename: filename, protect: protect, unprotect: unprotect, now: now}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
func (s *Store) Root() string     { return s.root }
func (s *Store) WorkRoot() string { return filepath.Join(s.root, "work") }
func (s *Store) DBPath() string   { return filepath.Join(s.root, s.filename) }

func randomBytes(size int) ([]byte, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return nil, err
	}
	return value, nil
}

func validDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32 && value == strings.ToLower(value)
}

func validatePortraitDraft(input contracts.PortraitVideoInput) error {
	if input.Image.ImageID != "" || !validDigest(input.Image.SHA256) {
		return errors.New("V3 draft image identity or SHA-256 is invalid")
	}
	candidate := input
	candidate.Image.ImageID = "local-draft"
	return candidate.Validate()
}

func validOutputResolution(value string) bool {
	switch value {
	case "original", "720P", "1080P", "2K", "4K":
		return true
	default:
		return false
	}
}

func validateLocal(params CreateParams) error {
	if params.DevelopmentTemplate == nil {
		if err := params.ConfigRef.Validate(); err != nil {
			return err
		}
	} else {
		if params.ConfigRef != (contracts.ConfigRef{}) {
			return errors.New("development drafts bind their server config when generation starts")
		}
		if err := params.DevelopmentTemplate.Validate(); err != nil {
			return err
		}
		if params.DevelopmentTemplate.ID != params.Input.TemplateID || params.DevelopmentTemplate.Version != params.Input.TemplateVersion {
			return errors.New("development template does not match generation input")
		}
		if !json.Valid(params.DevelopmentConfig) {
			return errors.New("development config snapshot is invalid")
		}
	}
	if err := validatePortraitDraft(params.Input); err != nil {
		return err
	}
	if !utf8.ValidString(params.Name) || len(params.Name) > 256 || strings.ContainsAny(params.Name, "\x00\r\n") {
		return errors.New("V3 job name is invalid")
	}
	if strings.TrimSpace(params.OutputDir) == "" {
		return errors.New("V3 output directory is required")
	}
	if !validOutputResolution(params.OutputResolution) {
		return errors.New("V3 output resolution is invalid")
	}
	if strings.TrimSpace(params.LocalImagePath) == "" || strings.ContainsRune(params.LocalImagePath, '\x00') || params.ImageSize <= 0 {
		return errors.New("V3 local image is invalid")
	}
	if !validDigest(params.TemplateHash) {
		return errors.New("V3 template digest is invalid")
	}
	return nil
}

func (s *Store) CreateJob(ctx context.Context, params CreateParams) (*Job, error) {
	if params.OutputResolution == "" {
		params.OutputResolution = "original"
	}
	if err := validateLocal(params); err != nil {
		return nil, err
	}
	outputDir, err := filepath.Abs(params.OutputDir)
	if err != nil {
		return nil, err
	}
	params.OutputDir = outputDir
	imagePath, err := filepath.Abs(params.LocalImagePath)
	if err != nil {
		return nil, err
	}
	params.LocalImagePath = imagePath
	identifier, err := randomBytes(16)
	if err != nil {
		return nil, err
	}
	idempotency, err := randomBytes(32)
	if err != nil {
		return nil, err
	}
	input, err := json.Marshal(params.Input)
	if err != nil {
		return nil, err
	}
	materials := "[]"
	if params.DevelopmentTemplate != nil {
		snapshot, marshalErr := json.Marshal(developmentSnapshot{Template: *params.DevelopmentTemplate, Config: params.DevelopmentConfig})
		if marshalErr != nil {
			return nil, marshalErr
		}
		materials = string(snapshot)
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	id := hex.EncodeToString(identifier)
	_, err = s.db.ExecContext(ctx, `INSERT INTO jobs(
	  id, idempotency_key, name, input_json, materials_json, local_image_path, image_size, template_hash, output_dir, output_resolution,
	  track, param_version, contract_version, status, run_requested, auto_download, created_at, updated_at
	) VALUES(
	  ?,?,COALESCE(NULLIF(?,''),'任务' || COALESCE((SELECT seq+1 FROM sqlite_sequence WHERE name='jobs'),1)),
	  ?,?,?,?,?,?,?,
	  ?,?,?,?,?,?,?,?
	)`, id, hex.EncodeToString(idempotency), params.Name,
		string(input), materials, params.LocalImagePath, params.ImageSize, params.TemplateHash, params.OutputDir, params.OutputResolution, params.ConfigRef.Track,
		params.ConfigRef.ParamVersion, params.ConfigRef.ContractVersion, contracts.JobQueued, params.RunRequested, params.AutoDownload, now, now)
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

const jobColumns = `seq,id,remote_id,planned_remote_id,idempotency_key,name,input_json,materials_json,
 local_image_path,image_size,image_state,image_expires_at,template_hash,output_dir,output_resolution,
 track,param_version,contract_version,status,remote_status,create_unknown,run_requested,auto_download,download_requested,(token_dpapi IS NOT NULL),
 last_error_code,last_error_message,created_at,updated_at,remote_created_at`

func scanJob(scanner interface{ Scan(...any) error }) (*Job, error) {
	var job Job
	var input, legacyMaterials, imageExpires, remoteCreated, created, updated string
	var createUnknown, runRequested, autoDownload, downloadRequested, hasToken int
	var errorCode, errorMessage string
	err := scanner.Scan(&job.Sequence, &job.ID, &job.RemoteID, &job.plannedRemoteID, &job.idempotencyKey, &job.Name, &input, &legacyMaterials,
		&job.LocalImagePath, &job.ImageSize, &job.ImageState, &imageExpires, &job.TemplateHash,
		&job.OutputDir, &job.OutputResolution, &job.ConfigRef.Track, &job.ConfigRef.ParamVersion, &job.ConfigRef.ContractVersion,
		&job.Status, &job.RemoteStatus, &createUnknown, &runRequested, &autoDownload, &downloadRequested, &hasToken,
		&errorCode, &errorMessage, &created, &updated, &remoteCreated)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(input), &job.Input); err != nil {
		return nil, fmt.Errorf("%w: portrait input", ErrIntegrity)
	}
	if strings.HasPrefix(legacyMaterials, "{") {
		var snapshot developmentSnapshot
		if err := json.Unmarshal([]byte(legacyMaterials), &snapshot); err != nil {
			return nil, fmt.Errorf("%w: development snapshot", ErrIntegrity)
		}
		job.DevelopmentTemplate = &snapshot.Template
		job.DevelopmentConfig = snapshot.Config
		if err := snapshot.Template.Validate(); err != nil || !json.Valid(snapshot.Config) ||
			snapshot.Template.ID != job.Input.TemplateID || snapshot.Template.Version != job.Input.TemplateVersion {
			return nil, fmt.Errorf("%w: development snapshot", ErrIntegrity)
		}
	}
	if imageExpires != "" {
		if job.ImageExpiresAt, err = time.Parse(time.RFC3339Nano, imageExpires); err != nil {
			return nil, fmt.Errorf("%w: image expiry", ErrIntegrity)
		}
	}
	job.CreateUnknown = createUnknown != 0
	job.RunRequested = runRequested != 0
	job.AutoDownload = autoDownload != 0
	job.DownloadRequested = downloadRequested != 0
	job.hasToken = hasToken != 0
	if errorCode != "" || errorMessage != "" {
		job.LastError = &contracts.JobError{Code: errorCode, Message: errorMessage}
	}
	if job.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
		return nil, fmt.Errorf("%w: creation timestamp", ErrIntegrity)
	}
	if job.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
		return nil, fmt.Errorf("%w: update timestamp", ErrIntegrity)
	}
	if remoteCreated != "" {
		if job.RemoteCreatedAt, err = time.Parse(time.RFC3339Nano, remoteCreated); err != nil {
			return nil, fmt.Errorf("%w: remote creation timestamp", ErrIntegrity)
		}
	}
	if !contracts.ValidIdentifier(job.ID) || !job.Status.Valid() || job.RemoteStatus != "" && !job.RemoteStatus.Valid() ||
		job.plannedRemoteID != "" && !contracts.ValidIdentifier(job.plannedRemoteID) ||
		job.RemoteID != "" && job.RemoteID != job.plannedRemoteID || !validOutputResolution(job.OutputResolution) {
		return nil, fmt.Errorf("%w: job state", ErrIntegrity)
	}
	if job.ImageState != ImageLegacy {
		if strings.TrimSpace(job.LocalImagePath) == "" || job.ImageSize <= 0 || !validDigest(job.TemplateHash) {
			return nil, fmt.Errorf("%w: local image or template metadata", ErrIntegrity)
		}
		if job.ImageState == ImageValidated && job.RemoteID == "" && job.ImageExpiresAt.IsZero() ||
			job.ImageState != ImageValidated && !job.ImageExpiresAt.IsZero() {
			return nil, fmt.Errorf("%w: image validation expiry", ErrIntegrity)
		}
		if job.Input.Image.ImageID == "" {
			if err := validatePortraitDraft(job.Input); err != nil || job.ImageState != "" {
				return nil, fmt.Errorf("%w: unsubmitted portrait draft", ErrIntegrity)
			}
		} else {
			if err := job.Input.Validate(); err != nil {
				return nil, fmt.Errorf("%w: portrait input", ErrIntegrity)
			}
			switch job.ImageState {
			case ImageUploading, ImageUploaded, ImageValidated:
			default:
				return nil, fmt.Errorf("%w: image upload state", ErrIntegrity)
			}
		}
		if job.RemoteID != "" && job.ImageState != ImageValidated {
			return nil, fmt.Errorf("%w: job creation precedes image validation", ErrIntegrity)
		}
	}
	return &job, nil
}

func (s *Store) BindDevelopmentConfigRef(ctx context.Context, id string, ref contracts.ConfigRef) error {
	if err := ref.Validate(); err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE jobs SET track=?,param_version=?,contract_version=?,updated_at=?
		WHERE id=? AND track='' AND remote_id='' AND image_state=''`,
		ref.Track, ref.ParamVersion, ref.ContractVersion, s.now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrIntegrity
	}
	return nil
}

func (s *Store) Get(ctx context.Context, id string) (*Job, error) {
	if !contracts.ValidIdentifier(id) {
		return nil, ErrNotFound
	}
	job, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT artifact_id,kind,schema_version,size,sha256,expires_at,state,
	  cache_path,delivery_path,delivery_size,delivery_sha256,error FROM artifacts WHERE job_id=? ORDER BY artifact_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	job.Artifacts = []Artifact{}
	for rows.Next() {
		var artifact Artifact
		var expires string
		if err := rows.Scan(&artifact.ID, &artifact.Kind, &artifact.SchemaVersion, &artifact.Size, &artifact.SHA256,
			&expires, &artifact.State, &artifact.CachePath, &artifact.DeliveryPath, &artifact.DeliverySize,
			&artifact.DeliverySHA, &artifact.Error); err != nil {
			return nil, err
		}
		if artifact.ExpiresAt, err = time.Parse(time.RFC3339Nano, expires); err != nil {
			return nil, fmt.Errorf("%w: artifact expiry", ErrIntegrity)
		}
		job.Artifacts = append(job.Artifacts, artifact)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return job, nil
}

func validToken(token []byte) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(string(token))
	return err == nil && len(decoded) == 32 && base64.RawURLEncoding.EncodeToString(decoded) == string(token)
}

func (s *Store) RecordImageUpload(ctx context.Context, localID, imageID string) error {
	if !contracts.ValidIdentifier(localID) || !contracts.ValidIdentifier(imageID) {
		return ErrOwnership
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT input_json FROM jobs WHERE id=? AND remote_id='' AND create_unknown=0
	  AND status IN (?,?,?)`, localID, contracts.JobQueued, contracts.JobSubmitting, contracts.JobCancelRequested).Scan(&raw); err != nil {
		return err
	}
	var input contracts.PortraitVideoInput
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return ErrIntegrity
	}
	input.Image.ImageID = imageID
	if err := input.Validate(); err != nil {
		return ErrIntegrity
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET input_json=?,image_state=?,image_expires_at='',last_error_code='',last_error_message='',updated_at=?
	  WHERE id=? AND remote_id='' AND create_unknown=0 AND status IN (?,?,?)`, string(encoded), ImageUploading,
		s.now().UTC().Format(time.RFC3339Nano), localID, contracts.JobQueued, contracts.JobSubmitting, contracts.JobCancelRequested)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrOwnership
	}
	return tx.Commit()
}

func (s *Store) setImageState(ctx context.Context, localID, imageID, next string, expiresAt time.Time, expected ...string) error {
	if !contracts.ValidIdentifier(localID) || !contracts.ValidIdentifier(imageID) {
		return ErrOwnership
	}
	if next == ImageValidated && expiresAt.IsZero() || next != ImageValidated && !expiresAt.IsZero() {
		return ErrIntegrity
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw, current string
	if err := tx.QueryRowContext(ctx, `SELECT input_json,image_state FROM jobs WHERE id=? AND remote_id='' AND create_unknown=0
	  AND status IN (?,?,?)`, localID, contracts.JobQueued, contracts.JobSubmitting, contracts.JobCancelRequested).Scan(&raw, &current); err != nil {
		return err
	}
	allowed := false
	for _, state := range expected {
		allowed = allowed || current == state
	}
	if !allowed {
		return ErrIntegrity
	}
	var input contracts.PortraitVideoInput
	if err := json.Unmarshal([]byte(raw), &input); err != nil || input.Image.ImageID != imageID || input.Validate() != nil {
		return ErrIntegrity
	}
	expires := ""
	if !expiresAt.IsZero() {
		expires = expiresAt.UTC().Format(time.RFC3339Nano)
	}
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET image_state=?,image_expires_at=?,updated_at=? WHERE id=? AND image_state=? AND remote_id=''`,
		next, expires, s.now().UTC().Format(time.RFC3339Nano), localID, current)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrOwnership
	}
	return tx.Commit()
}

func (s *Store) MarkImageUploaded(ctx context.Context, localID, imageID string) error {
	return s.setImageState(ctx, localID, imageID, ImageUploaded, time.Time{}, ImageUploading)
}

func (s *Store) MarkImageValidated(ctx context.Context, localID, imageID string, expiresAt time.Time) error {
	return s.setImageState(ctx, localID, imageID, ImageValidated, expiresAt, ImageUploading, ImageUploaded, ImageValidated)
}

func (s *Store) ResetImage(ctx context.Context, localID, imageID string) error {
	if !contracts.ValidIdentifier(localID) || !contracts.ValidIdentifier(imageID) {
		return ErrOwnership
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT input_json FROM jobs WHERE id=? AND remote_id='' AND create_unknown=0
	  AND status IN (?,?,?)`, localID, contracts.JobQueued, contracts.JobSubmitting, contracts.JobCancelRequested).Scan(&raw); err != nil {
		return err
	}
	var input contracts.PortraitVideoInput
	if err := json.Unmarshal([]byte(raw), &input); err != nil || input.Image.ImageID != imageID {
		return ErrIntegrity
	}
	input.Image.ImageID = ""
	if err := validatePortraitDraft(input); err != nil {
		return ErrIntegrity
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET input_json=?,image_state='',image_expires_at='',updated_at=?
	  WHERE id=? AND remote_id='' AND create_unknown=0`, string(encoded), s.now().UTC().Format(time.RFC3339Nano), localID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrOwnership
	}
	return tx.Commit()
}

func (s *Store) BeginCreate(ctx context.Context, localID string) (bool, error) {
	if !contracts.ValidIdentifier(localID) {
		return false, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var status contracts.JobStatus
	var remoteID, imageState string
	var runRequested, createUnknown int
	if err := tx.QueryRowContext(ctx, `SELECT status,remote_id,run_requested,create_unknown,image_state FROM jobs WHERE id=?`, localID).
		Scan(&status, &remoteID, &runRequested, &createUnknown, &imageState); errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	} else if err != nil {
		return false, err
	}
	if remoteID != "" {
		return false, ErrOwnership
	}
	if runRequested == 0 || status.Terminal() || status == contracts.JobNeedsReview && createUnknown == 0 {
		return false, nil
	}
	if imageState != ImageValidated {
		return false, fmt.Errorf("%w: remote creation requires validated image", ErrIntegrity)
	}
	switch status {
	case contracts.JobQueued:
		result, err := tx.ExecContext(ctx, `UPDATE jobs SET status=?,updated_at=?
		  WHERE id=? AND status=? AND remote_id='' AND run_requested=1`, contracts.JobSubmitting,
			s.now().UTC().Format(time.RFC3339Nano), localID, contracts.JobQueued)
		if err != nil {
			return false, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return false, ErrOwnership
		}
	case contracts.JobSubmitting, contracts.JobCancelRequested, contracts.JobNeedsReview:
	default:
		return false, ErrIntegrity
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) PrepareRemote(ctx context.Context, localID string) (string, []byte, error) {
	if !contracts.ValidIdentifier(localID) {
		return "", nil, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	var plannedID, remoteID string
	var protected []byte
	err = tx.QueryRowContext(ctx, `SELECT planned_remote_id,remote_id,token_dpapi FROM jobs WHERE id=?`, localID).
		Scan(&plannedID, &remoteID, &protected)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, err
	}
	if plannedID != "" {
		if !contracts.ValidIdentifier(plannedID) || remoteID != "" && remoteID != plannedID || len(protected) == 0 {
			return "", nil, ErrIntegrity
		}
		plaintext, err := s.unprotect(protected)
		if err != nil || !validToken(plaintext) {
			for index := range plaintext {
				plaintext[index] = 0
			}
			return "", nil, errors.New("V3 job token cannot be unprotected")
		}
		return plannedID, plaintext, nil
	}
	if remoteID != "" || len(protected) != 0 {
		return "", nil, ErrIntegrity
	}
	identifier, err := randomBytes(16)
	if err != nil {
		return "", nil, err
	}
	rawToken, err := randomBytes(32)
	if err != nil {
		return "", nil, err
	}
	encodedToken := base64.RawURLEncoding.EncodeToString(rawToken)
	for index := range rawToken {
		rawToken[index] = 0
	}
	token := []byte(encodedToken)
	protected, err = s.protect(token)
	if err != nil {
		for index := range token {
			token[index] = 0
		}
		return "", nil, fmt.Errorf("protect V3 job token: %w", err)
	}
	if len(protected) == 0 || string(protected) == string(token) {
		for index := range token {
			token[index] = 0
		}
		return "", nil, errors.New("DPAPI returned invalid V3 token ciphertext")
	}
	plannedID = hex.EncodeToString(identifier)
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET planned_remote_id=?,token_dpapi=?
	  WHERE id=? AND planned_remote_id='' AND remote_id=''`, plannedID, protected, localID)
	if err != nil {
		for index := range token {
			token[index] = 0
		}
		return "", nil, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		for index := range token {
			token[index] = 0
		}
		return "", nil, ErrOwnership
	}
	if err := tx.Commit(); err != nil {
		for index := range token {
			token[index] = 0
		}
		return "", nil, err
	}
	return plannedID, token, nil
}

func localStatus(remote contracts.JobStatus, current contracts.JobStatus, allDelivered bool) contracts.JobStatus {
	if remote == contracts.JobSucceeded {
		if allDelivered {
			return contracts.JobSucceeded
		}
		return contracts.JobRunning
	}
	if remote.Terminal() || remote == contracts.JobNeedsReview {
		return remote
	}
	if current == contracts.JobCancelRequested {
		return current
	}
	return remote
}

// AttachRemote confirms the identity persisted by PrepareRemote; it never
// replaces the planned ID or token after a remote response arrives.
func (s *Store) AttachRemote(ctx context.Context, localID, remoteID string, token []byte, status contracts.JobStatus, createdAt time.Time) error {
	if !contracts.ValidIdentifier(localID) || !contracts.ValidIdentifier(remoteID) || !status.Valid() || createdAt.IsZero() || !validToken(token) {
		return ErrIntegrity
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing, planned, imageState string
	var protected []byte
	var current contracts.JobStatus
	if err := tx.QueryRowContext(ctx, `SELECT remote_id,planned_remote_id,token_dpapi,status,image_state FROM jobs WHERE id=?`, localID).
		Scan(&existing, &planned, &protected, &current, &imageState); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if existing != "" && existing != remoteID || planned == "" || planned != remoteID || len(protected) == 0 {
		return ErrOwnership
	}
	if imageState != ImageValidated {
		return ErrIntegrity
	}
	storedToken, err := s.unprotect(protected)
	if err != nil || !validToken(storedToken) {
		for index := range storedToken {
			storedToken[index] = 0
		}
		return errors.New("V3 job token cannot be unprotected")
	}
	matches := subtle.ConstantTimeCompare(storedToken, token) == 1
	for index := range storedToken {
		storedToken[index] = 0
	}
	if !matches {
		return ErrOwnership
	}
	newStatus := localStatus(status, current, false)
	restoreRun := 0
	if current == contracts.JobCancelled && status.Active() {
		newStatus = contracts.JobCancelRequested
		restoreRun = 1
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET remote_id=?,remote_status=?,status=?,create_unknown=0,
	  run_requested=CASE WHEN ?=1 THEN 1 ELSE run_requested END,
	  remote_created_at=?,last_error_code='',last_error_message='',updated_at=? WHERE id=?`,
		remoteID, status, newStatus, restoreRun, createdAt.UTC().Format(time.RFC3339Nano), now, localID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) AccessToken(ctx context.Context, localID, expectedRemoteID string) ([]byte, error) {
	if !contracts.ValidIdentifier(localID) || !contracts.ValidIdentifier(expectedRemoteID) {
		return nil, ErrOwnership
	}
	var remoteID string
	var protected []byte
	err := s.db.QueryRowContext(ctx, `SELECT remote_id,token_dpapi FROM jobs WHERE id=?`, localID).Scan(&remoteID, &protected)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if remoteID == "" || remoteID != expectedRemoteID || len(protected) == 0 {
		return nil, ErrOwnership
	}
	plaintext, err := s.unprotect(protected)
	if err != nil || !validToken(plaintext) {
		for index := range plaintext {
			plaintext[index] = 0
		}
		return nil, errors.New("V3 job token cannot be unprotected")
	}
	return plaintext, nil
}

func (s *Store) IdempotencyKey(ctx context.Context, localID string) (string, error) {
	var key string
	err := s.db.QueryRowContext(ctx, `SELECT idempotency_key FROM jobs WHERE id=?`, localID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return key, err
}

func (s *Store) RefreshConfigRef(ctx context.Context, localID string, expected, next contracts.ConfigRef, templateHash string) (*Job, error) {
	if !contracts.ValidIdentifier(localID) || expected.Validate() != nil || next.Validate() != nil || expected == next || !validDigest(templateHash) {
		return nil, ErrIntegrity
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT input_json FROM jobs WHERE id=? AND remote_id='' AND create_unknown=0
	  AND status IN (?,?,?) AND track=? AND param_version=? AND contract_version=?`, localID,
		contracts.JobQueued, contracts.JobSubmitting, contracts.JobCancelRequested,
		expected.Track, expected.ParamVersion, expected.ContractVersion).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOwnership
	}
	if err != nil {
		return nil, err
	}
	var input contracts.PortraitVideoInput
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return nil, ErrIntegrity
	}
	input.Image.ImageID = ""
	if err := validatePortraitDraft(input); err != nil {
		return nil, ErrIntegrity
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE jobs SET track=?,param_version=?,contract_version=?,input_json=?,image_state='',image_expires_at='',template_hash=?,updated_at=?
	  WHERE id=? AND remote_id='' AND create_unknown=0 AND status IN (?,?,?) AND track=? AND param_version=? AND contract_version=?`,
		next.Track, next.ParamVersion, next.ContractVersion, string(encoded), templateHash, s.now().UTC().Format(time.RFC3339Nano), localID,
		contracts.JobQueued, contracts.JobSubmitting, contracts.JobCancelRequested,
		expected.Track, expected.ParamVersion, expected.ContractVersion)
	if err != nil {
		return nil, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return nil, ErrOwnership
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Get(ctx, localID)
}

func cleanError(jobError *contracts.JobError) (string, string) {
	if jobError == nil {
		return "", ""
	}
	code, message := generationapi.NormalizePublicError(jobError.Code, contracts.CodeInternal)
	return string(code), message
}

func (s *Store) ApplyRemote(ctx context.Context, localID string, view *contracts.JobView) error {
	if view == nil || !contracts.ValidIdentifier(localID) {
		return ErrIntegrity
	}
	if err := generationapi.ValidateJob(view, view.ID, view.ConfigRef); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var remoteID, track string
	var paramVersion int64
	var contractVersion int
	var current contracts.JobStatus
	err = tx.QueryRowContext(ctx, `SELECT remote_id,track,param_version,contract_version,status FROM jobs WHERE id=?`, localID).
		Scan(&remoteID, &track, &paramVersion, &contractVersion, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if remoteID == "" || remoteID != view.ID {
		return ErrOwnership
	}
	if view.ConfigRef != (contracts.ConfigRef{Track: track, ParamVersion: paramVersion, ContractVersion: contractVersion}) {
		return ErrOwnership
	}
	for _, artifact := range view.Artifacts {
		if err := generationapi.ValidateArtifact(artifact); err != nil {
			return err
		}
		var existing contracts.ArtifactView
		var expires string
		err := tx.QueryRowContext(ctx, `SELECT artifact_id,kind,schema_version,size,sha256,expires_at FROM artifacts WHERE job_id=? AND artifact_id=?`, localID, artifact.ID).
			Scan(&existing.ID, &existing.Kind, &existing.SchemaVersion, &existing.Size, &existing.SHA256, &expires)
		if err == nil {
			existing.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expires)
			if existing != artifact {
				return fmt.Errorf("%w: artifact metadata changed", ErrIntegrity)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	var delivered, total int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(state='delivered'),0) FROM artifacts WHERE job_id=?`, localID).Scan(&total, &delivered); err != nil {
		return err
	}
	for _, artifact := range view.Artifacts {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifacts WHERE job_id=? AND artifact_id=?`, localID, artifact.ID).Scan(&count); err != nil {
			return err
		}
		if count == 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO artifacts(job_id,artifact_id,kind,schema_version,size,sha256,expires_at,state,updated_at)
			  VALUES(?,?,?,?,?,?,?,?,?)`, localID, artifact.ID, artifact.Kind, artifact.SchemaVersion, artifact.Size,
				artifact.SHA256, artifact.ExpiresAt.UTC().Format(time.RFC3339Nano), ArtifactPending, s.now().UTC().Format(time.RFC3339Nano)); err != nil {
				return err
			}
			total++
		}
	}
	allDelivered := view.Status == contracts.JobSucceeded && total > 0 && total == delivered
	status := localStatus(view.Status, current, allDelivered)
	if view.CancelRequested && status.Active() {
		status = contracts.JobCancelRequested
	}
	code, message := cleanError(view.LastError)
	now := s.now().UTC().Format(time.RFC3339Nano)
	_, err = tx.ExecContext(ctx, `UPDATE jobs SET remote_status=?,status=?,last_error_code=?,last_error_message=?,updated_at=? WHERE id=?`,
		view.Status, status, code, message, now, localID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MarkCreateUnknown(ctx context.Context, localID string, jobError *contracts.JobError) error {
	code, message := cleanError(jobError)
	if code == "" {
		code = string(contracts.CodeSubmitUnknown)
	}
	if message == "" {
		message = "创建结果未知；保留幂等记录等待恢复"
	}
	result, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=CASE WHEN status=? THEN ? ELSE ? END,
	  create_unknown=1,last_error_code=?,last_error_message=?,updated_at=? WHERE id=? AND remote_id=''`,
		contracts.JobCancelRequested, contracts.JobCancelRequested, contracts.JobNeedsReview,
		code, message, s.now().UTC().Format(time.RFC3339Nano), localID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrOwnership
	}
	return nil
}

func (s *Store) MarkNeedsReview(ctx context.Context, localID string, jobError *contracts.JobError) error {
	code, message := cleanError(jobError)
	if code == "" {
		code = string(contracts.CodeSubmitUnknown)
	}
	if message == "" {
		message = "任务状态需要人工核查"
	}
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?,last_error_code=?,last_error_message=?,updated_at=? WHERE id=?`,
		contracts.JobNeedsReview, code, message, s.now().UTC().Format(time.RFC3339Nano), localID)
	return err
}

func (s *Store) MarkFailed(ctx context.Context, localID string, jobError *contracts.JobError) error {
	code, message := cleanError(jobError)
	if code == "" {
		code = string(contracts.CodeInternal)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status=?,last_error_code=?,last_error_message=?,updated_at=? WHERE id=?`,
		contracts.JobFailed, code, message, s.now().UTC().Format(time.RFC3339Nano), localID)
	return err
}

func (s *Store) RequestRun(ctx context.Context, localID string) (*Job, error) {
	job, err := s.Get(ctx, localID)
	if err != nil {
		return nil, err
	}
	if job.ImageState == ImageLegacy && job.RemoteID == "" {
		return nil, errors.New("legacy V3 creation cannot be retried with the portrait contract")
	}
	if job.Status.Terminal() || job.RemoteStatus == contracts.JobNeedsReview ||
		job.Status == contracts.JobNeedsReview && !job.CreateUnknown && job.RemoteStatus != contracts.JobSucceeded {
		return nil, errors.New("V3 job cannot be run in its current state")
	}
	status := job.Status
	if status == contracts.JobNeedsReview && job.RemoteStatus == contracts.JobSucceeded {
		status = contracts.JobRunning
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE jobs SET run_requested=1,status=?,updated_at=? WHERE id=?`,
		status, s.now().UTC().Format(time.RFC3339Nano), localID); err != nil {
		return nil, err
	}
	return s.Get(ctx, localID)
}

func (s *Store) RequestDownload(ctx context.Context, localID string) (*Job, error) {
	if !contracts.ValidIdentifier(localID) {
		return nil, ErrNotFound
	}
	result, err := s.db.ExecContext(ctx, `UPDATE jobs SET
	  status=CASE WHEN status=? THEN ? ELSE status END,
	  download_requested=1,run_requested=1,updated_at=?
	  WHERE id=? AND remote_status=? AND status IN (?,?)
	  AND EXISTS (SELECT 1 FROM artifacts WHERE job_id=jobs.id AND state<>?)`,
		contracts.JobNeedsReview, contracts.JobRunning, s.now().UTC().Format(time.RFC3339Nano), localID,
		contracts.JobSucceeded, contracts.JobRunning, contracts.JobNeedsReview, ArtifactDone)
	if err != nil {
		return nil, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return nil, errors.New("V3 artifacts are not available for download")
	}
	return s.Get(ctx, localID)
}

// SuspendAutomaticDownload leaves a remotely successful job idle without
// forgetting its remote identity or undelivered artifact metadata.
func (s *Store) SuspendAutomaticDownload(ctx context.Context, localID string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE jobs SET run_requested=0,updated_at=?
	  WHERE id=? AND remote_status=? AND status=? AND run_requested=1 AND auto_download=0 AND download_requested=0`,
		s.now().UTC().Format(time.RFC3339Nano), localID, contracts.JobSucceeded, contracts.JobRunning)
	if err != nil {
		return false, err
	}
	count, _ := result.RowsAffected()
	return count == 1, nil
}

func (s *Store) RequestCancel(ctx context.Context, localID string) (*Job, error) {
	job, err := s.Get(ctx, localID)
	if err != nil {
		return nil, err
	}
	if job.Status.Terminal() || job.RemoteStatus.Terminal() || job.RemoteStatus == contracts.JobNeedsReview ||
		job.Status == contracts.JobNeedsReview && !job.CreateUnknown {
		return nil, errors.New("V3 job cannot be cancelled in its current state")
	}
	result, err := s.db.ExecContext(ctx, `UPDATE jobs SET
	  status=CASE WHEN remote_id='' AND status=? THEN ? ELSE ? END,
	  run_requested=CASE WHEN remote_id='' AND status=? THEN 0 ELSE 1 END,
	  updated_at=? WHERE id=?
	  AND status NOT IN (?,?,?)
	  AND (remote_status='' OR remote_status NOT IN (?,?,?,?))
	  AND NOT (status=? AND create_unknown=0)`,
		contracts.JobQueued, contracts.JobCancelled, contracts.JobCancelRequested, contracts.JobQueued,
		s.now().UTC().Format(time.RFC3339Nano), localID,
		contracts.JobSucceeded, contracts.JobFailed, contracts.JobCancelled,
		contracts.JobSucceeded, contracts.JobFailed, contracts.JobCancelled, contracts.JobNeedsReview,
		contracts.JobNeedsReview)
	if err != nil {
		return nil, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return nil, errors.New("V3 job cannot be cancelled in its current state")
	}
	return s.Get(ctx, localID)
}

func (s *Store) RecoveryJobs(ctx context.Context) ([]*Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM jobs WHERE run_requested=1 AND (create_unknown=1 OR status IN (?,?,?,?)) ORDER BY seq`,
		contracts.JobQueued, contracts.JobSubmitting, contracts.JobRunning, contracts.JobCancelRequested)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	jobs := make([]*Job, 0, len(ids))
	for _, id := range ids {
		job, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

func (s *Store) SourcePaths(localID, artifactID string) (part, cache string, err error) {
	if !contracts.ValidIdentifier(localID) || !contracts.ValidIdentifier(artifactID) {
		return "", "", ErrOwnership
	}
	directory := filepath.Join(s.WorkRoot(), "jobs", localID, "artifacts")
	return filepath.Join(directory, artifactID+".source.part"), filepath.Join(directory, artifactID+".source"), nil
}

func (s *Store) DeliveryPath(job *Job, artifactID string) (string, error) {
	if job == nil || !contracts.ValidIdentifier(job.ID) || !contracts.ValidIdentifier(artifactID) || job.OutputDir == "" {
		return "", ErrOwnership
	}
	return filepath.Join(job.OutputDir, job.ID+"-"+artifactID+".mp4"), nil
}

func (s *Store) MarkSourceReady(ctx context.Context, localID, artifactID, cachePath string) error {
	part, expected, err := s.SourcePaths(localID, artifactID)
	if err != nil || cachePath != expected || part == cachePath {
		return ErrOwnership
	}
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET state=?,cache_path=?,error='',updated_at=? WHERE job_id=? AND artifact_id=?`,
		ArtifactReady, cachePath, s.now().UTC().Format(time.RFC3339Nano), localID, artifactID)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetDeliveryDigest(ctx context.Context, localID, artifactID, path string, size int64, sha256Hex string) error {
	digest, err := hex.DecodeString(sha256Hex)
	if err != nil || len(digest) != 32 || size <= 0 || sha256Hex != strings.ToLower(sha256Hex) || filepath.Clean(path) == "." {
		return ErrIntegrity
	}
	job, err := s.Get(ctx, localID)
	if err != nil {
		return err
	}
	expectedPath, err := s.DeliveryPath(job, artifactID)
	if err != nil || path != expectedPath {
		return ErrOwnership
	}
	result, err := s.db.ExecContext(ctx, `UPDATE artifacts SET state=?,delivery_path=?,delivery_size=?,delivery_sha256=?,updated_at=?
	  WHERE job_id=? AND artifact_id=? AND state IN (?,?)`, ArtifactWorking, path, size, sha256Hex,
		s.now().UTC().Format(time.RFC3339Nano), localID, artifactID, ArtifactReady, ArtifactWorking)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) MarkDelivered(ctx context.Context, localID, artifactID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var path, digest string
	var size int64
	err = tx.QueryRowContext(ctx, `SELECT delivery_path,delivery_size,delivery_sha256 FROM artifacts WHERE job_id=? AND artifact_id=?`, localID, artifactID).Scan(&path, &size, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if path == "" || size <= 0 || len(digest) != 64 {
		return ErrIntegrity
	}
	now := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE artifacts SET state=?,error='',updated_at=? WHERE job_id=? AND artifact_id=?`, ArtifactDone, now, localID, artifactID); err != nil {
		return err
	}
	var total, delivered int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(state='delivered'),0) FROM artifacts WHERE job_id=?`, localID).Scan(&total, &delivered); err != nil {
		return err
	}
	if total > 0 && total == delivered {
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status=?,run_requested=0,download_requested=0,updated_at=?
		  WHERE id=? AND remote_status=?`, contracts.JobSucceeded, now, localID, contracts.JobSucceeded); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) MarkArtifactFailed(ctx context.Context, localID, artifactID string, failure error) error {
	message := "artifact validation or delivery failed"
	if failure != nil {
		message = failure.Error()
		if len(message) > 256 {
			message = message[:256]
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE artifacts SET state=?,error=?,updated_at=? WHERE job_id=? AND artifact_id=?`, ArtifactFailed, message, now, localID, artifactID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET status=?,last_error_code=?,last_error_message=?,updated_at=? WHERE id=?`,
		contracts.JobFailed, string(contracts.CodeArtifactInvalid), message, now, localID); err != nil {
		return err
	}
	return tx.Commit()
}

type Page struct {
	Jobs     []*Job `json:"tasks"`
	Total    int    `json:"total"`
	HasNewer bool   `json:"has_newer"`
	HasOlder bool   `json:"has_older"`
}

func (s *Store) List(ctx context.Context, limit int, beforeSeq, afterSeq int64) (*Page, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	query := `SELECT id FROM jobs`
	args := []any{}
	if afterSeq > 0 {
		query += ` WHERE seq>?`
		args = append(args, afterSeq)
	} else if beforeSeq > 0 {
		query += ` WHERE seq<?`
		args = append(args, beforeSeq)
	}
	if afterSeq > 0 {
		query += ` ORDER BY seq ASC LIMIT ?`
	} else {
		query += ` ORDER BY seq DESC LIMIT ?`
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	page := &Page{Jobs: []*Job{}}
	if afterSeq > 0 {
		for left, right := 0, len(ids)-1; left < right; left, right = left+1, right-1 {
			ids[left], ids[right] = ids[right], ids[left]
		}
	}
	for _, id := range ids {
		job, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		page.Jobs = append(page.Jobs, job)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs`).Scan(&page.Total); err != nil {
		return nil, err
	}
	if len(page.Jobs) > 0 {
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE seq>?)`, page.Jobs[0].Sequence).Scan(&page.HasNewer); err != nil {
			return nil, err
		}
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE seq<?)`, page.Jobs[len(page.Jobs)-1].Sequence).Scan(&page.HasOlder); err != nil {
			return nil, err
		}
	}
	return page, nil
}

func (s *Store) Latest(ctx context.Context) (*Job, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM jobs ORDER BY seq DESC LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Store) NextJobName(ctx context.Context) (string, error) {
	var sequence int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name='jobs'),0)`).Scan(&sequence); err != nil {
		return "", err
	}
	return fmt.Sprintf("任务%d", sequence+1), nil
}

func (s *Store) Delete(ctx context.Context, localID string) error {
	job, err := s.Get(ctx, localID)
	if err != nil {
		return err
	}
	unrequestedDraft := job.Status == contracts.JobQueued && !job.RunRequested && job.RemoteID == "" && !job.CreateUnknown
	if !unrequestedDraft && (job.Status.Active() || job.CreateUnknown || job.RemoteStatus.Active() || job.RemoteStatus == contracts.JobNeedsReview) {
		return errors.New("active or unresolved V3 jobs cannot be deleted")
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id=?`, localID)
	return err
}
