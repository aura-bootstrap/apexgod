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
	"fengshen-slicer/generation_server/renderer"
	"fengshen-slicer/generation_server/sliceplan"
)

type DurationProber interface {
	ProbeDuration(context.Context, string) (int64, error)
}

type PlanRenderer interface {
	Render(context.Context, *sliceplan.Plan, map[string]string, string, sliceplan.Limits) error
}

// ArtifactManager is the only component that turns provider streams into local
// files. Production rendering always uses the shared argv renderer.
type ArtifactManager struct {
	Root     string
	Prober   DurationProber
	Renderer PlanRenderer
}

func NewArtifactManager(root string, tools Toolchain) *ArtifactManager {
	return &ArtifactManager{
		Root: root, Prober: tools,
		Renderer: &renderer.Renderer{FFmpegPath: tools.FFmpegPath, FFprobePath: tools.FFprobePath},
	}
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

func checkDeclaredMaterialSet(plan *sliceplan.Plan, materials []LocalMaterial) error {
	expected := make(map[string]struct{}, len(materials))
	for _, material := range materials {
		expected[material.ID] = struct{}{}
	}
	actual := make(map[string]struct{}, len(plan.Materials))
	for _, material := range plan.Materials {
		if _, duplicate := actual[material.ID]; duplicate {
			return fmt.Errorf("duplicate plan material %q", material.ID)
		}
		actual[material.ID] = struct{}{}
	}
	for id := range expected {
		if _, ok := actual[id]; !ok {
			return fmt.Errorf("plan does not declare local material %q", id)
		}
	}
	for id := range actual {
		if _, ok := expected[id]; !ok {
			return fmt.Errorf("plan declares unrequested material %q", id)
		}
	}
	return nil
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

// Deliver validates exactly one provider artifact, closes every stream on every
// path, and publishes a local delivery only after all integrity checks pass.
func (m *ArtifactManager) Deliver(ctx context.Context, job *Job, sources []contracts.ArtifactSource) (record ArtifactRecord, err error) {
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
	if !contracts.ValidIdentifier(source.SourceID) || source.Kind != contracts.ArtifactKind(job.Config.Fake.ArtifactKind) ||
		!job.Config.Policy().AllowsArtifact(source.Kind) {
		return record, contractError(contracts.CodeArtifactInvalid, "artifact source id or kind violates the immutable policy", nil)
	}
	expectedSchema := contracts.VideoSchemaV1
	if source.Kind == contracts.ArtifactSlicePlan {
		expectedSchema = contracts.SlicePlanSchemaV1
	}
	if source.SchemaVersion != expectedSchema {
		return record, contractError(contracts.CodeArtifactInvalid, "unsupported artifact schema", nil)
	}
	if source.Size < 0 || source.Size > job.Config.Render.MaxArtifactBytes || !validDigest(source.SHA256) {
		return record, contractError(contracts.CodeArtifactInvalid, "invalid artifact size or SHA-256 declaration", nil)
	}
	readLimit := source.Size
	if readLimit > job.Config.Render.MaxArtifactBytes {
		readLimit = job.Config.Render.MaxArtifactBytes
	}
	readLimit++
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
	record = ArtifactRecord{
		ID: "artifact-1", Kind: source.Kind, SchemaVersion: source.SchemaVersion,
		Size: source.Size, SHA256: actualSHA,
	}
	if source.Kind == contracts.ArtifactVideo {
		output := filepath.Join(dir, "delivery.mp4")
		if err := writeAtomic(output, data, 0o600); err != nil {
			return ArtifactRecord{}, contractError(contracts.CodeInternal, "cannot persist video delivery", err)
		}
		size, sha, err := hashLocalFile(output)
		if err != nil {
			return ArtifactRecord{}, contractError(contracts.CodeInternal, "cannot verify video delivery", err)
		}
		record.SourcePath, record.DeliveryPath = output, output
		record.DeliverySize, record.DeliverySHA256 = size, sha
		return record, nil
	}

	plan, parseErr := sliceplan.Parse(data)
	if parseErr != nil {
		return ArtifactRecord{}, contractError(contracts.CodeSlicePlanInvalid, "strict slice plan parsing failed", parseErr)
	}
	if err := checkDeclaredMaterialSet(plan, job.Materials); err != nil {
		return ArtifactRecord{}, contractError(contracts.CodeSlicePlanInvalid, "slice plan material declaration mismatch", err)
	}
	if m.Prober == nil || m.Renderer == nil {
		return ArtifactRecord{}, contractError(contracts.CodeInternal, "local slice plan tools are not configured", nil)
	}
	actualDurations := make(map[string]int64, len(job.Materials))
	inputs := make(map[string]string, len(job.Materials))
	for _, material := range job.Materials {
		duration, probeErr := m.Prober.ProbeDuration(ctx, material.Path)
		if probeErr != nil || duration <= 0 || duration > job.Config.Render.MaxSourceDurationMS {
			return ArtifactRecord{}, contractError(contracts.CodeSlicePlanInvalid, "actual local material duration is unavailable or outside policy", probeErr)
		}
		actualDurations[material.ID] = duration
		inputs[material.ID] = material.Path
	}
	limits := sliceplan.LimitsFromPolicy(job.Config.Policy())
	if err := plan.Validate(actualDurations, limits); err != nil {
		return ArtifactRecord{}, contractError(contracts.CodeSlicePlanInvalid, "slice plan whitelist/time/resource validation failed", err)
	}
	sourcePath := filepath.Join(dir, "source-plan.json")
	if err := writeAtomic(sourcePath, data, 0o600); err != nil {
		return ArtifactRecord{}, contractError(contracts.CodeInternal, "cannot persist validated source plan", err)
	}
	output := filepath.Join(dir, "delivery.mp4")
	if err := m.Renderer.Render(ctx, plan, inputs, output, limits); err != nil {
		return ArtifactRecord{}, contractError(contracts.CodeInternal, "controlled local slice plan rendering failed", err)
	}
	size, sha, hashErr := hashLocalFile(output)
	if hashErr != nil {
		return ArtifactRecord{}, contractError(contracts.CodeInternal, "cannot verify rendered delivery", hashErr)
	}
	record.SourcePath, record.DeliveryPath = sourcePath, output
	record.DeliverySize, record.DeliverySHA256 = size, sha
	return record, nil
}
