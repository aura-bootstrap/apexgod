package devapp

import (
	"context"
	"errors"
	"fmt"

	integration "fengshen-slicer/engine/modelclient"
)

// centerTaskSessionHost is the single lifecycle call the external center still
// has: opening a local, non-secret task scope. There is no heartbeat or close to
// forward, because the center keeps no session process of its own.
type centerTaskSessionHost interface {
	OpenRuntimeSession(context.Context, string, []string, []integration.ExecutionBindingRef) (*integration.RuntimeSessionHandle, error)
}

var _ centerTaskSessionHost = (*integration.Client)(nil)

// Call only after the existing device and task business authorization succeeds.
func withCenterTaskSession(ctx context.Context, host centerTaskSessionHost, taskID string, bindings []integration.ExecutionBindingRef, run func(context.Context, *integration.RuntimeSessionHandle) error) error {
	if ctx == nil || host == nil || run == nil || len(bindings) == 0 || len(taskID) == 0 || len(taskID) > 128 {
		return errors.New("center_session_scope_invalid")
	}
	for _, c := range taskID {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return errors.New("center_session_scope_invalid")
		}
	}
	refs := append([]integration.ExecutionBindingRef(nil), bindings...)
	capabilities := make([]string, 0, len(refs))
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ref.Validate() != nil || seen[ref.Scene] {
			return errors.New("center_session_scope_invalid")
		}
		seen[ref.Scene] = true
		capabilities = append(capabilities, ref.Scene)
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	session, err := host.OpenRuntimeSession(ctx, taskID, capabilities, refs)
	if err != nil {
		return fmt.Errorf("center_session_open_failed: %w", err)
	}
	if session == nil {
		return errors.New("center_session_invalid")
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	return run(ctx, session)
}
