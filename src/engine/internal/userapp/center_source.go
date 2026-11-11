package userapp

import (
	"context"
	"fmt"

	"fengshen-slicer/generation_server/highlight/media"
	"fengshen-slicer/engine/internal/user/engine"
)

// validateHighlightSourceIdentity uses the shared size:mtime contract, not a content hash.
func validateHighlightSourceIdentity(source engine.SourceVersion, requireEvidence bool) error {
	e := source.SourceCut
	if e == nil {
		if requireEvidence {
			return fmt.Errorf("center source cut evidence missing")
		}
		return nil
	}
	if e.Schema != 1 || e.SourceVersion == "" || e.SourceVersion != source.SourceIdentity || e.StartSeconds != source.SourceStart || e.EndSeconds != source.SourceEnd {
		return fmt.Errorf("source cut evidence mismatch")
	}
	version, err := media.SourceVersion(source.SourcePath)
	if err != nil {
		return fmt.Errorf("source identity: %w", err)
	}
	if version != source.SourceIdentity {
		return fmt.Errorf("source cut identity changed")
	}
	return nil
}

func prepareHighlightSource(ctx context.Context, client highlightTaskMedia, source engine.SourceVersion, requireEvidence bool) (engine.SourceVersion, error) {
	if err := validateHighlightSourceIdentity(source, requireEvidence); err != nil {
		return source, err
	}
	if _, err := client.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); err == nil {
		return source, nil
	}
	if err := client.ExportClip(ctx, media.ExportRequest{
		SourcePath: source.SourcePath, OutputPath: source.Path, StartSec: source.SourceStart, EndSec: source.SourceEnd,
		SourceCut: source.SourceCut, SourceVersion: source.SourceIdentity,
	}); err != nil {
		return source, err
	}
	if _, err := client.VerifySource(ctx, source.Path, source.SourceEnd-source.SourceStart); err != nil {
		return source, err
	}
	return source, nil
}
