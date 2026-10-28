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

type Factory func(contracts.ExecutionSnapshot) (contracts.Provider, error)

type Registry struct {
	mu        sync.RWMutex
	providers map[string]contracts.Provider
	factories map[string]Factory
}

func NewRegistry() *Registry {
	return &Registry{providers: make(map[string]contracts.Provider), factories: make(map[string]Factory)}
}

func (r *Registry) Register(name string, implementation contracts.Provider) error {
	if !contracts.ValidIdentifier(name) || implementation == nil {
		return errors.New("provider name and implementation are required")
	}
	if err := validateDescriptor(name, implementation); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[name]; exists {
		return fmt.Errorf("provider %q is already registered", name)
	}
	if _, exists := r.factories[name]; exists {
		return fmt.Errorf("provider %q is already registered", name)
	}
	r.providers[name] = implementation
	return nil
}

func (r *Registry) RegisterFactory(name string, factory Factory) error {
	if !contracts.ValidIdentifier(name) || factory == nil {
		return errors.New("provider name and factory are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[name]; exists {
		return fmt.Errorf("provider %q is already registered", name)
	}
	if _, exists := r.factories[name]; exists {
		return fmt.Errorf("provider %q is already registered", name)
	}
	r.factories[name] = factory
	return nil
}

func validateDescriptor(name string, implementation contracts.Provider) error {
	descriptor, err := implementation.Descriptor(context.Background())
	if err != nil {
		return fmt.Errorf("provider descriptor: %w", err)
	}
	if descriptor.Name != name {
		return fmt.Errorf("provider descriptor name %q does not match registration %q", descriptor.Name, name)
	}
	return nil
}

func (r *Registry) Resolve(name string) (contracts.Provider, error) {
	r.mu.RLock()
	implementation := r.providers[name]
	r.mu.RUnlock()
	if implementation == nil {
		return nil, unavailable()
	}
	return implementation, nil
}

func (r *Registry) ResolveExecution(name string, snapshot contracts.ExecutionSnapshot) (contracts.Provider, error) {
	r.mu.RLock()
	implementation := r.providers[name]
	factory := r.factories[name]
	r.mu.RUnlock()
	if implementation != nil {
		return implementation, nil
	}
	if factory == nil {
		return nil, unavailable()
	}
	implementation, err := factory(snapshot)
	if err != nil || implementation == nil || validateDescriptor(name, implementation) != nil {
		return nil, unavailable()
	}
	return implementation, nil
}

func unavailable() *contracts.Error {
	return &contracts.Error{
		Code: contracts.CodeProviderUnavailable, Message: "no documented provider adapter is available", Retryable: false,
	}
}
