package devapp

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	integration "fengshen-slicer/engine/modelclient"
)

type projectionClient struct {
	status                    integration.Status
	snapshot                  integration.DependencySnapshot
	inspectErr, dependencyErr error
	calls                     []string
}

func (f *projectionClient) Inspect(context.Context) (integration.Status, error) {
	f.calls = append(f.calls, "inspect")
	return f.status, f.inspectErr
}
func (f *projectionClient) Dependencies(context.Context) (integration.DependencySnapshot, error) {
	f.calls = append(f.calls, "dependencies")
	return f.snapshot, f.dependencyErr
}
func (f *projectionClient) EnsureRunning(context.Context) (integration.Status, error) {
	panic("dependency projection must not start or hash the center")
}
func (f *projectionClient) RuntimeCapabilities(context.Context) (integration.RuntimeCapabilities, error) {
	return integration.RuntimeCapabilities{}, errors.New("unexpected runtime capabilities read")
}

var errProjectionInspect = errors.New("center_unavailable")

func projectionFixture() *projectionClient {
	now := time.Now().UTC()
	return &projectionClient{
		status: integration.Status{Installed: true, ProcessState: "running", IdentityState: "confirmed", HealthState: "ready", InstanceID: "instance", Build: "build", Protocol: integration.Protocol, ObservedAt: now.Add(-time.Second)},
		snapshot: integration.DependencySnapshot{Schema: 1, InstanceID: "instance", Build: "build", ObservedAt: now, InventoryID: "inventory", FinishedAt: now.Add(-time.Minute), RegistryRevision: 7, InventoryRevision: 7, Complete: true,
			Components: []integration.Evidence{{ID: "whisper-stream", Packaging: "native", Platform: "matched", Files: "complete", Integrity: "matched", StartupTest: "passed", StartupBuildBound: true, ProtocolEvidence: "declared_not_tested", Inference: "not_tested"}},
			Models:     []integration.Evidence{{ID: "seed-vc", Discovery: "found", Composition: "complete", Dependency: "files_found", NonEmpty: true, Inference: "not_tested"}}},
	}
}

func TestProjectionReadsAndBindsEvidence(t *testing.T) {
	f := projectionFixture()
	s := &server{modelCenterClient: f}
	got, err := s.readModelCenterDependencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.calls, []string{"inspect", "dependencies"}) {
		t.Fatal(f.calls)
	}
	if got.Schema != 1 || !got.Installed || !got.Accessible || got.Identity != "confirmed" || got.Health != "healthy" || got.ProcessState != "running" {
		t.Fatalf("status: %+v", got)
	}
	if got.InstanceID != f.snapshot.InstanceID || got.Build != f.snapshot.Build || got.InventoryInstanceID != got.InstanceID || got.InventoryRevision != 7 || got.RegistryRevision != 7 || got.InventoryID != "inventory" {
		t.Fatalf("binding: %+v", got)
	}
	if got.ObservedAt != f.snapshot.ObservedAt || got.FinishedAt != f.snapshot.FinishedAt || !got.Complete || got.Stale {
		t.Fatalf("time/completeness: %+v", got)
	}
	c := got.Components[0]
	if !c.Manifest || !c.Platform || !c.Files || !c.Integrity || !c.Startup || !c.BuildBound || c.ProtocolVerified || !c.ProtocolDeclared {
		t.Fatalf("invented component evidence: %+v", c)
	}
	m := got.Models[0]
	if !m.Discovered || !m.NonEmpty || !m.CompositionComplete || !m.DependenciesComplete {
		t.Fatalf("invented dependencies: %+v", m)
	}
	// No permanent snapshot cache: a later request observes the new revision.
	f.snapshot.RegistryRevision = 8
	got, err = s.readModelCenterDependencies(context.Background())
	if err != nil || got.RegistryRevision != 8 || len(f.calls) != 4 {
		t.Fatalf("cached snapshot: %+v %v", got, err)
	}
}

func TestProjectionRejectsUnconfirmedAndInvalidBindings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		change    func(*projectionClient)
		wantErr   bool
		wantCalls int
	}{
		{"missing", func(f *projectionClient) { f.status.Installed = false }, false, 1},
		{"stopped", func(f *projectionClient) { f.status.ProcessState = "not_running" }, false, 1},
		{"identity", func(f *projectionClient) { f.status.IdentityState = "unconfirmed" }, false, 1},
		{"schema", func(f *projectionClient) { f.snapshot.Schema = 2 }, true, 2},
		{"zero_schema", func(f *projectionClient) { f.snapshot.Schema = 0 }, true, 2},
		{"restarted", func(f *projectionClient) { f.snapshot.InstanceID = "other" }, true, 2},
		{"rebuilt", func(f *projectionClient) { f.snapshot.Build = "other" }, true, 2},
		{"inspect_error", func(f *projectionClient) { f.inspectErr = errProjectionInspect }, true, 1},
		{"dependencies_error", func(f *projectionClient) { f.dependencyErr = errors.New("dependencies_invalid") }, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := projectionFixture()
			tc.change(f)
			got, err := (&server{modelCenterClient: f}).readModelCenterDependencies(context.Background())
			if (err != nil) != tc.wantErr || len(f.calls) != tc.wantCalls {
				t.Fatalf("calls=%v err=%v", f.calls, err)
			}
			if len(got.Components) != 0 || len(got.Models) != 0 || got.InventoryID != "" {
				t.Fatalf("untrusted evidence: %+v", got)
			}
			if tc.name == "inspect_error" && !errors.Is(err, errProjectionInspect) {
				t.Fatalf("lost cause: %v", err)
			}
			if tc.name == "stopped" && got.ProcessState != "not_running" {
				t.Fatalf("process state lost: %+v", got)
			}
			if tc.name == "dependencies_error" && !strings.Contains(err.Error(), "dependencies_invalid") {
				t.Fatalf("lost cause: %v", err)
			}
		})
	}
}

func TestProjectionPreservesPartialStaleAndUnknownFacts(t *testing.T) {
	f := projectionFixture()
	f.status.HealthState = "read_only"
	f.snapshot.Complete, f.snapshot.Stale = false, true
	f.snapshot.FinishedAt = time.Time{}
	f.snapshot.ObservedAt = time.Now().Add(-10 * time.Minute)
	f.snapshot.Components[0] = integration.Evidence{ID: "demucs-runner", Packaging: "pending_build", Platform: "mismatch", Files: "incomplete", Integrity: "stale"}
	f.snapshot.Models[0] = integration.Evidence{ID: "seed-vc", Discovery: "empty_file", Composition: "incomplete"}
	got, err := (&server{modelCenterClient: f}).readModelCenterDependencies(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Health != "read_only" || got.Complete || !got.Stale || !got.ComponentStale || !got.FinishedAt.IsZero() || got.ObservedAt != f.snapshot.ObservedAt {
		t.Fatalf("rewritten facts: %+v", got)
	}
	c := got.Components[0]
	if c.Manifest || c.Platform || c.Files || c.Integrity || c.Startup || c.BuildBound || c.ProtocolDeclared || c.ProtocolVerified || !c.Stale {
		t.Fatal(c)
	}
	m := got.Models[0]
	if m.Discovered || m.NonEmpty || m.CompositionComplete || m.DependenciesComplete {
		t.Fatal(m)
	}
}

func TestProjectionExplicitEvidenceOnly(t *testing.T) {
	for _, dependency := range []string{"", "unknown", "incomplete", "not_applicable", "files_found"} {
		f := projectionFixture()
		f.snapshot.Models[0].Dependency = dependency
		f.snapshot.Models[0].NonEmpty = false
		f.snapshot.Components[0].StartupBuildBound = false
		got, err := (&server{modelCenterClient: f}).readModelCenterDependencies(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := dependency == "not_applicable" || dependency == "files_found"
		if got.Models[0].DependenciesComplete != want || got.Models[0].NonEmpty || got.Components[0].BuildBound || got.Components[0].ProtocolVerified {
			t.Fatalf("dependency=%q: %+v", dependency, got)
		}
	}
}

func TestProjectionCancellationSkipsClient(t *testing.T) {
	f := projectionFixture()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&server{modelCenterClient: f}).readModelCenterDependencies(ctx)
	if !errors.Is(err, context.Canceled) || len(f.calls) != 0 {
		t.Fatalf("calls=%v err=%v", f.calls, err)
	}
}

// 协议证据接线:verified 才是实测;declared_not_tested 只算已声明;其余一律双 false。
func TestProjectionProtocolEvidenceWiring(t *testing.T) {
	for _, tc := range []struct {
		evidence                   string
		wantDeclared, wantVerified bool
	}{
		{"verified", true, true},
		{"declared_not_tested", true, false},
		{"not_declared", false, false},
		{"", false, false},
	} {
		f := projectionFixture()
		f.snapshot.Components[0].ProtocolEvidence = tc.evidence
		got, err := (&server{modelCenterClient: f}).readModelCenterDependencies(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		c := got.Components[0]
		if c.ProtocolDeclared != tc.wantDeclared || c.ProtocolVerified != tc.wantVerified {
			t.Fatalf("evidence=%q: %+v", tc.evidence, c)
		}
	}
}

// 启动期拉起失败归因:Inspect 只报不可达,centerStartErr 提供根因(二进制缺席=未交付)。
func TestProjectionStartErrAttribution(t *testing.T) {
	for _, tc := range []struct {
		startErr error
		wantCode string
	}{
		{errors.New("center_binary_missing"), "center_missing:"},
		{errors.New("create log: permission denied"), "center_unavailable:"},
		{nil, "center_unavailable:"},
	} {
		f := projectionFixture()
		f.inspectErr = errProjectionInspect
		s := &server{modelCenterClient: f, centerStartErr: tc.startErr}
		_, err := s.readModelCenterDependencies(context.Background())
		if err == nil || !strings.HasPrefix(err.Error(), tc.wantCode) {
			t.Fatalf("startErr=%v: %v", tc.startErr, err)
		}
	}
}
