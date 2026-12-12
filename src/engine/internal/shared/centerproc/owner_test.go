package centerproc

import (
	"regexp"
	"testing"

	"fengshen-slicer/engine/modelclient"
)

func TestProcessOwnerIDStable(t *testing.T) {
	id := ProcessOwnerID()
	if !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(id) {
		t.Fatalf("invalid process owner: %q", id)
	}
	if next := ProcessOwnerID(); next != id {
		t.Fatalf("process owner changed within process: %q != %q", next, id)
	}
}

func TestCanResumeOrphanedCenterJobs(t *testing.T) {
	for _, test := range []struct {
		name            string
		killsCenterTree bool
		baseURL         string
		want            bool
	}{
		{name: "no_lifecycle_guarantee", killsCenterTree: false, want: false},
		{name: "owned_center", killsCenterTree: true, want: true},
		{name: "blank_external_url", killsCenterTree: true, baseURL: " \t", want: true},
		{name: "external_center", killsCenterTree: true, baseURL: "http://127.0.0.1:18120", want: false},
		{name: "external_without_lifecycle_guarantee", killsCenterTree: false, baseURL: "http://127.0.0.1:18120", want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(modelclient.BaseURLEnv, test.baseURL)
			if got := canResumeOrphanedCenterJobs(test.killsCenterTree); got != test.want {
				t.Fatalf("canResumeOrphanedCenterJobs(%v) = %v, want %v", test.killsCenterTree, got, test.want)
			}
		})
	}
	if got, want := CanResumeOrphanedCenterJobs(), canResumeOrphanedCenterJobs(centerProcessKillsCenterTree); got != want {
		t.Fatalf("platform capability mismatch: got %v want %v", got, want)
	}
}
