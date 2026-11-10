package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Operation routes served by the external center.
const (
	ScanPath      = "/api/operations/scan"
	OperationPath = "/api/operations/"
)

// Operation is one asynchronous center job (scan or verify). The external
// service reports finished_at only once a job stops running.
type Operation struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"`
	Status         string     `json:"status"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	CheckedEntries int        `json:"checked_entries"`
	ProcessedBytes string     `json:"processed_bytes"`
	ResultID       string     `json:"result_id"`
	Diagnostics    []string   `json:"diagnostics"`
}

func validateOperation(v Operation) error {
	if !opaqueRuntimeID(v.ID) || v.Status == "" || v.StartedAt.IsZero() {
		return errors.New("center_operation_invalid")
	}
	switch v.Status {
	case "running", "completed", "failed", "cancelled":
	default:
		return errors.New("center_operation_invalid")
	}
	return nil
}

// RegistryRevision reads the center's current registry revision, which a scan
// must echo back so a concurrent registration change is detected.
func (c *Client) RegistryRevision(ctx context.Context) (json.Number, error) {
	descriptor, err := c.connect(ctx)
	if err != nil {
		return "", err
	}
	var state struct {
		Registry struct {
			Revision json.Number `json:"revision"`
		} `json:"registry"`
	}
	if err = fetch(ctx, descriptor, StatePath, &state, 3*time.Second); err != nil {
		return "", err
	}
	if _, convErr := state.Registry.Revision.Int64(); convErr != nil {
		return "", errors.New("center_operation_invalid")
	}
	return state.Registry.Revision, nil
}

// StartScan asks the center to rescan the registered model roots. It never
// mutates registrations, bindings or weights.
func (c *Client) StartScan(ctx context.Context) (Operation, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	revision, err := c.RegistryRevision(ctx)
	if err != nil {
		return Operation{}, err
	}
	descriptor, err := c.connect(ctx)
	if err != nil {
		return Operation{}, err
	}
	body := map[string]any{"registry_revision": revision}
	var operation Operation
	if err = postJSON(ctx, descriptor, ScanPath, body, &operation, 8*time.Second); err != nil {
		return Operation{}, err
	}
	if err = validateOperation(operation); err != nil {
		return Operation{}, err
	}
	return operation, nil
}

// Operation reads one async job by id.
func (c *Client) Operation(ctx context.Context, id string) (Operation, error) {
	if !opaqueRuntimeID(id) {
		return Operation{}, errors.New("center_operation_invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	descriptor, err := c.connect(ctx)
	if err != nil {
		return Operation{}, err
	}
	var operation Operation
	if err = fetch(ctx, descriptor, OperationPath+strings.TrimSpace(id), &operation, 4*time.Second); err != nil {
		return Operation{}, err
	}
	if err = validateOperation(operation); err != nil {
		return Operation{}, err
	}
	return operation, nil
}

// WaitOperation polls until the job stops running or the budget expires.
func (c *Client) WaitOperation(ctx context.Context, id string, budget time.Duration) (Operation, error) {
	deadline := time.Now().Add(budget)
	for {
		operation, err := c.Operation(ctx, id)
		if err != nil {
			return Operation{}, err
		}
		if operation.Status != "running" {
			return operation, nil
		}
		if time.Now().After(deadline) {
			return operation, fmt.Errorf("center_operation_timeout: %s", operation.ID)
		}
		select {
		case <-ctx.Done():
			return operation, ctx.Err()
		case <-time.After(750 * time.Millisecond):
		}
	}
}
