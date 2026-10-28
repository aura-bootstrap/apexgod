package contracts

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validPolicySnapshot() PolicySnapshot {
	return PolicySnapshot{
		Provider: "fake", AllowedArtifactKinds: []ArtifactKind{ArtifactVideo},
		MaxJobsPerPrincipal: 10, QuotaUnits: 2, MaxActiveQuotaUnits: 10, MaxInputBytes: 4096,
		MaxOutputDurationMS: 60000, MaxWidth: 1920, MaxHeight: 1080, MaxFPS: 60,
		MaxArtifacts: 4, MaxArtifactBytes: 1 << 20, MaxRefinementAttempts: 3, RefineLeaseMS: 1000,
		MaxSubmitAttempts: 3, SubmitLeaseMS: 1000, PollInitialMS: 10, PollMaxMS: 100, PollLeaseMS: 1000,
		MaxPolls: 5, ArtifactRetentionSeconds: 3600,
	}
}

func TestConfigRefAllowsLegacyOnlyForRemoteReads(t *testing.T) {
	legacy := ConfigRef{Track: "v3", ParamVersion: 2, ContractVersion: 1}
	if err := legacy.Validate(); err == nil {
		t.Fatal("legacy contract was accepted for new job creation")
	}
	if err := legacy.ValidateRemoteRead(); err != nil {
		t.Fatalf("attached legacy job cannot be read: %v", err)
	}
	for _, invalid := range []ConfigRef{
		{Track: "v2", ParamVersion: 2, ContractVersion: 1},
		{Track: "v3", ParamVersion: 0, ContractVersion: 1},
		{Track: "v3", ParamVersion: 2, ContractVersion: 0},
		{Track: "v3", ParamVersion: 2, ContractVersion: ContractVersionV3 + 1},
	} {
		if err := invalid.ValidateRemoteRead(); err == nil {
			t.Fatalf("invalid remote read reference was accepted: %+v", invalid)
		}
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
		{"output duration overflow", func(policy *PolicySnapshot) { policy.MaxOutputDurationMS = 1 << 62 }},
		{"refine lease overflow", func(policy *PolicySnapshot) { policy.RefineLeaseMS = 1 << 62 }},
		{"submit lease overflow", func(policy *PolicySnapshot) { policy.SubmitLeaseMS = 1 << 62 }},
		{"poll delay overflow", func(policy *PolicySnapshot) { policy.PollMaxMS = 1 << 62 }},
		{"poll lease overflow", func(policy *PolicySnapshot) { policy.PollLeaseMS = 1 << 62 }},
		{"refinement attempts", func(policy *PolicySnapshot) { policy.MaxRefinementAttempts = 1001 }},
		{"submit attempts", func(policy *PolicySnapshot) { policy.MaxSubmitAttempts = 1001 }},
		{"poll attempts", func(policy *PolicySnapshot) { policy.MaxPolls = 100001 }},
		{"active quota", func(policy *PolicySnapshot) { policy.MaxActiveQuotaUnits = 1_000_000_000_001 }},
		{"job count", func(policy *PolicySnapshot) { policy.MaxJobsPerPrincipal = 0 }},
		{"empty artifact kinds", func(policy *PolicySnapshot) { policy.AllowedArtifactKinds = nil }},
		{"unknown artifact kind", func(policy *PolicySnapshot) { policy.AllowedArtifactKinds = []ArtifactKind{"image"} }},
		{"slice plan artifact", func(policy *PolicySnapshot) { policy.AllowedArtifactKinds = []ArtifactKind{ArtifactSlicePlan} }},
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

func TestJobViewExposesOnlyRefinementReadiness(t *testing.T) {
	refinement, err := NewRefinementResult(validTemplate(), RefineResult{
		RefinedVisual: "秘密画面文本", RefinedDialogue: "秘密台词文本", UpstreamRequestID: "upstream-internal-id",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	job := &Job{ID: "job-1", Status: JobRunning, Refinement: &refinement, ExecutionSnapshot: ExecutionSnapshot{
		DeepSeek: ProviderExecutionConfig{SecretARN: "secret-arn"},
	}}
	view := job.View()
	if !view.RefinementReady {
		t.Fatal("persisted refinement was not projected as ready")
	}
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"秘密画面文本", "秘密台词文本", "upstream-internal-id", "secret-arn", "refined_visual", "final_prompt"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("public job view leaked %s: %s", forbidden, encoded)
		}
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
