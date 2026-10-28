package v3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"fengshen-slicer/generation_server/contracts"
)

// ArtifactManager is the only component that turns fake provider streams into
// local files. It never invokes ffmpeg, a renderer, or a V2 pipeline.
type ArtifactManager struct {
	Root string
}

func NewArtifactManager(root string) *ArtifactManager {
	return &ArtifactManager{Root: root}
}

func contractError(code contracts.ErrorCode, message string, cause error) *contracts.Error {
	return &contracts.Error{Code: code, Message: message, Cause: cause}
}

func (m *ArtifactManager) jobDir(jobID string) (string, error) {
	if !contracts.ValidIdentifier(jobID) {
		return "", errors.New("invalid local job id")
	}
	root, err := filepath.Abs(m.Root)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, jobID)
	relative, err := filepath.Rel(root, dir)
	if err != nil || relative == "." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || relative == ".." {
		return "", errors.New("job artifact path escapes the V3 root")
	}
	return dir, nil
}

func readAndClose(source *contracts.ArtifactSource, limit int64) ([]byte, error) {
	if source.Content == nil {
		return nil, errors.New("artifact content stream is nil")
	}
	data, readErr := io.ReadAll(io.LimitReader(source.Content, limit))
	closeErr := source.Content.Close()
	source.Content = nil
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, fmt.Errorf("artifact stream close failed: %w", closeErr)
	}
	return data, nil
}

func validDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

func hashLocalFile(path string) (int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return 0, "", errors.New("local delivery is not a non-empty regular file")
	}
	hash := sha256.New()
	written, err := io.Copy(hash, file)
	if err != nil {
		return 0, "", err
	}
	if written != info.Size() {
		return 0, "", errors.New("local delivery changed while hashing")
	}
	return written, hex.EncodeToString(hash.Sum(nil)), nil
}

// Deliver validates exactly one video artifact, closes every stream on every
// path, and publishes a local delivery only after all integrity checks pass.
func (m *ArtifactManager) Deliver(_ context.Context, job *Job, sources []contracts.ArtifactSource) (record ArtifactRecord, err error) {
	dir, err := m.jobDir(job.ID)
	if err != nil {
		return record, contractError(contracts.CodeArtifactInvalid, "invalid local artifact destination", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	closed := make([]bool, len(sources))
	defer func() {
		for index := range sources {
			if !closed[index] && sources[index].Content != nil {
				_ = sources[index].Content.Close()
				sources[index].Content = nil
				closed[index] = true
			}
		}
	}()
	if len(sources) != 1 {
		return record, contractError(contracts.CodeArtifactInvalid, "V3 experiments require exactly one artifact", nil)
	}
	source := &sources[0]
	if !contracts.ValidIdentifier(source.SourceID) || source.Kind != contracts.ArtifactVideo {
		return record, contractError(contracts.CodeArtifactInvalid, "artifact source id or video-only kind violates the immutable policy", nil)
	}
	if source.SchemaVersion != contracts.VideoSchemaV1 {
		return record, contractError(contracts.CodeArtifactInvalid, "unsupported artifact schema", nil)
	}
	if source.Size < 0 || source.Size > job.Config.Render.MaxArtifactBytes || !validDigest(source.SHA256) {
		return record, contractError(contracts.CodeArtifactInvalid, "invalid artifact size or SHA-256 declaration", nil)
	}
	readLimit := source.Size + 1
	data, readErr := readAndClose(source, readLimit)
	closed[0] = true
	if readErr != nil {
		return record, contractError(contracts.CodeArtifactInvalid, "artifact stream read/close failed", readErr)
	}
	if int64(len(data)) != source.Size || int64(len(data)) > job.Config.Render.MaxArtifactBytes {
		return record, contractError(contracts.CodeArtifactInvalid, "artifact byte count does not match its declaration", nil)
	}
	digest := sha256.Sum256(data)
	actualSHA := hex.EncodeToString(digest[:])
	if !strings.EqualFold(actualSHA, source.SHA256) {
		return record, contractError(contracts.CodeArtifactInvalid, "artifact SHA-256 mismatch", nil)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return record, contractError(contracts.CodeInternal, "cannot create V3 artifact directory", err)
	}
	output := filepath.Join(dir, "delivery.mp4")
	if err := writeAtomic(output, data, 0o600); err != nil {
		return ArtifactRecord{}, contractError(contracts.CodeInternal, "cannot persist video delivery", err)
	}
	size, sha, err := hashLocalFile(output)
	if err != nil {
		return ArtifactRecord{}, contractError(contracts.CodeInternal, "cannot verify video delivery", err)
	}
	return ArtifactRecord{
		ID: "artifact-1", Kind: contracts.ArtifactVideo, SchemaVersion: contracts.VideoSchemaV1,
		Size: source.Size, SHA256: actualSHA, SourcePath: output, DeliveryPath: output,
		DeliverySize: size, DeliverySHA256: sha,
	}, nil
}
