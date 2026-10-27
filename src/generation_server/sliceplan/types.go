// Package sliceplan defines the versioned, path-free V3 slicing schema shared by
// workers and future clients. Unknown JSON fields, including path/shell/filter
// fields, are rejected by Parse.
package sliceplan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"fengshen-slicer/generation_server/contracts"
)

const SchemaVersion = contracts.SlicePlanSchemaV1

type OperationType string

const (
	OperationTrim OperationType = "trim"
	OperationCopy OperationType = "copy"
)

type Material struct {
	ID string `json:"id"`
}

type Operation struct {
	Type       OperationType `json:"operation"`
	MaterialID string        `json:"material_id"`
	StartMS    int64         `json:"start_ms"`
	EndMS      int64         `json:"end_ms"`
}

type Output struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	FPS    int    `json:"fps"`
	Format string `json:"format"`
}

type Plan struct {
	SchemaVersion int         `json:"schema_version"`
	Materials     []Material  `json:"materials"`
	Operations    []Operation `json:"operations"`
	Output        Output      `json:"output"`
}

func Parse(data []byte) (*Plan, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var plan Plan
	if err := decoder.Decode(&plan); err != nil {
		return nil, fmt.Errorf("invalid slice plan JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("slice plan must contain one JSON value")
		}
		return nil, fmt.Errorf("invalid trailing slice plan data: %w", err)
	}
	return &plan, nil
}

// Limits are derived only from an immutable server policy or an explicit local
// development policy, never from client-adjustable generation options.
type Limits struct {
	MaxMaterials        int
	MaxSourceDurationMS int64
	MaxSegments         int
	MaxTotalDurationMS  int64
	MaxWidth            int
	MaxHeight           int
	MaxFPS              int
}

func LimitsFromPolicy(policy contracts.PolicySnapshot) Limits {
	return Limits{
		MaxMaterials: policy.MaxMaterials, MaxSourceDurationMS: policy.MaxSourceDurationMS,
		MaxSegments: policy.MaxPlanSegments, MaxTotalDurationMS: policy.MaxOutputDurationMS,
		MaxWidth: policy.MaxWidth, MaxHeight: policy.MaxHeight, MaxFPS: policy.MaxFPS,
	}
}

func (p *Plan) Validate(actualDurationsMS map[string]int64, limits Limits) error {
	if p == nil {
		return errors.New("slice plan is nil")
	}
	if p.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported slice plan schema_version %d", p.SchemaVersion)
	}
	if limits.MaxMaterials <= 0 || limits.MaxSourceDurationMS <= 0 || limits.MaxSegments <= 0 ||
		limits.MaxTotalDurationMS <= 0 || limits.MaxWidth <= 0 || limits.MaxHeight <= 0 || limits.MaxFPS <= 0 {
		return errors.New("slice plan limits must be positive")
	}
	if len(p.Materials) == 0 || len(p.Materials) > limits.MaxMaterials {
		return errors.New("slice plan material count is outside policy")
	}
	declared := make(map[string]struct{}, len(p.Materials))
	for _, material := range p.Materials {
		if !contracts.ValidIdentifier(material.ID) {
			return fmt.Errorf("invalid declared material id %q", material.ID)
		}
		if _, exists := declared[material.ID]; exists {
			return fmt.Errorf("duplicate declared material %q", material.ID)
		}
		duration := actualDurationsMS[material.ID]
		if duration <= 0 || duration > limits.MaxSourceDurationMS {
			return fmt.Errorf("actual duration for material %q is missing or outside policy", material.ID)
		}
		declared[material.ID] = struct{}{}
	}
	if len(p.Operations) == 0 || len(p.Operations) > limits.MaxSegments {
		return errors.New("slice plan segment count is outside policy")
	}
	var total int64
	for index, operation := range p.Operations {
		if operation.Type != OperationTrim && operation.Type != OperationCopy {
			return fmt.Errorf("operation %d has unknown operation %q", index, operation.Type)
		}
		if _, ok := declared[operation.MaterialID]; !ok {
			return fmt.Errorf("operation %d uses undeclared material %q", index, operation.MaterialID)
		}
		actual := actualDurationsMS[operation.MaterialID]
		if operation.StartMS < 0 || operation.StartMS >= operation.EndMS || operation.EndMS > actual {
			return fmt.Errorf("operation %d has invalid time range", index)
		}
		if operation.Type == OperationCopy && (operation.StartMS != 0 || operation.EndMS != actual) {
			return fmt.Errorf("copy operation %d must cover the complete material", index)
		}
		duration := operation.EndMS - operation.StartMS
		if duration > limits.MaxTotalDurationMS-total {
			return errors.New("slice plan total duration exceeds policy")
		}
		total += duration
	}
	if total <= 0 {
		return errors.New("slice plan has empty output")
	}
	if p.Output.Format != "mp4" {
		return errors.New("only mp4 output is supported")
	}
	if p.Output.Width <= 0 || p.Output.Height <= 0 || p.Output.FPS <= 0 ||
		p.Output.Width > limits.MaxWidth || p.Output.Height > limits.MaxHeight || p.Output.FPS > limits.MaxFPS {
		return errors.New("slice plan output exceeds policy")
	}
	if p.Output.Width%2 != 0 || p.Output.Height%2 != 0 {
		return errors.New("H.264 output dimensions must be even")
	}
	return nil
}

func ParseAndValidate(data []byte, actual map[string]int64, limits Limits) (*Plan, error) {
	plan, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if err := plan.Validate(actual, limits); err != nil {
		return nil, err
	}
	return plan, nil
}
