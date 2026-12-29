// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

// NewDefaultRegistry constructs the canonical reducer catalog for the default
// domain definitions, wiring handlers for the domains implemented today and
// allowing additive registration of source-neutral domains when handlers are
// provided explicitly.
func NewDefaultRegistry(handlers DefaultHandlers) (Registry, error) {
	registry := NewRegistry()
	for _, def := range implementedDefaultDomainDefinitions(handlers) {
		if err := registry.Register(def); err != nil {
			return Registry{}, err
		}
	}

	return registry, nil
}
