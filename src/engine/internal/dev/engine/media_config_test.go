package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/config/configfixture"
)

func TestRunRejectsIncompleteMediaBeforeStartingWork(t *testing.T) {
	tests := []struct {
		field string
		edit  func(*config.Config)
	}{
		{"clip.bookends.intro_path", func(c *config.Config) { c.Clip.Bookends.IntroEnabled = true }},
		{"clip.bookends.outro_path", func(c *config.Config) { c.Clip.Bookends.OutroEnabled = true; c.Clip.Bookends.OutroPath = "  " }},
	}
	for _, tc := range tests {
		t.Run(tc.field, func(t *testing.T) {
			cfg := configfixture.FullConfig()
			tc.edit(cfg)
			if errs := cfg.ValidateForSave(); len(errs) != 0 {
				t.Fatalf("draft must save: %+v", errs)
			}
			work := filepath.Join(t.TempDir(), "work")
			events := make(chan Event, 8)
			// A nil runner proves validation runs before any media or hardware access.
			err := Run(context.Background(), cfg, nil, work, "1", nil, nil, events)
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("missing path was not rejected: %v", err)
			}
			got := drain(events)
			if len(got) != 1 || got[0].Type != EvError {
				t.Fatalf("unexpected activity: %+v", got)
			}
			if _, err := os.Stat(work); !os.IsNotExist(err) {
				t.Fatalf("created work directory before validation: %v", err)
			}
		})
	}
}
