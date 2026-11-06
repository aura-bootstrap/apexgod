package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/generation_server/highlight/domain"
)

var fixedTime = time.Date(2026, time.November, 4, 23, 16, 17, 999, time.FixedZone("test", 8*60*60))

func testConfig(output string, probe ProbeFunc) Config {
	return Config{
		OutputFolder: output,
		Probe:        probe,
		Now:          func() time.Time { return fixedTime },
		Random:       bytes.NewReader(bytes.Repeat([]byte{0x01, 0x02}, 20)),
	}
}

func validClip(episode int, start float64, title, path string) domain.HighlightSegment {
	return domain.HighlightSegment{
		EpisodeNumber: episode,
		StartSec:      start,
		EndSec:        start + 1,
		Title:         title,
		FinalScore:    0.9,
		Reason:        "完整理由",
		Tags:          []string{"冲突"},
		ClipPath:      path,
	}
}

func writeClip(t *testing.T, output, name, contents string) string {
	t.Helper()
	work := filepath.Join(output, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(work, name)
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSaveSortsNamesAndWritesCompleteJSON(t *testing.T) {
	output := t.TempDir()
	first := writeClip(t, output, "first.mp4", "first")
	second := writeClip(t, output, "second.mp4", "second")
	third := writeClip(t, output, "third.mp4", "third")
	probe := func(context.Context, string) (float64, error) { return 2.5, nil }
	saver, err := NewSaver(testConfig(output, probe))
	if err != nil {
		t.Fatal(err)
	}
	summary := domain.NewAnalysisSummary(2, 0.7, 0.8)
	summary.ProcessedEpisodes = 2
	summary.Candidates = 1
	summary.ReturnedEvents = 3
	summary.AcceptedEvents = 3
	summary.RejectedEvents["low_score"] = 1
	summary.CandidateAudits = append(summary.CandidateAudits, domain.CandidateAudit{
		EpisodeNumber: 1, CandidateIndex: 0, StartSec: 0, EndSec: 60,
		Decisions: []domain.EventDecision{{EventIndex: 0, Outcome: "accepted", Reason: "ok"}},
	})
	result, err := saver.Save(context.Background(), SaveRequest{
		SourceFolder: "D:/source",
		Highlights: []domain.HighlightSegment{
			validClip(2, 2, "第二集", third),
			validClip(1, 5, "后一个", second),
			validClip(1, 1, "<前一个>", first),
		},
		Warnings:      []string{"扫描警告"},
		EpisodeErrors: []string{"第 3 集失败"},
		Summary:       summary,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.SavedEvents != 3 || result.Summary.SaveFailedEvents != 0 {
		t.Fatalf("unexpected save counts: %+v", result.Summary)
	}
	if result.Manifest.CreatedAt != fixedTime.UTC().Format(time.RFC3339) {
		t.Fatalf("created_at = %q", result.Manifest.CreatedAt)
	}
	wantSet := "高光片段/20261104_151617_0102"
	if result.Manifest.HighlightSetFolder != wantSet {
		t.Fatalf("set folder = %q, want %q", result.Manifest.HighlightSetFolder, wantSet)
	}
	if len(result.Manifest.Clips) != 3 {
		t.Fatalf("clips = %d", len(result.Manifest.Clips))
	}
	wantNames := []string{"E001_highlight_001.mp4", "E001_highlight_002.mp4", "E002_highlight_001.mp4"}
	wantTitles := []string{"<前一个>", "后一个", "第二集"}
	for i, clip := range result.Manifest.Clips {
		if clip.GlobalSequence != i+1 || clip.Filename != wantNames[i] || clip.Title != wantTitles[i] {
			t.Errorf("clip %d = %+v", i, clip)
		}
		if clip.EpisodeSequence != map[int]int{0: 1, 1: 2, 2: 1}[i] {
			t.Errorf("clip %d episode sequence = %d", i, clip.EpisodeSequence)
		}
		if clip.RelativePath != wantSet+"/"+wantNames[i] || clip.DurationSec != 2.5 {
			t.Errorf("clip %d path/duration = %+v", i, clip)
		}
		if contents, err := os.ReadFile(filepath.Join(result.HighlightSetFolder, clip.Filename)); err != nil || len(contents) == 0 {
			t.Errorf("saved clip %d: contents=%q err=%v", i, contents, err)
		}
	}
	for _, source := range []string{first, second, third} {
		if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("renamed source remains %q: %v", source, err)
		}
	}
	if len(result.Manifest.Warnings) != 1 || len(result.Manifest.EpisodeErrors) != 1 || len(result.Manifest.AnalysisSummary.CandidateAudits) != 1 {
		t.Fatalf("manifest diagnostics were lost: %+v", result.Manifest)
	}

	manifestBytes, err := os.ReadFile(result.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	manifestText := string(manifestBytes)
	if !strings.Contains(manifestText, "<前一个>") || strings.Contains(manifestText, `\u003c`) {
		t.Fatalf("HTML escaping was not disabled: %s", manifestText)
	}
	if !strings.Contains(manifestText, "冲突") || !strings.Contains(manifestText, "\n  \"created_at\"") {
		t.Fatalf("manifest is not indented UTF-8 JSON: %s", manifestText)
	}
	var decoded domain.HighlightManifest
	if err := json.Unmarshal(manifestBytes, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.SourceFolder != "D:/source" || decoded.AnalysisSummary.RejectedEvents["low_score"] != 1 {
		t.Fatalf("decoded fields differ: %+v", decoded)
	}
	summaryBytes, err := os.ReadFile(result.SummaryPath)
	if err != nil {
		t.Fatal(err)
	}
	var decodedSummary domain.AnalysisSummary
	if err := json.Unmarshal(summaryBytes, &decodedSummary); err != nil {
		t.Fatal(err)
	}
	if decodedSummary.SavedEvents != 3 || len(decodedSummary.CandidateAudits) != 1 || decodedSummary.CandidateAudits[0].Decisions[0].Outcome != "accepted" {
		t.Fatalf("summary fields differ: %+v", decodedSummary)
	}
	temps, err := filepath.Glob(filepath.Join(result.HighlightSetFolder, ".json-*.tmp"))
	if err != nil || len(temps) != 0 {
		t.Fatalf("atomic temporary files remain: %v %v", temps, err)
	}
}

func TestSaveEmptyWritesOnlyDiagnosticSummary(t *testing.T) {
	output := t.TempDir()
	saver, err := NewSaver(testConfig(output, func(context.Context, string) (float64, error) {
		t.Fatal("probe should not be called")
		return 0, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	summary := domain.NewAnalysisSummary(1, 0.7, 0.8)
	summary.PreparationFailure = "ai_unavailable"
	summary.UnprocessedEpisodes = 1
	result, err := saver.Save(context.Background(), SaveRequest{Summary: summary, Warnings: []string{"warning"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.DiagnosticsFolder == "" || result.HighlightSetFolder != "" || result.Summary.SavedEvents != 0 {
		t.Fatalf("unexpected empty result: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(output, highlightParentName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty highlight parent exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(result.DiagnosticsFolder, "highlights.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty diagnostic unexpectedly has manifest: %v", err)
	}
	contents, err := os.ReadFile(result.SummaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), `"preparation_failure": "ai_unavailable"`) ||
		!strings.Contains(string(contents), `"candidate_audits": []`) ||
		!strings.Contains(string(contents), `"rejected_events": {}`) {
		t.Fatalf("diagnostic fields incomplete: %s", contents)
	}
}

func TestSaveFailureContinuesAndRenumbersSavedClips(t *testing.T) {
	output := t.TempDir()
	bad := writeClip(t, output, "bad.mp4", "bad")
	good := writeClip(t, output, "good.mp4", "good")
	saver, err := NewSaver(testConfig(output, func(_ context.Context, path string) (float64, error) {
		if path == bad {
			return 0, errors.New("probe failed")
		}
		return 4.75, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	result, err := saver.Save(context.Background(), SaveRequest{Highlights: []domain.HighlightSegment{
		validClip(1, 1, "坏片段", bad),
		validClip(1, 2, "好片段", good),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.SavedEvents != 1 || result.Summary.SaveFailedEvents != 1 || len(result.Warnings) != 1 {
		t.Fatalf("failure accounting = %+v, warnings=%v", result.Summary, result.Warnings)
	}
	clip := result.Manifest.Clips[0]
	if clip.Filename != "E001_highlight_001.mp4" || clip.Title != "好片段" || clip.DurationSec != 4.75 {
		t.Fatalf("saved clip = %+v", clip)
	}
	if _, err := os.Stat(filepath.Join(result.HighlightSetFolder, "E001_highlight_002.mp4")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected second formal clip: %v", err)
	}
}

func TestFailedMoveLeavesNoPermanentOrEmptyDirectory(t *testing.T) {
	output := t.TempDir()
	source := writeClip(t, output, "source.mp4", "source")
	config := testConfig(output, func(context.Context, string) (float64, error) { return 1, nil })
	config.Rename = func(_, destination string) error {
		if err := os.WriteFile(destination, []byte("partial"), 0o600); err != nil {
			return err
		}
		if err := os.Remove(source); err != nil {
			return err
		}
		return errors.New("injected rename failure")
	}
	saver, err := NewSaver(config)
	if err != nil {
		t.Fatal(err)
	}
	result, err := saver.Save(context.Background(), SaveRequest{Highlights: []domain.HighlightSegment{
		validClip(1, 1, "失败", source),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.SavedEvents != 0 || result.Summary.SaveFailedEvents != 1 || result.DiagnosticsFolder == "" {
		t.Fatalf("failed move result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(output, highlightParentName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial/empty highlight directory remains: %v", err)
	}
}

func TestRenameFallsBackToVerifiedCopy(t *testing.T) {
	output := t.TempDir()
	source := writeClip(t, output, "source.mp4", "media bytes")
	config := testConfig(output, func(context.Context, string) (float64, error) { return 3.25, nil })
	config.Rename = func(_, _ string) error { return errors.New("different volume") }
	saver, err := NewSaver(config)
	if err != nil {
		t.Fatal(err)
	}
	result, err := saver.Save(context.Background(), SaveRequest{Highlights: []domain.HighlightSegment{
		validClip(1, 1, "复制", source),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.SavedEvents != 1 || result.Manifest.Clips[0].DurationSec != 3.25 {
		t.Fatalf("copy fallback result = %+v", result)
	}
	destination := filepath.Join(result.HighlightSetFolder, result.Manifest.Clips[0].Filename)
	contents, err := os.ReadFile(destination)
	if err != nil || string(contents) != "media bytes" {
		t.Fatalf("copied contents = %q, err=%v", contents, err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copied source remains: %v", err)
	}
	partials, err := filepath.Glob(filepath.Join(result.HighlightSetFolder, ".clip-*.partial"))
	if err != nil || len(partials) != 0 {
		t.Fatalf("partial files remain: %v %v", partials, err)
	}
}

func TestInvalidDurationDoesNotCreateHighlightDirectory(t *testing.T) {
	output := t.TempDir()
	source := writeClip(t, output, "source.mp4", "source")
	saver, err := NewSaver(testConfig(output, func(context.Context, string) (float64, error) {
		return math.NaN(), nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	result, err := saver.Save(context.Background(), SaveRequest{Highlights: []domain.HighlightSegment{
		validClip(1, 1, "无效", source),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Summary.SaveFailedEvents != 1 || result.DiagnosticsFolder == "" {
		t.Fatalf("invalid duration result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(output, highlightParentName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("highlight directory remains: %v", err)
	}
}

func TestUniqueDirectorySkipsCollision(t *testing.T) {
	output := t.TempDir()
	source := writeClip(t, output, "source.mp4", "source")
	collision := filepath.Join(output, highlightParentName, "20261104_151617_0102")
	if err := os.MkdirAll(collision, 0o755); err != nil {
		t.Fatal(err)
	}
	config := testConfig(output, func(context.Context, string) (float64, error) { return 1, nil })
	config.Random = bytes.NewReader([]byte{0x01, 0x02, 0x03, 0x04})
	saver, err := NewSaver(config)
	if err != nil {
		t.Fatal(err)
	}
	result, err := saver.Save(context.Background(), SaveRequest{Highlights: []domain.HighlightSegment{
		validClip(1, 1, "唯一", source),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(result.HighlightSetFolder) != "20261104_151617_0304" {
		t.Fatalf("unique directory = %q", result.HighlightSetFolder)
	}
}

func TestWriteJSONAtomicFailureLeavesNoTemporaryFile(t *testing.T) {
	output := t.TempDir()
	path := filepath.Join(output, "nested", "value.json")
	if err := WriteJSONAtomic(path, map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("unsupported JSON value should fail")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target exists after failed write: %v", err)
	}
	temps, err := filepath.Glob(filepath.Join(output, "nested", ".json-*.tmp"))
	if err != nil || len(temps) != 0 {
		t.Fatalf("temporary JSON remains: %v %v", temps, err)
	}
	if err := WriteJSONAtomic(path, map[string]string{"text": "<中文>"}); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "{\n  \"text\": \"<中文>\"\n}\n" {
		t.Fatalf("atomic JSON bytes = %q", contents)
	}
}
