// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import "github.com/eshu-hq/eshu/go/internal/workflow/component"

// ConfigSchema is the schema_version every generic component activation
// configuration must carry.
const ConfigSchema = component.ActivationConfigSchema

// Config is one component instance's parsed generic activation configuration.
type Config = component.ActivationConfig

// RuntimeConfig is the collector-SDK runtime binding a component activation
// declares: the SDK protocol version and the adapter (oci or process).
type RuntimeConfig = component.ActivationRuntimeConfig

// IsConfiguration reports whether raw collector-instance configuration is a
// generic component-extension activation document, so the extension host, not
// an in-tree planner, owns the instance.
func IsConfiguration(raw string) bool {
	return component.IsActivationConfiguration(raw)
}

// ParseConfig parses and validates raw collector-instance configuration as a
// generic component-extension activation configuration.
func ParseConfig(raw string) (Config, bool, error) {
	return component.ParseActivationConfig(raw)
}
