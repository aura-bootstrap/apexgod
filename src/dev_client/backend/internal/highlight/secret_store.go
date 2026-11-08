package highlight

import sharedsecret "fengshen-slicer/generation_server/highlight/secret"

// Keep the development backend API stable while the implementation is shared
// with the user backend. The aliases preserve concrete types and error identity.
var (
	ErrSecretUnavailable = sharedsecret.ErrSecretUnavailable
	ErrSecretNotFound    = sharedsecret.ErrSecretNotFound
	ErrSecretExists      = sharedsecret.ErrSecretExists
)

type SecretStore = sharedsecret.SecretStore
type MemorySecretStore = sharedsecret.MemorySecretStore
type DPAPISecretStore = sharedsecret.DPAPISecretStore

func NewSecretRevision() (string, error) { return sharedsecret.NewSecretRevision() }

func NewMemorySecretStore() *MemorySecretStore { return sharedsecret.NewMemorySecretStore() }

func NewSecretStore(root string) SecretStore { return sharedsecret.NewSecretStore(root) }
