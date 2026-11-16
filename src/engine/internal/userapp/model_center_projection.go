package userapp

import (
	"context"
	"fmt"
	"time"

	"fengshen-slicer/engine/internal/user/deps"
)

// readModelCenterDependencies is called once by the request-scoped deps reader.
// Both reads reuse the server client; Inspect never performs the first hash.
func (s *server) readModelCenterDependencies(ctx context.Context) (deps.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := deps.Snapshot{Schema: 1}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	status, err := s.modelCenterStatus(ctx)
	out.Installed = status.Installed
	out.ProcessState = status.ProcessState
	out.Identity, out.Health = status.IdentityState, status.HealthState
	out.InstanceID, out.Build = status.InstanceID, status.Build
	out.ObservedAt = status.ObservedAt
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		code, message := modelCenterDiagnostic(err)
		// Inspect 只报不可达;启动期拉起失败(如二进制缺席)才是根因,优先归因。
		if code == "center_unavailable" && s.centerStartErr != nil {
			code, message = modelCenterDiagnostic(s.centerStartErr)
		}
		return out, fmt.Errorf("%s: %s: %w", code, message, err)
	}
	if !status.Installed || status.ProcessState != "running" {
		return out, nil
	}
	out.Accessible = true
	// The external center is addressed by configuration and publishes no instance
	// identity or protocol handshake; a confirmed loopback client is the whole gate.
	if status.IdentityState != "confirmed" {
		out.Identity = "unconfirmed"
		return out, nil
	}
	if status.HealthState == "ready" {
		out.Health = "healthy"
	}
	// A confirmed read-only/degraded center may still expose honest evidence.
	snapshot, err := s.modelCenterSnapshot(ctx)
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		return out, fmt.Errorf("center_dependencies_unavailable: %w", err)
	}
	// Dependencies already validates IPC, credentials, size, evidence and schema.
	// Keep the schema and cross-read binding check; never relabel invalid data v1.
	if snapshot.Schema != 1 || snapshot.InstanceID != status.InstanceID || snapshot.Build != status.Build {
		return out, fmt.Errorf("center_dependencies_invalid: schema or instance/build changed")
	}
	out.Schema = snapshot.Schema
	out.ObservedAt = snapshot.ObservedAt
	out.InventoryID, out.InventoryInstanceID = snapshot.InventoryID, snapshot.InstanceID
	out.RegistryRevision, out.InventoryRevision = snapshot.RegistryRevision, snapshot.InventoryRevision
	out.FinishedAt, out.Complete, out.Stale = snapshot.FinishedAt, snapshot.Complete, snapshot.Stale
	for _, evidence := range snapshot.Components {
		out.Components = append(out.Components, deps.ComponentSummary{
			ID:       evidence.ID,
			Manifest: evidence.Packaging == "go" || evidence.Packaging == "native" || evidence.Packaging == "pyinstaller-onedir",
			Platform: evidence.Platform == "matched", Files: evidence.Files == "complete",
			Integrity: evidence.Integrity == "matched",
			Startup:   evidence.StartupTest == "passed", BuildBound: evidence.StartupBuildBound,
			ProtocolDeclared: evidence.ProtocolEvidence == "declared_not_tested" || evidence.ProtocolEvidence == "verified",
			ProtocolVerified: evidence.ProtocolEvidence == "verified",
			Stale:            evidence.Integrity == "stale",
		})
		if evidence.Integrity == "stale" {
			out.ComponentStale = true
		}
	}
	for _, evidence := range snapshot.Models {
		out.Models = append(out.Models, deps.ModelSummary{
			ID: evidence.ID, Discovered: evidence.Discovery == "found",
			NonEmpty:             evidence.NonEmpty,
			CompositionComplete:  evidence.Composition == "complete",
			DependenciesComplete: evidence.Dependency == "not_applicable" || evidence.Dependency == "files_found",
		})
	}
	return out, nil
}
