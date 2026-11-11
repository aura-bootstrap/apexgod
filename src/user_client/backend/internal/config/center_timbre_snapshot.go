package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"fengshen-slicer/generation_server/highlight/domain"
	integration "fengshen-slicer/engine/modelclient"
)

var ErrCenterTimbreInvalid = errors.New("center_timbre_invalid")

// FrozenCenterTimbre freezes only model execution switches and binding identities.
// Reference audio parameters and DSP settings remain outside this contract.
type FrozenCenterTimbre struct {
	Schema   int                      `json:"schema"`
	Separate bool                     `json:"separate"`
	Convert  bool                     `json:"convert"`
	Bindings []CenterExecutionBinding `json:"bindings"`
}

func (s FrozenCenterTimbre) Validate() error {
	if s.Schema != 1 || s.Convert && !s.Separate {
		return ErrCenterTimbreInvalid
	}
	seen := make(map[string]bool)
	for _, b := range s.Bindings {
		scene := b.Binding.Scene
		if seen[scene] {
			return fmt.Errorf("%w: duplicate scene %s", ErrCenterTimbreInvalid, scene)
		}
		seen[scene] = true
		if err := b.Binding.Validate(); err != nil {
			return fmt.Errorf("%w: binding: %w", ErrCenterTimbreInvalid, err)
		}
		if err := b.Component.Validate(scene); err != nil {
			return fmt.Errorf("%w: component: %w", ErrCenterTimbreInvalid, err)
		}
		switch scene {
		case "timbre.separate":
			if !s.Separate || b.Component.ID != "demucs-runner" || b.Component.Protocol != integration.DemucsCLIProtocol {
				return ErrCenterTimbreInvalid
			}
		case "timbre.convert":
			if !s.Convert || b.Component.ID != "seedvc-runner" || b.Component.Protocol != integration.SeedVCCLIProtocol {
				return ErrCenterTimbreInvalid
			}
		default:
			return fmt.Errorf("%w: unexpected scene %s", ErrCenterTimbreInvalid, scene)
		}
	}
	if seen["timbre.separate"] != s.Separate || seen["timbre.convert"] != s.Convert {
		return fmt.Errorf("%w: missing scene", ErrCenterTimbreInvalid)
	}
	return nil
}

func MarshalFrozenCenterTimbre(snapshot FrozenCenterTimbre) ([]byte, error) {
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}
	if snapshot.Bindings == nil {
		snapshot.Bindings = []CenterExecutionBinding{}
	}
	return json.Marshal(snapshot)
}

func DecodeFrozenCenterTimbre(data []byte) (FrozenCenterTimbre, error) {
	var snapshot FrozenCenterTimbre
	err := json.Unmarshal(data, &snapshot)
	return snapshot, err
}

func (s *FrozenCenterTimbre) UnmarshalJSON(data []byte) error {
	type wire FrozenCenterTimbre
	var decoded wire
	if err := domain.DecodeCenterJSON(data, &decoded); err != nil {
		return fmt.Errorf("%w: %w", ErrCenterTimbreInvalid, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return fmt.Errorf("%w: %w", ErrCenterTimbreInvalid, err)
	}
	for _, key := range []string{"schema", "separate", "convert", "bindings"} {
		if _, ok := fields[key]; !ok {
			return fmt.Errorf("%w: missing %s", ErrCenterTimbreInvalid, key)
		}
	}
	candidate := FrozenCenterTimbre(decoded)
	if err := candidate.Validate(); err != nil {
		return err
	}
	*s = candidate
	return nil
}

// CenterTimbreFromTask reads only center_timbre. Absence does not upgrade or
// validate a historical execution domain. A present but invalid domain fails.
func CenterTimbreFromTask(paramsJSON string) (*FrozenCenterTimbre, error) {
	object, err := centerTimbreTaskObject(paramsJSON)
	if err != nil {
		return nil, err
	}
	return centerTimbreFromObject(object)
}

func centerTimbreFromObject(object map[string]json.RawMessage) (*FrozenCenterTimbre, error) {
	raw, exists := object["center_timbre"]
	if !exists {
		return nil, nil
	}
	if err := validateCenterTimbreTask(object); err != nil {
		return nil, err
	}
	snapshot, err := DecodeFrozenCenterTimbre(raw)
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

// WithCenterTimbre adds an explicit frozen domain without rewriting old fields.
// Nil leaves valid input unchanged; it never removes or repairs an existing domain.
// This helper does not persist, admit or execute a task.
func WithCenterTimbre(paramsJSON string, snapshot *FrozenCenterTimbre) (string, error) {
	object, err := centerTimbreTaskObject(paramsJSON)
	if err != nil {
		return "", err
	}
	existing, err := centerTimbreFromObject(object)
	if err != nil {
		return "", err
	}
	if snapshot == nil {
		return paramsJSON, nil
	}
	if err := validateCenterTimbreTask(object); err != nil {
		return "", err
	}
	raw, err := MarshalFrozenCenterTimbre(*snapshot)
	if err != nil {
		return "", err
	}
	if existing != nil {
		canonical, err := MarshalFrozenCenterTimbre(*existing)
		if err != nil {
			return "", err
		}
		if !bytes.Equal(canonical, raw) {
			return "", fmt.Errorf("%w: frozen domain changed", ErrCenterTimbreInvalid)
		}
		return paramsJSON, nil
	}
	// The validated object ends at its last closing brace. Keep every old byte.
	end := bytes.LastIndexByte([]byte(paramsJSON), '}')
	separator := ""
	if len(object) != 0 {
		separator = ","
	}
	return paramsJSON[:end] + separator + `"center_timbre":` + string(raw) + paramsJSON[end:], nil
}

func validateCenterTimbreTask(object map[string]json.RawMessage) error {
	for _, key := range []string{"highlight_center_execution", "highlight_execution"} {
		if _, exists := object[key]; exists {
			return fmt.Errorf("%w: incompatible %s", ErrCenterTimbreInvalid, key)
		}
	}
	if raw, exists := object["task_mode"]; exists {
		var mode string
		if err := domain.DecodeCenterJSON(raw, &mode); err != nil {
			return fmt.Errorf("%w: task_mode: %w", ErrCenterTimbreInvalid, err)
		}
		if mode != "" && mode != "standard" {
			return fmt.Errorf("%w: task_mode must be empty or standard", ErrCenterTimbreInvalid)
		}
	}
	return nil
}

// Parse only the envelope strictly. Legacy values may contain null and retain
// their own schema; strict center-domain decoding is deliberately separate.
func centerTimbreTaskObject(paramsJSON string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewBufferString(paramsJSON))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, fmt.Errorf("%w: task params must be an object", ErrCenterTimbreInvalid)
	}
	object := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: task key: %w", ErrCenterTimbreInvalid, err)
		}
		key, ok := token.(string)
		if !ok {
			return nil, ErrCenterTimbreInvalid
		}
		if _, exists := object[key]; exists {
			return nil, fmt.Errorf("%w: duplicate task key %s", ErrCenterTimbreInvalid, key)
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, fmt.Errorf("%w: task field %s: %w", ErrCenterTimbreInvalid, key, err)
		}
		object[key] = raw
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, ErrCenterTimbreInvalid
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing task JSON", ErrCenterTimbreInvalid)
	}
	return object, nil
}
