package modelclient

import (
	"context"
	"time"
)

// RuntimeCapabilities is derived from the two things the externally run center
// actually publishes: the binding snapshot and the component evidence. The
// /api/integration/runtime-capabilities route only exists when the center is
// started with --integration-data, which scripts/run.bat does not pass.
func (c *Client) RuntimeCapabilities(ctx context.Context) (RuntimeCapabilities, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	result := RuntimeCapabilities{Schema: 1, ObservedAt: time.Now().UTC()}
	bindings, err := c.Bindings(ctx)
	if err != nil {
		return RuntimeCapabilities{}, err
	}
	records, err := c.ComponentRecords(ctx)
	if err != nil {
		return RuntimeCapabilities{}, err
	}
	for _, scene := range RuntimeScenes() {
		capability := RuntimeCapability{Scene: scene.ID}
		view, bound := bindings.Bindings[scene.ID]
		if !bound {
			capability.State = CapabilityMissingBinding
			capability.Reason = "center_binding_missing"
			result.Capabilities = append(result.Capabilities, capability)
			continue
		}
		ref := view.Ref
		capability.Binding = &ref
		component := view.Component
		capability.Component = &component
		if scene.ID == "highlight.transcribe" {
			vad := false
			for _, file := range view.Files {
				if file.ModelID == "whisper-vad" {
					vad = true
					break
				}
			}
			capability.VADEnabled = &vad
		}
		if !componentDelivered(records, component) {
			capability.State = CapabilityMissingComponent
			capability.Reason = "center_binding_missing"
		} else {
			capability.State = CapabilityAvailable
		}
		result.Capabilities = append(result.Capabilities, capability)
	}
	return result, nil
}

// ComponentRecords reads GET /api/components once, without the client lock so
// callers may combine it with other reads.
func (c *Client) ComponentRecords(ctx context.Context) ([]ComponentRecord, error) {
	descriptor, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	var records []ComponentRecord
	if err = fetch(ctx, descriptor, ComponentsPath, &records, 4*time.Second); err != nil {
		return nil, err
	}
	return records, nil
}

// componentDelivered requires the exact component version the binding names and
// the center's complete-files evidence: every manifest file exists at its
// declared size. Integrity stays "not_checked" until an explicit verify
// operation runs, so it cannot gate ordinary use.
func componentDelivered(records []ComponentRecord, component ExecutionComponentRef) bool {
	for _, record := range records {
		if record.ComponentID != component.ID || record.Version != component.Version {
			continue
		}
		return record.FilesState == "complete"
	}
	return false
}
