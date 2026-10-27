package v3engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"fengshen-slicer/generation_server/contracts"
	"fengshen-slicer/generation_server/renderer"
	"fengshen-slicer/generation_server/sliceplan"
	"fengshen-slicer/internal/generationapi"
	"fengshen-slicer/internal/v3store"
)

const maxPlanBytes = 64 << 20

var localPlanLimits = sliceplan.Limits{
	MaxMaterials: 64, MaxSourceDurationMS: 7 * 24 * 60 * 60 * 1000,
	MaxSegments: 1024, MaxTotalDurationMS: 2 * 60 * 60 * 1000,
	MaxWidth: 3840, MaxHeight: 2160, MaxFPS: 60,
}

type PlanRenderer interface {
	Render(context.Context, *sliceplan.Plan, map[string]string, string, sliceplan.Limits) error
}

type SharedRenderer struct{ Renderer renderer.Renderer }

func (r SharedRenderer) Render(ctx context.Context, plan *sliceplan.Plan, inputs map[string]string, output string, limits sliceplan.Limits) error {
	return r.Renderer.Render(ctx, plan, inputs, output, limits)
}

type terminalDeliveryError struct{ err error }

func (e *terminalDeliveryError) Error() string { return e.err.Error() }
func (e *terminalDeliveryError) Unwrap() error { return e.err }

// TemporaryRendererError keeps tool readiness/start failures retryable without
// weakening SlicePlan validation or turning a permanent render failure into a retry.
type TemporaryRendererError struct{ Err error }

func (e *TemporaryRendererError) Error() string {
	return "SlicePlan renderer is temporarily unavailable"
}
func (e *TemporaryRendererError) Unwrap() error { return e.Err }

func digestFile(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, "", errors.New("artifact path is not a regular file")
	}
	hash := sha256.New()
	written, err := io.Copy(hash, file)
	if err != nil {
		return 0, "", err
	}
	if written != info.Size() {
		return 0, "", errors.New("artifact changed while being hashed")
	}
	return written, hex.EncodeToString(hash.Sum(nil)), nil
}

// existingFile distinguishes absence from an integrity mismatch so controlled
// partial files can be recovered without overwriting an unrelated final file.
func existingFile(path string, expectedSize int64, expectedSHA string) (exists, valid bool, err error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return true, false, err
	}
	if !info.Mode().IsRegular() {
		return true, false, errors.New("artifact destination is not a regular file")
	}
	if expectedSize <= 0 || info.Size() != expectedSize {
		return true, false, nil
	}
	_, digest, err := digestFile(path)
	if err != nil {
		return true, false, err
	}
	return true, digest == expectedSHA, nil
}

func syncDirectory(path string) {
	directory, err := os.Open(path)
	if err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
}

func renameSync(oldPath, newPath string) error {
	if err := os.Rename(oldPath, newPath); err != nil {
		return err
	}
	syncDirectory(filepath.Dir(newPath))
	return nil
}

func (e *Engine) failArtifact(ctx context.Context, localID, artifactID string, failure error) error {
	if err := e.Store.MarkArtifactFailed(ctx, localID, artifactID, failure); err != nil {
		return err
	}
	return &terminalDeliveryError{err: failure}
}

func (e *Engine) ensureSource(ctx context.Context, job *v3store.Job, artifact v3store.Artifact) (string, error) {
	if err := generationapi.ValidateArtifact(artifact.View()); err != nil {
		return "", e.failArtifact(ctx, job.ID, artifact.ID, err)
	}
	partPath, cachePath, err := e.Store.SourcePaths(job.ID, artifact.ID)
	if err != nil {
		return "", e.failArtifact(ctx, job.ID, artifact.ID, err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		return "", err
	}
	exists, valid, err := existingFile(cachePath, artifact.Size, artifact.SHA256)
	if err != nil {
		return "", err
	}
	if exists {
		if !valid {
			return "", e.failArtifact(ctx, job.ID, artifact.ID, errors.New("cached artifact hash or size does not match metadata"))
		}
		return cachePath, e.Store.MarkSourceReady(ctx, job.ID, artifact.ID, cachePath)
	}
	exists, valid, err = existingFile(partPath, artifact.Size, artifact.SHA256)
	if err != nil {
		return "", err
	}
	if exists && valid {
		if err := renameSync(partPath, cachePath); err != nil {
			return "", err
		}
		return cachePath, e.Store.MarkSourceReady(ctx, job.ID, artifact.ID, cachePath)
	}
	if exists {
		if err := os.Remove(partPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	var authorization *contracts.DownloadAuthorization
	err = e.withToken(ctx, job, func(token []byte) error {
		var err error
		authorization, err = e.API.AuthorizeDownload(ctx, job.RemoteID, artifact.ID, token, artifact.View())
		return err
	})
	if err != nil {
		if !retryable(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return "", e.failArtifact(ctx, job.ID, artifact.ID, errors.New("artifact download authorization failed"))
		}
		return "", err
	}
	file, err := os.OpenFile(partPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	downloadErr := e.API.Download(ctx, authorization.URL, artifact.Size, io.MultiWriter(file, hash))
	authorization.URL = ""
	if downloadErr == nil {
		downloadErr = file.Sync()
	}
	closeErr := file.Close()
	if downloadErr == nil {
		downloadErr = closeErr
	}
	if downloadErr != nil {
		if !retryable(downloadErr) && !errors.Is(downloadErr, context.Canceled) && !errors.Is(downloadErr, context.DeadlineExceeded) {
			var apiError *generationapi.Error
			if errors.As(downloadErr, &apiError) && !apiError.Retryable {
				return "", e.failArtifact(ctx, job.ID, artifact.ID, errors.New("artifact download failed integrity or service validation"))
			}
		}
		return "", downloadErr
	}
	if hex.EncodeToString(hash.Sum(nil)) != artifact.SHA256 {
		return "", e.failArtifact(ctx, job.ID, artifact.ID, errors.New("downloaded artifact SHA-256 does not match metadata"))
	}
	if err := renameSync(partPath, cachePath); err != nil {
		return "", err
	}
	return cachePath, e.Store.MarkSourceReady(ctx, job.ID, artifact.ID, cachePath)
}

func (e *Engine) recoverDelivery(ctx context.Context, job *v3store.Job, artifact v3store.Artifact, finalPath, partPath string) (bool, error) {
	if artifact.DeliverySHA == "" {
		return false, nil
	}
	exists, valid, err := existingFile(finalPath, artifact.DeliverySize, artifact.DeliverySHA)
	if err != nil {
		return false, err
	}
	if exists {
		if !valid {
			return false, e.failArtifact(ctx, job.ID, artifact.ID, errors.New("delivered file no longer matches its recorded digest"))
		}
		return true, e.Store.MarkDelivered(ctx, job.ID, artifact.ID)
	}
	exists, valid, err = existingFile(partPath, artifact.DeliverySize, artifact.DeliverySHA)
	if err != nil {
		return false, err
	}
	if exists && valid {
		if err := renameSync(partPath, finalPath); err != nil {
			return false, err
		}
		return true, e.Store.MarkDelivered(ctx, job.ID, artifact.ID)
	}
	if exists {
		if err := os.Remove(partPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

func (e *Engine) publish(ctx context.Context, job *v3store.Job, artifact v3store.Artifact, finalPath, partPath string) error {
	size, digest, err := digestFile(partPath)
	if err != nil || size <= 0 {
		return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("completed delivery output is empty or unreadable"))
	}
	if artifact.Kind == contracts.ArtifactVideo && (size != artifact.Size || digest != artifact.SHA256) {
		return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("direct video delivery does not match artifact metadata"))
	}
	exists, valid, err := existingFile(finalPath, size, digest)
	if err != nil {
		return err
	}
	if exists && !valid {
		return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("refusing to overwrite a different existing delivery"))
	}
	if err := e.Store.SetDeliveryDigest(ctx, job.ID, artifact.ID, finalPath, size, digest); err != nil {
		return err
	}
	if exists {
		return e.Store.MarkDelivered(ctx, job.ID, artifact.ID)
	}
	if err := renameSync(partPath, finalPath); err != nil {
		return err
	}
	return e.Store.MarkDelivered(ctx, job.ID, artifact.ID)
}

func (e *Engine) deliverVideo(ctx context.Context, job *v3store.Job, artifact v3store.Artifact, sourcePath, finalPath, partPath string) error {
	if artifact.DeliverySHA == "" {
		exists, valid, err := existingFile(finalPath, artifact.Size, artifact.SHA256)
		if err != nil {
			return err
		}
		if exists {
			if !valid {
				return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("refusing to overwrite an existing non-matching video"))
			}
			if err := e.Store.SetDeliveryDigest(ctx, job.ID, artifact.ID, finalPath, artifact.Size, artifact.SHA256); err != nil {
				return err
			}
			return e.Store.MarkDelivered(ctx, job.ID, artifact.ID)
		}
		exists, valid, err = existingFile(partPath, artifact.Size, artifact.SHA256)
		if err != nil {
			return err
		}
		if exists && !valid {
			if err := os.Remove(partPath); err != nil {
				return err
			}
		}
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	output, err := os.OpenFile(partPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		source.Close()
		return err
	}
	_, copyErr := io.Copy(output, source)
	if copyErr == nil {
		copyErr = output.Sync()
	}
	closeOutput := output.Close()
	closeSource := source.Close()
	if copyErr == nil {
		copyErr = closeOutput
	}
	if copyErr == nil {
		copyErr = closeSource
	}
	if copyErr != nil {
		return copyErr
	}
	return e.publish(ctx, job, artifact, finalPath, partPath)
}

func (e *Engine) deliverPlan(ctx context.Context, job *v3store.Job, artifact v3store.Artifact, sourcePath, finalPath, partPath string) error {
	if artifact.Size > maxPlanBytes {
		return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("slice plan exceeds the local size limit"))
	}
	if e.Renderer == nil {
		return errors.New("shared SlicePlan renderer is not configured")
	}
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	plan, err := sliceplan.Parse(data)
	if err != nil {
		return e.failArtifact(ctx, job.ID, artifact.ID, err)
	}
	declared := make(map[string]int64, len(job.Materials))
	localPaths := make(map[string]string, len(job.Materials))
	for _, material := range job.Materials {
		declared[material.ID] = material.DurationMS
		localPaths[material.ID] = material.Path
	}
	inputs := make(map[string]string, len(plan.Materials))
	for _, material := range plan.Materials {
		path := localPaths[material.ID]
		if path == "" {
			return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("slice plan references a material outside the job"))
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("slice plan local material is unavailable"))
		}
		inputs[material.ID] = path
	}
	if err := plan.Validate(declared, localPlanLimits); err != nil {
		return e.failArtifact(ctx, job.ID, artifact.ID, err)
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o700); err != nil {
		return err
	}
	// The shared renderer probes actual durations, validates again, and invokes
	// ffmpeg with an argument array. No plan path, shell, or free filter is used.
	if err := e.Renderer.Render(ctx, plan, inputs, partPath, localPlanLimits); err != nil {
		var temporary *TemporaryRendererError
		if errors.As(err, &temporary) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("SlicePlan validation or rendering failed"))
	}
	return e.publish(ctx, job, artifact, finalPath, partPath)
}

func (e *Engine) deliverArtifact(ctx context.Context, job *v3store.Job, artifact v3store.Artifact) error {
	if artifact.State == v3store.ArtifactDone {
		return nil
	}
	sourcePath, err := e.ensureSource(ctx, job, artifact)
	if err != nil {
		return err
	}
	finalPath, err := e.Store.DeliveryPath(job, artifact.ID)
	if err != nil {
		return e.failArtifact(ctx, job.ID, artifact.ID, err)
	}
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o700); err != nil {
		return err
	}
	partPath := finalPath + ".part"
	done, err := e.recoverDelivery(ctx, job, artifact, finalPath, partPath)
	if err != nil || done {
		return err
	}
	switch artifact.Kind {
	case contracts.ArtifactVideo:
		return e.deliverVideo(ctx, job, artifact, sourcePath, finalPath, partPath)
	case contracts.ArtifactSlicePlan:
		return e.deliverPlan(ctx, job, artifact, sourcePath, finalPath, partPath)
	default:
		return e.failArtifact(ctx, job.ID, artifact.ID, errors.New("unsupported artifact type"))
	}
}

func (e *Engine) deliverAll(ctx context.Context, localID string) error {
	job, err := e.Store.Get(ctx, localID)
	if err != nil {
		return err
	}
	if job.RemoteStatus != contracts.JobSucceeded || len(job.Artifacts) == 0 {
		return errors.New("succeeded job has no deliverable artifacts")
	}
	for _, artifact := range job.Artifacts {
		if err := e.deliverArtifact(ctx, job, artifact); err != nil {
			return err
		}
	}
	updated, err := e.Store.Get(ctx, localID)
	if err != nil {
		return err
	}
	if updated.Status != contracts.JobSucceeded {
		return errors.New("artifact delivery did not reach a recorded successful state")
	}
	return nil
}

func (e *Engine) DeliveryDigest(path string) (int64, string, error) {
	if filepath.Clean(path) == "." {
		return 0, "", errors.New("delivery path is invalid")
	}
	return digestFile(path)
}
