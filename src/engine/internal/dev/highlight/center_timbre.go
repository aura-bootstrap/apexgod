package highlight

import (
	"encoding/json"
	"errors"
	"fmt"

	"fengshen-slicer/engine/highlight/domain"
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
	if err := domain.DecodeCenterJSON(data, &snapshot); err != nil {
		return snapshot, fmt.Errorf("%w: %w", ErrCenterTimbreInvalid, err)
	}
	if err := snapshot.Validate(); err != nil {
		return snapshot, err
	}
	return snapshot, nil
}
