package tools

import (
	"fmt"
	"sync"

	adktool "google.golang.org/adk/v2/tool"
)

// Registry stores uniquely named tool [Definition] entries in registration order
// and provides a name-to-[RiskLevel] lookup table.
type Registry struct {
	mu    sync.RWMutex
	order []string
	defs  map[string]Definition
}

// NewRegistry creates a [Registry] populated with defs in order.
// It fails if any definition is invalid or has a duplicate name.
func NewRegistry(defs ...Definition) (*Registry, error) {
	r := &Registry{
		defs: make(map[string]Definition, len(defs)),
	}
	for _, def := range defs {
		if err := r.Register(def); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Register validates def and adds it to the registry.
// Registering a duplicate tool name returns an error wrapping [ErrDuplicateTool].
func (r *Registry) Register(def Definition) error {
	if r == nil {
		return fmt.Errorf("%w: registry is nil", ErrInvalidTool)
	}
	normalized, err := normalizeDefinition(def)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.defs == nil {
		r.defs = make(map[string]Definition)
	}
	if _, exists := r.defs[normalized.Name]; exists {
		return fmt.Errorf("%w: tool %q is already registered", ErrDuplicateTool, normalized.Name)
	}
	r.defs[normalized.Name] = normalized
	r.order = append(r.order, normalized.Name)
	return nil
}

// Get returns the registered [Definition] for name, if present.
func (r *Registry) Get(name string) (Definition, bool) {
	if r == nil {
		return Definition{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	def, ok := r.defs[name]
	return def, ok
}

// LookupRisk returns the registered [RiskLevel] for name and whether it was found.
func (r *Registry) LookupRisk(name string) (RiskLevel, bool) {
	if r == nil {
		return "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	def, ok := r.defs[name]
	if !ok {
		return "", false
	}
	return def.Risk, true
}

// Risk returns the registered [RiskLevel] for name, defaulting to [RiskExternal]
// when name is not registered or the registry is nil.
func (r *Registry) Risk(name string) RiskLevel {
	if risk, ok := r.LookupRisk(name); ok {
		return risk
	}
	return RiskExternal
}

// ADKTools returns all registered ADK tools in registration order.
func (r *Registry) ADKTools() []adktool.Tool {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]adktool.Tool, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.defs[name].ADKTool)
	}
	return out
}

// Definitions returns a copy of all registered definitions in registration order.
func (r *Registry) Definitions() []Definition {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Definition, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.defs[name])
	}
	return out
}

// Len returns the number of registered tools.
func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	return len(r.order)
}

func normalizeDefinition(def Definition) (Definition, error) {
	if def.ADKTool == nil {
		return Definition{}, fmt.Errorf("%w: ADK tool must not be nil", ErrInvalidTool)
	}

	adkName := def.ADKTool.Name()
	if def.Name == "" {
		def.Name = adkName
	} else if def.Name != adkName {
		return Definition{}, fmt.Errorf("%w: definition name %q does not match ADK tool name %q", ErrInvalidTool, def.Name, adkName)
	}
	if err := validateName(def.Name); err != nil {
		return Definition{}, err
	}

	adkDesc := def.ADKTool.Description()
	if def.Description == "" {
		def.Description = adkDesc
	} else if def.Description != adkDesc {
		return Definition{}, fmt.Errorf("%w: definition description for tool %q does not match ADK tool description", ErrInvalidTool, def.Name)
	}
	if err := validateDescription(def.Name, def.Description); err != nil {
		return Definition{}, err
	}

	if !IsValidRisk(def.Risk) {
		return Definition{}, fmt.Errorf("%w: tool %q has unsupported risk level %q", ErrInvalidTool, def.Name, def.Risk)
	}

	return def, nil
}
