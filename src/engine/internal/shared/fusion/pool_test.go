package fusion

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func writeFixture(t *testing.T, directory, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func templatePool(t *testing.T) *Pool {
	t.Helper()
	directory := t.TempDir()
	for _, name := range []string{"one.png", "two.PNG", "three.png", "ignored.mp4"} {
		writeFixture(t, directory, name, nil)
	}
	if err := os.Mkdir(filepath.Join(directory, "directory.png"), 0700); err != nil {
		t.Fatal(err)
	}
	pool, err := NewPool(directory)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestPoolBagsDoNotRepeatAdjacentTemplates(t *testing.T) {
	pool := templatePool(t)
	last := ""
	for bag := 0; bag < 100; bag++ {
		seen := make(map[string]bool)
		for item := 0; item < 3; item++ {
			path := pool.Next()
			if path == "" || path == last || seen[path] {
				t.Fatalf("duplicate/empty template in bag %d: %q after %q", bag, path, last)
			}
			seen[path] = true
			last = path
		}
	}
}

func TestPoolConcurrentSelection(t *testing.T) {
	pool := templatePool(t)
	results := make(chan string, 300)
	var group sync.WaitGroup
	for worker := 0; worker < 10; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := 0; i < 30; i++ {
				results <- pool.Next()
			}
		}()
	}
	group.Wait()
	close(results)
	counts := make(map[string]int)
	for path := range results {
		counts[path]++
	}
	if len(counts) != 3 {
		t.Fatalf("unexpected templates: %v", counts)
	}
	for path, count := range counts {
		if count != 100 {
			t.Fatalf("unbalanced selection %s: %d", path, count)
		}
	}
}

func TestPoolSingleTemplate(t *testing.T) {
	directory := t.TempDir()
	source := writeFixture(t, directory, "only.png", nil)
	pool, err := NewPool(directory)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if actual := pool.Next(); actual != source {
			t.Fatalf("got %q", actual)
		}
	}
}

func TestPoolRejectsEmptyMissingAndNetworkPaths(t *testing.T) {
	directory := t.TempDir()
	for _, path := range []string{"", directory, filepath.Join(directory, "missing"), `\\server\share`, "//server/share"} {
		if _, err := NewPool(path); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	if got := (*Pool)(nil).Next(); got != "" {
		t.Fatalf("nil pool: %q", got)
	}
	if got := new(Pool).Next(); got != "" {
		t.Fatalf("zero pool: %q", got)
	}
}

func TestPoolIgnoresSymlinkTemplates(t *testing.T) {
	directory := t.TempDir()
	source := writeFixture(t, directory, "real.png", nil)
	if err := os.Symlink(source, filepath.Join(directory, "link.png")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	pool, err := NewPool(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(pool.files) != 1 {
		t.Fatalf("selected symlink: %v", pool.files)
	}
}
