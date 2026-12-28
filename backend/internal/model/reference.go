package model

import (
	"fmt"
	"strings"
)

type Backend string

const (
	BackendDirect  Backend = "direct"
	BackendSidecar Backend = "sidecar"
)

// Reference is the node's provider-independent model identity:
// backend + provider + model. The backend decides whether the node talks to
// the provider directly or through the subscription sidecar.
type Reference struct {
	Backend  Backend `json:"backend"`
	Provider string  `json:"provider"`
	Model    string  `json:"model"`
}

// String is the one spelling: backend:provider/model.
func (r Reference) String() string { return r.Connection() + "/" + r.Model }

// Connection is what the model is called through: backend:provider.
func (r Reference) Connection() string { return string(r.Backend) + ":" + r.Provider }

func ParseReference(value string) (Reference, error) {
	backend, rest, ok := strings.Cut(strings.TrimSpace(value), ":")
	provider, model, named := strings.Cut(rest, "/")
	if !ok || !named {
		return Reference{}, fmt.Errorf("model reference must be backend:provider/model, got %q", value)
	}
	reference := Reference{Backend: Backend(backend), Provider: provider, Model: model}
	if err := reference.Validate(); err != nil {
		return Reference{}, err
	}
	return reference, nil
}

func (r Reference) Validate() error {
	if r.Backend != BackendDirect && r.Backend != BackendSidecar {
		return fmt.Errorf("model backend must be direct or sidecar, got %q", r.Backend)
	}
	if strings.TrimSpace(r.Provider) == "" {
		return fmt.Errorf("model provider is required")
	}
	if strings.TrimSpace(r.Model) == "" {
		return fmt.Errorf("model id is required")
	}
	return nil
}
