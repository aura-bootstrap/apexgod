package contracts

import "testing"

func validPolicySnapshot() PolicySnapshot {
	return PolicySnapshot{
		Provider: "fake", AllowedArtifactKinds: []ArtifactKind{ArtifactVideo, ArtifactSlicePlan},
		MaxJobsPerPrincipal: 10, QuotaUnits: 2, MaxActiveQuotaUnits: 10, MaxInputBytes: 4096,
		MaxMaterials: 4, MaxSourceDurationMS: 60000, MaxPlanSegments: 16,
		MaxOutputDurationMS: 60000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
		MaxArtifacts: 4, MaxArtifactBytes: 1 << 20, MaxSubmitAttempts: 3,
		SubmitLeaseMS: 1000, PollInitialMS: 10, PollMaxMS: 100, PollLeaseMS: 1000,
		MaxPolls: 5, ArtifactRetentionSeconds: 3600,
	}
}

func TestPolicySnapshotRejectsUnreasonableBounds(t *testing.T) {
	if err := validPolicySnapshot().Validate(); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	tests := []struct {
		name   string
		change func(*PolicySnapshot)
	}{
		{"media duration overflow", func(policy *PolicySnapshot) { policy.MaxSourceDurationMS = 1 << 62 }},
		{"output duration overflow", func(policy *PolicySnapshot) { policy.MaxOutputDurationMS = 1 << 62 }},
		{"submit lease overflow", func(policy *PolicySnapshot) { policy.SubmitLeaseMS = 1 << 62 }},
		{"poll delay overflow", func(policy *PolicySnapshot) { policy.PollMaxMS = 1 << 62 }},
		{"poll lease overflow", func(policy *PolicySnapshot) { policy.PollLeaseMS = 1 << 62 }},
		{"submit attempts", func(policy *PolicySnapshot) { policy.MaxSubmitAttempts = 1001 }},
		{"poll attempts", func(policy *PolicySnapshot) { policy.MaxPolls = 100001 }},
		{"active quota", func(policy *PolicySnapshot) { policy.MaxActiveQuotaUnits = 1_000_000_000_001 }},
		{"job count", func(policy *PolicySnapshot) { policy.MaxJobsPerPrincipal = 0 }},
		{"empty artifact kinds", func(policy *PolicySnapshot) { policy.AllowedArtifactKinds = nil }},
		{"unknown artifact kind", func(policy *PolicySnapshot) { policy.AllowedArtifactKinds = []ArtifactKind{"image"} }},
		{"duplicate artifact kind", func(policy *PolicySnapshot) {
			policy.AllowedArtifactKinds = []ArtifactKind{ArtifactVideo, ArtifactVideo}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policy := validPolicySnapshot()
			test.change(&policy)
			if err := policy.Validate(); err == nil {
				t.Fatal("pathological policy was accepted")
			}
		})
	}
}

func TestPolicySnapshotAllowsOnlyConfiguredArtifactKinds(t *testing.T) {
	policy := validPolicySnapshot()
	policy.AllowedArtifactKinds = []ArtifactKind{ArtifactVideo}
	for _, test := range []struct {
		kind    ArtifactKind
		allowed bool
	}{
		{ArtifactVideo, true},
		{ArtifactSlicePlan, false},
		{ArtifactKind("image"), false},
		{ArtifactKind(""), false},
	} {
		if got := policy.AllowsArtifact(test.kind); got != test.allowed {
			t.Errorf("AllowsArtifact(%q) = %v, want %v", test.kind, got, test.allowed)
		}
	}
}
