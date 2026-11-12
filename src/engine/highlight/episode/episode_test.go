package episode

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestExtractNumber(t *testing.T) {
	tests := []struct {
		name     string
		fileName string
		want     int
		wantOK   bool
	}{
		{name: "Chinese", fileName: "第1集.mp4", want: 1, wantOK: true},
		{name: "Chinese spaces and leading zeroes", fileName: "第 0023 集 最终版.MKV", want: 23, wantOK: true},
		{name: "Chinese precedence", fileName: "第2集_part9.mp4", want: 2, wantOK: true},
		{name: "uppercase EP", fileName: "EP001.mp4", want: 1, wantOK: true},
		{name: "lowercase ep within name", fileName: "show-ep12-final.mov", want: 12, wantOK: true},
		{name: "uppercase E", fileName: "E08.mkv", want: 8, wantOK: true},
		{name: "lowercase e with separator", fileName: "show_e-7.avi", want: 7, wantOK: true},
		{name: "part", fileName: "part9.mp4", want: 9, wantOK: true},
		{name: "uppercase PART with spaces", fileName: "PART 0010.m4v", want: 10, wantOK: true},
		{name: "plain number", fileName: "0001.mp4", want: 1, wantOK: true},
		{name: "plain maximum", fileName: "9999.MP4", want: 9999, wantOK: true},
		{name: "full path", fileName: filepath.Join("folder", "第42集.mp4"), want: 42, wantOK: true},
		{name: "skip zero Chinese match", fileName: "第0集_ep2.mp4", want: 2, wantOK: true},
		{name: "empty", fileName: "", wantOK: false},
		{name: "no number", fileName: "episode.mp4", wantOK: false},
		{name: "Chinese zero", fileName: "第0集.mp4", wantOK: false},
		{name: "tagged zero", fileName: "EP0000.mp4", wantOK: false},
		{name: "plain zero", fileName: "0000.mp4", wantOK: false},
		{name: "Chinese too many digits", fileName: "第10000集.mp4", wantOK: false},
		{name: "ep too many digits", fileName: "ep12345.mp4", wantOK: false},
		{name: "e too many digits", fileName: "e99999.mp4", wantOK: false},
		{name: "part too many digits", fileName: "part00000.mp4", wantOK: false},
		{name: "plain too many digits", fileName: "12345.mp4", wantOK: false},
		{name: "missing tagged digits", fileName: "part-final.mp4", wantOK: false},
		{name: "not purely numeric", fileName: "001-final.mp4", wantOK: false},
		{name: "full width digits unsupported", fileName: "第１集.mp4", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ExtractNumber(tt.fileName)
			if ok != tt.wantOK || got != tt.want {
				t.Fatalf("ExtractNumber(%q) = (%d, %v), want (%d, %v)", tt.fileName, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestScan(t *testing.T) {
	tests := []struct {
		name         string
		files        []string
		directories  []string
		wantNumbers  []int
		wantWarnings []string
	}{
		{
			name: "supported files sorted by episode with gaps",
			files: []string{
				"第10集.mkv", "ep2.MP4", "part001.mov", "0003.avi", "E4.M4V",
				"notes.txt", "cover.jpg", "b_unknown.mp4", "A_unknown.MOV",
			},
			directories:  []string{"nested"},
			wantNumbers:  []int{1, 2, 3, 4, 10},
			wantWarnings: []string{"A_unknown.MOV", "b_unknown.mp4"},
		},
		{
			name:         "unknown and invalid numbers become warnings",
			files:        []string{"unknown.mp4", "第0集.mkv", "12345.mov", "unrelated.srt"},
			wantWarnings: []string{"12345.mov", "unknown.mp4", "第0集.mkv"},
		},
		{
			name:        "video named directories are not scanned",
			files:       []string{"1.mp4"},
			directories: []string{"2.mp4", "nested"},
			wantNumbers: []int{1},
		},
		{
			name:  "unsupported files only",
			files: []string{"1.txt", "2.srt", "3.vtt"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			folder := t.TempDir()
			for _, name := range tt.files {
				if err := os.WriteFile(filepath.Join(folder, name), []byte("video"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range tt.directories {
				if err := os.Mkdir(filepath.Join(folder, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			// A supported video in a child directory must never be returned.
			if err := os.Mkdir(filepath.Join(folder, "nested"), 0o700); err != nil && !os.IsExist(err) {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(folder, "nested", "ep99.mkv"), []byte("video"), 0o600); err != nil {
				t.Fatal(err)
			}

			episodes, warnings, err := Scan(folder)
			if err != nil {
				t.Fatalf("Scan() error = %v", err)
			}
			var gotNumbers []int
			for _, item := range episodes {
				gotNumbers = append(gotNumbers, item.EpisodeNumber)
				if item.VideoPath != filepath.Join(folder, filepath.Base(item.VideoPath)) {
					t.Errorf("VideoPath is not in source folder: %q", item.VideoPath)
				}
			}
			if !reflect.DeepEqual(gotNumbers, tt.wantNumbers) {
				t.Errorf("episode numbers = %v, want %v", gotNumbers, tt.wantNumbers)
			}
			wantWarningPaths := make([]string, 0, len(tt.wantWarnings))
			for _, name := range tt.wantWarnings {
				wantWarningPaths = append(wantWarningPaths, filepath.Join(folder, name))
			}
			if !reflect.DeepEqual(warnings, wantWarningPaths) {
				t.Errorf("warnings = %v, want %v", warnings, wantWarningPaths)
			}
		})
	}
}

func TestScanDuplicateEpisode(t *testing.T) {
	tests := []struct {
		name   string
		first  string
		second string
	}{
		{name: "tag and Chinese", first: "EP01.mp4", second: "第1集.mkv"},
		{name: "plain and part", first: "0002.mov", second: "part2.avi"},
		{name: "case insensitive extension", first: "e3.MP4", second: "EP003.m4v"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			folder := t.TempDir()
			for _, name := range []string{tt.first, tt.second} {
				if err := os.WriteFile(filepath.Join(folder, name), []byte("video"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, _, err := Scan(folder)
			if err == nil {
				t.Fatal("Scan() should reject duplicate episode numbers")
			}
			if !strings.Contains(err.Error(), tt.first) || !strings.Contains(err.Error(), tt.second) {
				t.Fatalf("duplicate error %q does not identify both files", err)
			}
		})
	}
}

func TestScanMatchingLimitsInputToSmartScanRegex(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{
		"捕蟹王-第10集.mp4", "捕蟹王-第2集.mp4", "捕蟹王-第1集.mp4",
		"另一部剧-第1集.mp4", "另一部剧-第3集.mp4", "捕蟹王-第4集.mkv", "unknown.mp4",
	} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("video"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	episodes, warnings, err := ScanMatching(folder, `^捕蟹王-第(\d+)集\.mp4$`)
	if err != nil {
		t.Fatalf("ScanMatching() error = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("ScanMatching() warnings = %v", warnings)
	}
	gotNumbers := make([]int, 0, len(episodes))
	for _, item := range episodes {
		gotNumbers = append(gotNumbers, item.EpisodeNumber)
		if filepath.Base(item.VideoPath) == "另一部剧-第1集.mp4" || filepath.Base(item.VideoPath) == "捕蟹王-第4集.mkv" {
			t.Fatalf("out-of-scope episode entered scan: %q", item.VideoPath)
		}
	}
	if !reflect.DeepEqual(gotNumbers, []int{1, 2, 10}) {
		t.Fatalf("ScanMatching() episode numbers = %v, want [1 2 10]", gotNumbers)
	}
}

func TestScanMatchingRejectsInvalidPatternAndNoMatch(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "第1集.mp4"), []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		pattern string
		want    string
	}{
		{name: "invalid regex", pattern: `[`, want: "不可编译"},
		{name: "missing capture group", pattern: `^第\d+集\.mp4$`, want: "捕获组"},
		{name: "no matching input", pattern: `^另一部剧-第(\d+)集\.mp4$`, want: "无匹配"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := ScanMatching(folder, tt.pattern)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ScanMatching(%q) error = %v, want containing %q", tt.pattern, err, tt.want)
			}
		})
	}
}

func TestScanMatchingDetectsDuplicatesOnlyWithinMatchedInput(t *testing.T) {
	folder := t.TempDir()
	for _, name := range []string{"捕蟹王-第1集.mp4", "捕蟹王-第01集.mkv", "另一部剧-第1集.mp4"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("video"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := ScanMatching(folder, `^捕蟹王-第(\d+)集\.(?:mp4|mkv)$`)
	if err == nil || !strings.Contains(err.Error(), "集数 1 重复") ||
		!strings.Contains(err.Error(), "捕蟹王-第1集.mp4") || !strings.Contains(err.Error(), "捕蟹王-第01集.mkv") {
		t.Fatalf("ScanMatching() duplicate error = %v", err)
	}
}

func TestScanUnreadableFolder(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	if _, _, err := Scan(missing); err == nil {
		t.Fatal("Scan() should fail for a missing folder")
	}
}
