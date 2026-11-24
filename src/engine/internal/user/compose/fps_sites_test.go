package compose

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
)

func TestFPSFilterSites(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	internalDir := filepath.Dir(filepath.Dir(file))
	var got []string
	err := filepath.WalkDir(internalDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "fps=") {
			rel, err := filepath.Rel(internalDir, path)
			if err != nil {
				return err
			}
			got = append(got, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	want := []string{
		"colorstat/colorstat.go",
		"compose/compose.go",
		"compose/finishing.go",
		"compose/gpuchain.go",
		"fingerprint/fingerprint.go",
		"master/master.go",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fps filter files = %v, want %v", got, want)
	}

	assertContains := func(rel, snippet string) {
		data, err := os.ReadFile(filepath.Join(internalDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), snippet) {
			t.Fatalf("%s lost protected filter %q", rel, snippet)
		}
	}
	assertContains("colorstat/colorstat.go", `"fps=0.2,scale=16:16,format=rgb24"`)
	assertContains("fingerprint/fingerprint.go", `fmt.Sprintf("fps=%d,scale=%d:%d,format=%s", fps, size, size, pixelFormat)`)
	assertContains("master/master.go", `fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2:reset_sar=1:flags=bicubic,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,setsar=1,fps=%s", w, h, w, h, fps)`)
	for _, rel := range []string{"compose/compose.go", "compose/gpuchain.go"} {
		assertContains(rel, `fpsFilter := "fps=" + p.FPS`)
		assertContains(rel, `fpsFilter = "framerate=fps=" + p.FPS`)
		assertContains(rel, `fpsFilter = "minterpolate=mi_mode=blend:fps=" + p.FPS`)
	}
}
