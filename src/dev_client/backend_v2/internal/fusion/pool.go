package fusion

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Pool is a concurrency-safe shuffled bag of PNG templates. Every
// template is returned once per bag; bags never repeat their boundary template
// when two or more templates exist.
type Pool struct {
	mu    sync.Mutex
	files []string
	order []string
	next  int
	last  string
}

// NewPool scans the immediate directory for regular PNG files.
// Symlinks, subdirectories and unrelated files are not selected.
func NewPool(directory string) (*Pool, error) {
	directory, err := localPath(directory)
	if err != nil {
		return nil, fmt.Errorf("template directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect template directory: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("template directory must be a local directory")
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("read template directory: %w", err)
	}
	var files []string
	for _, entry := range entries {
		if strings.ToLower(filepath.Ext(entry.Name())) != ".png" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("inspect template %q: %w", entry.Name(), err)
		}
		if info.Mode().IsRegular() && entry.Type()&os.ModeSymlink == 0 {
			files = append(files, filepath.Join(directory, entry.Name()))
		}
	}
	if len(files) == 0 {
		return nil, errors.New("template directory contains no PNG files")
	}
	return &Pool{files: files}, nil
}

// Next returns the next template path. It returns an empty string for a nil or
// zero-value pool. Paths are a snapshot of the directory at NewPool time.
func (p *Pool) Next() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.files) == 0 {
		return ""
	}
	if p.next >= len(p.order) {
		p.order = append(p.order[:0], p.files...)
		rand.Shuffle(len(p.order), func(i, j int) {
			p.order[i], p.order[j] = p.order[j], p.order[i]
		})
		if len(p.order) > 1 && p.order[0] == p.last {
			swap := 1 + rand.IntN(len(p.order)-1)
			p.order[0], p.order[swap] = p.order[swap], p.order[0]
		}
		p.next = 0
	}
	p.last = p.order[p.next]
	p.next++
	return p.last
}

func localPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("path is required")
	}
	// Reject UNC/device paths, including their forward-slash spellings.
	if strings.HasPrefix(strings.ReplaceAll(path, "\\", "/"), "//") {
		return "", errors.New("network and device paths are not supported")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(strings.ReplaceAll(absolute, "\\", "/"), "//") {
		return "", errors.New("network and device paths are not supported")
	}
	return absolute, nil
}
