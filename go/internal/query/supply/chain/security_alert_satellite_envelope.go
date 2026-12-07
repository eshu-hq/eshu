// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"encoding/json"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
)

// securityAlertComponentInstanceSchema is the schema_version a
// component-hosted collector instance's stored configuration carries. It is
// pinned here, not imported, because query must not depend on the
// coordinator packages
// (coordinator/component/activation.ConfigSchema carries the canonical
// value; coordinator/component_activation_config.go stamps it when it builds
// the stored document).
const securityAlertComponentInstanceSchema = "eshu.component.instance.v1"

// securityAlertSatelliteComponentID is the component id of the security
// alert satellite collector. Pinned, not imported, for the same reason.
const securityAlertSatelliteComponentID = "dev.eshu.collector.security_alerts"

// securityAlertSatelliteSourceSystem is the host source_system a
// security_alert satellite activation claims under. Pinned, not imported,
// for the same reason.
const securityAlertSatelliteSourceSystem = "security_alert"

// securityAlertComponentEnvelope is the query-side view of a
// component-hosted collector instance's stored configuration. Only the
// recognition fields and the targets block are decoded; versions, digests,
// runtime bindings, and limits are never read.
type securityAlertComponentEnvelope struct {
	SchemaVersion string `json:"schema_version"`
	ComponentID   string `json:"component_id"`
	Host          struct {
		SourceSystem string `json:"source_system"`
		Scope        struct {
			ID string `json:"id"`
		} `json:"scope"`
	} `json:"host"`
	ComponentConfig json.RawMessage `json:"component_config"`
}

// isSecurityAlertSatellite reports whether the envelope is a security_alert
// satellite activation: the component id or the host source_system names the
// satellite. Any other component contributes no security-alert target even
// when its component_config happens to carry a targets key.
func (e securityAlertComponentEnvelope) isSecurityAlertSatellite() bool {
	if strings.TrimSpace(e.ComponentID) == securityAlertSatelliteComponentID {
		return true
	}
	return strings.TrimSpace(e.Host.SourceSystem) == securityAlertSatelliteSourceSystem
}

// parseSecurityAlertComponentEnvelope parses raw as a component-instance
// envelope and reports whether it is a security_alert satellite one. A
// legacy raw configuration parses to an empty schema_version and reports
// false, so the legacy path still owns it.
func parseSecurityAlertComponentEnvelope(raw string) (securityAlertComponentEnvelope, bool) {
	var envelope securityAlertComponentEnvelope
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return securityAlertComponentEnvelope{}, false
	}
	if strings.TrimSpace(envelope.SchemaVersion) != securityAlertComponentInstanceSchema {
		return securityAlertComponentEnvelope{}, false
	}
	if !envelope.isSecurityAlertSatellite() {
		return securityAlertComponentEnvelope{}, false
	}
	return envelope, true
}

// targets decodes the envelope's targets: the component_config block first,
// then the host claim. Registry-planned satellite activations store no
// component_config block, so the host scope id alone contributes a bare
// host-scope target: it names no repository (an anchored read still reports
// the repository outside the target set), but it marks the scope as
// configured, so an unanchored read reaches the real per-scope state —
// no_committed_generation, reducer_backlog, or dead_lettered_domain —
// instead of collector_not_configured. A host scope id the collector would
// refuse contributes nothing, like any other unusable target.
func (e securityAlertComponentEnvelope) targets() []securityAlertTargetConfig {
	var out []securityAlertTargetConfig
	if len(e.ComponentConfig) != 0 {
		var block securityAlertCollectorConfig
		if err := json.Unmarshal(e.ComponentConfig, &block); err == nil {
			for _, target := range block.Targets {
				if normalized, ok := normalizeSecurityAlertTarget(target); ok {
					out = append(out, expandSecurityAlertOrgTarget(normalized)...)
				}
			}
		}
	}
	hostScope := strings.TrimSpace(e.Host.Scope.ID)
	if hostScope == "" || shard.HasMarker(hostScope) || hasSecurityAlertScopeID(out, hostScope) {
		return out
	}
	return append(out, securityAlertTargetConfig{Scope: "repository", ScopeID: hostScope})
}

// hasSecurityAlertScopeID reports whether any decoded target already covers
// the scope id, so the host claim never doubles a scope the block named.
func hasSecurityAlertScopeID(targets []securityAlertTargetConfig, scopeID string) bool {
	for _, target := range targets {
		if target.ScopeID == scopeID {
			return true
		}
	}
	return false
}
