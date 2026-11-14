package userapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fengshen-slicer/engine/highlight/domain"
	"fengshen-slicer/engine/highlight/media"
	"fengshen-slicer/engine/internal/user/engine"
)

type sourceEvidenceMedia struct {
	highlightTaskMedia
	reusable bool
	verifies int
	exports  []media.ExportRequest
}

func (m *sourceEvidenceMedia) VerifySource(context.Context, string, float64) (media.Info, error) {
	m.verifies++
	if !m.reusable && len(m.exports) == 0 {
		return media.Info{}, errors.New("missing raw")
	}
	return media.Info{}, nil
}
func (m *sourceEvidenceMedia) ExportClip(_ context.Context, r media.ExportRequest) error {
	m.exports = append(m.exports, r)
	return nil
}
func TestPrepareHighlightSourceEvidence(t *testing.T) {
	for _, tc := range []struct {
		name                                                  string
		center, reusable, nilCut, stale, wrongRange, fallback bool
		wantErr                                               bool
	}{
		{name: "center nil even reusable", center: true, reusable: true, nilCut: true, wantErr: true},
		{name: "center fallback nil export", center: true, nilCut: true, fallback: true},
		{name: "center fallback nil reuse", center: true, reusable: true, nilCut: true, fallback: true},
		{name: "stale reusable", center: true, reusable: true, stale: true, wantErr: true},
		{name: "stale export", center: true, stale: true, wantErr: true},
		{name: "range mismatch", center: true, reusable: true, wrongRange: true, wantErr: true},
		{name: "exact export", center: true},
		{name: "exact reuse", center: true, reusable: true},
		{name: "legacy nil reuse", nilCut: true, reusable: true},
		{name: "legacy nil export", nilCut: true},
		{name: "optional evidence export"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source.mp4")
			if err := os.WriteFile(path, []byte("source"), 0600); err != nil {
				t.Fatal(err)
			}
			version, err := media.SourceVersion(path)
			if err != nil {
				t.Fatal(err)
			}
			cut := &domain.SourceCutEvidence{Schema: 1, SourceVersion: version, TimeBaseNum: 1, TimeBaseDen: 25, StartPTS: "25", EndPTS: "75", StartSeconds: 1, EndSeconds: 3, FrameSHA256: "frames"}
			source := engine.SourceVersion{SourcePath: path, Path: filepath.Join(t.TempDir(), "raw.mp4"), SourceStart: 1, SourceEnd: 3, SourceCut: cut, SourceIdentity: version}
			if tc.nilCut {
				source.SourceCut = nil
			}
			source.CandidateFallback = tc.fallback
			if tc.stale {
				if err := os.WriteFile(path, []byte("changed source size"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.wrongRange {
				source.SourceEnd = 4
			}
			client := &sourceEvidenceMedia{reusable: tc.reusable}
			got, err := prepareHighlightSource(context.Background(), client, source, tc.center)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v wantErr=%v", err, tc.wantErr)
			}
			if tc.wantErr {
				if client.verifies != 0 || len(client.exports) != 0 {
					t.Fatal("invalid evidence reached reuse/export")
				}
				return
			}
			if got.SourceCut != source.SourceCut {
				t.Fatal("evidence changed")
			}
			wantExports := 1
			if tc.reusable {
				wantExports = 0
			}
			if len(client.exports) != wantExports {
				t.Fatalf("exports=%d", len(client.exports))
			}
			if wantExports == 1 {
				r := client.exports[0]
				if r.SourceCut != source.SourceCut || r.SourceVersion != version || r.StartSec != 1 || r.EndSec != 3 {
					t.Fatalf("request=%+v", r)
				}
				if client.verifies != 2 {
					t.Fatal("post-export verification missing")
				}
			}
		})
	}
}
