// Package provider contains registry/lifecycle concerns. Platform credentials,
// endpoints and raw DTOs stay inside their documented adapters.
package provider

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"fengshen-slicer/generation_server/contracts"
)

type Registry struct {
	mu        sync.RWMutex
	providers map[string]contracts.Provider
}

func NewRegistry() *Registry {
	return &Registry{providers: make(map[string]contracts.Provider)}
}

func (r *Registry) Register(name string, implementation contracts.Provider) error {
	if !contracts.ValidIdentifier(name) || implementation == nil {
		return errors.New("provider name and implementation are required")
	}
	descriptor, err := implementation.Descriptor(context.Background())
	if err != nil {
		return fmt.Errorf("provider descriptor: %w", err)
	}
	if descriptor.Name != name {
		return fmt.Errorf("provider descriptor name %q does not match registration %q", descriptor.Name, name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[name]; exists {
		return fmt.Errorf("provider %q is already registered", name)
	}
	r.providers[name] = implementation
	return nil
}

func (r *Registry) Resolve(name string) (contracts.Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	implementation := r.providers[name]
	if implementation == nil {
		return nil, &contracts.Error{
			Code:    contracts.CodeProviderUnavailable,
			Message: "no documented provider adapter is registered", Retryable: false,
		}
	}
	return implementation, nil
}
