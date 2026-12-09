// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// LabelValueSet pairs one allowlisted label or tag name with its observed or
// matched values. Modeled as a slice of named entries rather than
// map[string][]string so the generated JSON Schema uses a typed object-array
// construct supported by collector/conformance.CompileSchema.
type LabelValueSet struct {
	// Name is the allowlisted label or tag name (for example "namespace",
	// "service", "job", or "service.name"). Required.
	Name string `json:"name"`

	// Values are the allowlisted observed or matched values for Name. Optional.
	Values []string `json:"values,omitempty"`
}
