package episode

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"fengshen-slicer/engine/highlight/domain"
)

func writeEpisodeFile(t *testing.T, directory, name, content string) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFromFilesMatchesDirectoryOrderingAndIdentity(t *testing.T) {
	directory := t.TempDir()
	first := writeEpisodeFile(t, directory, "第10集.mkv", "ten")
	second := writeEpisodeFile(t, directory, "EP02.mp4", "two")
	third := writeEpisodeFile(t, directory, "part1.mov", "one")

	explicit, err := FromFiles([]string{first, third, second})
	if err != nil {
		t.Fatalf("FromFiles() error = %v", err)
	}
	scanned, warnings, err := Scan(directory)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Scan() warnings = %v, error = %v", warnings, err)
	}
	if !reflect.DeepEqual(explicit, scanned) {
		t.Fatalf("explicit and scanned episodes differ:\nexplicit=%+v\nscanned=%+v", explicit, scanned)
	}
	gotNumbers := []int{explicit[0].EpisodeNumber, explicit[1].EpisodeNumber, explicit[2].EpisodeNumber}
	if !reflect.DeepEqual(gotNumbers, []int{1, 2, 10}) {
		t.Fatalf("episode order = %v", gotNumbers)
	}
	for _, episode := range explicit {
		if !filepath.IsAbs(episode.VideoPath) {
			t.Fatalf("explicit path is not absolute: %q", episode.VideoPath)
		}
	}
}

func TestFromFilesRejectsInvalidAndDuplicateInputs(t *testing.T) {
	directory := t.TempDir()
	first := writeEpisodeFile(t, directory, "EP01.mp4", "first")
	duplicate := writeEpisodeFile(t, directory, "第1集.mkv", "duplicate")
	unsupported := writeEpisodeFile(t, directory, "EP02.txt", "text")
	unknown := writeEpisodeFile(t, directory, "unknown.mp4", "unknown")

	tests := []struct {
		name  string
		paths []string
	}{
		{name: "duplicate", paths: []string{first, duplicate}},
		{name: "unsupported extension", paths: []string{unsupported}},
		{name: "unknown number", paths: []string{unknown}},
		{name: "directory", paths: []string{directory}},
		{name: "missing", paths: []string{filepath.Join(directory, "EP99.mp4")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := FromFiles(tt.paths); err == nil {
				t.Fatalf("FromFiles(%v) error = nil", tt.paths)
			}
		})
	}
	if _, err := FromFiles([]string{first, duplicate}); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate error = %v", err)
	}
}

func TestFingerprintIsOrderedAndChangesWithFileIdentity(t *testing.T) {
	directory := t.TempDir()
	firstPath := writeEpisodeFile(t, directory, "EP01.mp4", "first")
	secondPath := writeEpisodeFile(t, directory, "EP02.mp4", "second")
	stamp := time.Unix(1_700_000_000, 123456789)
	for _, path := range []string{firstPath, secondPath} {
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	episodes := []domain.Episode{{EpisodeNumber: 2, VideoPath: secondPath}, {EpisodeNumber: 1, VideoPath: firstPath}}
	original := append([]domain.Episode(nil), episodes...)
	fingerprint, err := Fingerprint(episodes)
	if err != nil {
		t.Fatal(err)
	}
	if len(fingerprint) != 64 {
		t.Fatalf("fingerprint length = %d, want SHA-256 hex", len(fingerprint))
	}
	reversed, err := Fingerprint([]domain.Episode{episodes[1], episodes[0]})
	if err != nil || reversed != fingerprint {
		t.Fatalf("order changed fingerprint: %q vs %q, error = %v", fingerprint, reversed, err)
	}
	if !reflect.DeepEqual(episodes, original) {
		t.Fatalf("Fingerprint mutated input: %+v", episodes)
	}

	if err := os.WriteFile(firstPath, []byte("changed-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedStamp := stamp.Add(time.Second)
	if err := os.Chtimes(firstPath, changedStamp, changedStamp); err != nil {
		t.Fatal(err)
	}
	changed, err := Fingerprint(episodes)
	if err != nil {
		t.Fatal(err)
	}
	if changed == fingerprint {
		t.Fatal("fingerprint did not change after file identity changed")
	}
	if _, err := Fingerprint([]domain.Episode{{EpisodeNumber: 1, VideoPath: filepath.Join(directory, "missing.mp4")}}); err == nil {
		t.Fatal("Fingerprint accepted a missing file")
	}
}

func TestFromFilesExistingSkipsMissingButKeepsStrictValidation(t *testing.T) {
	directory := t.TempDir()
	ep1 := writeEpisodeFile(t, directory, "剧_第001集.mp4", "one")
	ep3 := writeEpisodeFile(t, directory, "剧_第003集.mp4", "three")
	missing := filepath.Join(directory, "剧_第002集.mp4")

	if _, err := FromFiles([]string{ep1, missing}); err == nil {
		t.Fatal("FromFiles must still fail on missing path")
	}
	got, err := FromFilesExisting([]string{ep3, missing, ep1})
	if err != nil {
		t.Fatalf("FromFilesExisting failed: %v", err)
	}
	if len(got) != 2 || got[0].EpisodeNumber != 1 || got[1].EpisodeNumber != 3 {
		t.Fatalf("unexpected surviving episodes: %+v", got)
	}
	dup := filepath.Join(directory, "副本_第001集.mp4")
	writeEpisodeFile(t, directory, "副本_第001集.mp4", "dup")
	if _, err := FromFilesExisting([]string{ep1, dup}); err == nil {
		t.Fatal("duplicate episode number among surviving files must fail")
	}
}
