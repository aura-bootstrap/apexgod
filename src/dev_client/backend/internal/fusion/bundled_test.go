package fusion

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundledModesStayWithinRelocatedPackage(t *testing.T) {
	for _, root := range []string{filepath.Join(t.TempDir(), "original"), filepath.Join(t.TempDir(), "移动后的程序")} {
		for _, mode := range []string{"mode1", "mode2"} {
			dir, err := BundledDirectory(root, mode)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			selected := filepath.Join(dir, mode+".csj")
			if err := os.WriteFile(selected, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			pool, err := NewPool(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := pool.Next(); got != selected {
				t.Fatalf("mode escaped its package: %q", got)
			}
		}
	}
	for _, mode := range []string{"", "../mode1", "C:/external", "mode3"} {
		if _, err := BundledDirectory(t.TempDir(), mode); err == nil {
			t.Fatalf("accepted %q", mode)
		}
	}
}
