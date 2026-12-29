// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ActivationConfigSchema is the schema_version every generic component
// activation configuration must carry.
const ActivationConfigSchema = "eshu.component.instance.v1"

// ActivationConfig is one component instance's parsed generic activation
// configuration.
type ActivationConfig struct {
	SchemaVersion    string                       `json:"schema_version"`
	ComponentID      string                       `json:"component_id"`
	ComponentVersion string                       `json:"component_version"`
	Publisher        string                       `json:"publisher"`
	ManifestDigest   string                       `json:"manifest_digest"`
	ConfigHandle     string                       `json:"config_handle"`
	Host             *ActivationHostClaimMetadata `json:"host,omitempty"`
	Runtime          ActivationRuntimeConfig      `json:"runtime"`
	ScanInterval     json.RawMessage              `json:"scan_interval,omitempty"`
	ComponentConfig  json.RawMessage              `json:"component_config,omitempty"`
}

// ActivationRuntimeConfig is the collector-SDK runtime binding a component
// activation declares: the SDK protocol version and the adapter (oci or
// process).
type ActivationRuntimeConfig struct {
	SDKProtocol string `json:"sdk_protocol"`
	Adapter     string `json:"adapter"`
}

// IsActivationConfiguration reports whether raw collector-instance
// configuration is a generic component-extension activation document, so the
// extension host, not an in-tree planner, owns the instance.
func IsActivationConfiguration(raw string) bool {
	_, ok, err := ParseActivationConfig(raw)
	return ok || err != nil
}

// ParseActivationConfig parses and validates raw collector-instance
// configuration as a generic component-extension activation configuration.
func ParseActivationConfig(raw string) (ActivationConfig, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ActivationConfig{}, false, nil
	}
	var config ActivationConfig
	if err := json.Unmarshal([]byte(trimmed), &config); err != nil {
		return ActivationConfig{}, false, fmt.Errorf("decode component activation configuration: %w", err)
	}
	if strings.TrimSpace(config.SchemaVersion) == "" && strings.TrimSpace(config.ComponentID) == "" {
		return ActivationConfig{}, false, nil
	}
	if strings.TrimSpace(config.ComponentID) == "" &&
		strings.TrimSpace(config.SchemaVersion) != ActivationConfigSchema {
		return ActivationConfig{}, false, nil
	}
	if strings.TrimSpace(config.SchemaVersion) != ActivationConfigSchema {
		return ActivationConfig{}, false, fmt.Errorf(
			"component activation configuration schema_version must be %q",
			ActivationConfigSchema,
		)
	}
	if strings.TrimSpace(config.ComponentID) == "" {
		return ActivationConfig{}, false, fmt.Errorf("component activation configuration component_id is required")
	}
	if strings.TrimSpace(config.ComponentVersion) == "" {
		return ActivationConfig{}, false, fmt.Errorf("component activation configuration component_version is required")
	}
	if strings.TrimSpace(config.ManifestDigest) == "" {
		return ActivationConfig{}, false, fmt.Errorf("component activation configuration manifest_digest is required")
	}
	if strings.TrimSpace(config.ConfigHandle) == "" {
		return ActivationConfig{}, false, fmt.Errorf("component activation configuration config_handle is required")
	}
	if config.Host != nil {
		host := config.Host.Normalized()
		if host.Empty() {
			config.Host = nil
		} else {
			if err := host.Validate(); err != nil {
				return ActivationConfig{}, false, err
			}
			config.Host = &host
		}
	}
	componentConfig, err := normalizeActivationComponentConfig(config.ComponentConfig)
	if err != nil {
		return ActivationConfig{}, false, err
	}
	config.ComponentConfig = componentConfig
	if strings.TrimSpace(config.Runtime.SDKProtocol) == "" {
		return ActivationConfig{}, false, fmt.Errorf("component activation configuration runtime.sdk_protocol is required")
	}
	switch strings.TrimSpace(config.Runtime.SDKProtocol) {
	case CollectorSDKProtocolV1Alpha1, CollectorSDKProtocolV1Alpha2, CollectorSDKProtocolV1Alpha3:
	default:
		return ActivationConfig{}, false, fmt.Errorf(
			"component activation configuration runtime.sdk_protocol %q is unsupported",
			config.Runtime.SDKProtocol,
		)
	}
	if strings.TrimSpace(config.Runtime.Adapter) == "" {
		return ActivationConfig{}, false, fmt.Errorf("component activation configuration runtime.adapter is required")
	}
	switch strings.TrimSpace(config.Runtime.Adapter) {
	case RuntimeAdapterOCI, RuntimeAdapterProcess:
	default:
		return ActivationConfig{}, false, fmt.Errorf(
			"component activation configuration runtime.adapter %q is unsupported",
			config.Runtime.Adapter,
		)
	}
	return config, true, nil
}

func normalizeActivationComponentConfig(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("component activation configuration component_config must be a JSON object")
	}
	return trimmed, nil
}
