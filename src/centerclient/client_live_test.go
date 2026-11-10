package integration

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveExternalCenter reads the center started by
// fengshen_model_center/scripts/run.bat. It is skipped unless MODEL_CENTER_LIVE=1
// so the suite stays offline; it never writes to the service.
func TestLiveExternalCenter(t *testing.T) {
	if os.Getenv("MODEL_CENTER_LIVE") != "1" {
		t.Skip("set MODEL_CENTER_LIVE=1 with scripts/run.bat running")
	}
	client, err := NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	status, err := client.Inspect(ctx)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if status.ProcessState != "running" || status.HealthState == "unknown" {
		t.Fatalf("status=%+v", status)
	}
	t.Logf("status url=%s health=%s installed=%v", status.URL, status.HealthState, status.Installed)

	report, err := client.Report(ctx)
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if report.Schema != 1 || report.Summary.Total == 0 {
		t.Fatalf("report schema=%d total=%d", report.Schema, report.Summary.Total)
	}
	t.Logf("report total=%d present=%d unknown=%d inventory=%q", report.Summary.Total, report.Summary.Present, report.Summary.Unknown, report.InventoryID)

	dashboard, err := client.Dashboard(ctx)
	if err != nil || dashboard.Schema != 1 {
		t.Fatalf("dashboard schema=%d err=%v", dashboard.Schema, err)
	}

	components, err := client.ComponentRecords(ctx)
	if err != nil || len(components) == 0 {
		t.Fatalf("components=%d err=%v", len(components), err)
	}
	t.Logf("components=%d first=%s/%s", len(components), components[0].ComponentID, components[0].FilesState)

	bindings, err := client.Bindings(ctx)
	if err != nil || bindings.SchemaVersion != 1 {
		t.Fatalf("bindings schema=%d err=%v", bindings.SchemaVersion, err)
	}
	t.Logf("bindings revision=%d scenes=%d", bindings.Revision, len(bindings.Bindings))

	capabilities, err := client.RuntimeCapabilities(ctx)
	if err != nil {
		t.Fatalf("capabilities: %v", err)
	}
	if capabilities.Schema != 1 || len(capabilities.Capabilities) != len(RuntimeScenes()) {
		t.Fatalf("capabilities schema=%d count=%d", capabilities.Schema, len(capabilities.Capabilities))
	}
	for _, capability := range capabilities.Capabilities {
		t.Logf("scene %-20s state=%s", capability.Scene, capability.State)
		if _, err := capabilityReference(capability); err != nil {
			t.Fatalf("scene %s: %v", capability.Scene, err)
		}
	}

	dependencies, err := client.Dependencies(ctx)
	if err != nil || dependencies.Schema != 1 {
		t.Fatalf("dependencies schema=%d err=%v", dependencies.Schema, err)
	}
}

// capabilityReference keeps the capability validation honest without importing
// a package that no longer exists in this module.
func capabilityReference(c RuntimeCapability) (string, error) {
	if c.Binding == nil {
		return "", nil
	}
	if err := c.Binding.Validate(); err != nil {
		return "", err
	}
	return c.Binding.Scene, nil
}
