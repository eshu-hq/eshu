// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"encoding/json"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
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
// then the host claim. A component-hosted instance gets exactly one work
// item per activation, claimed under the host scope id
// (componentExtensionClaimIdentity), and the collector refuses a generation
// under any other scope (validateClaimedGeneration), so a block target
// decodes only when its scope id equals the host scope id: any other block
// scope can never be collected and would pin a healthy satellite at still
// collecting. The host-scope check runs after org-shard expansion, because
// an org target over shard.MaxRepositories repositories fans out to leaf
// scopes (host scope id plus a shard marker) the planner never claims a
// work item under: keeping any leaf would pin the same healthy satellite
// at still collecting on every anchored read its allowlist covers.
// Registry-planned satellite activations store no
// component_config block, so the host scope id alone contributes a bare
// host-scope target: it names no repository (an anchored read reports the
// membership unknown), but it marks the scope as configured, so an
// unanchored read reaches the real per-scope state —
// no_committed_generation, reducer_backlog, or dead_lettered_domain —
// instead of collector_not_configured. A dropped unclaimable block target
// (a foreign scope, an org-shard leaf the planner never claims, or a
// target normalization rejects for an empty or shard-marked scope id) still
// names a repository the satellite considered, so it marks the membership
// unknowable even when another host-scope target survives: the bare
// host-claim marker is synthesized alongside it (scope ids stay deduplicated
// downstream). The same holds when a surviving host-scope target names no
// repository at all. A host scope id the collector would
// refuse contributes nothing, like any other unusable target.
func (e securityAlertComponentEnvelope) targets() []securityAlertTargetConfig {
	hostScope := strings.TrimSpace(e.Host.Scope.ID)
	var out []securityAlertTargetConfig
	droppedUnclaimable := false
	if len(e.ComponentConfig) != 0 {
		var block securityAlertCollectorConfig
		if err := json.Unmarshal(e.ComponentConfig, &block); err == nil {
			for _, target := range block.Targets {
				normalized, ok := normalizeSecurityAlertTarget(target)
				if !ok {
					// A target the collector itself would refuse (empty or
					// shard-marked scope id) has no claimable scope, exactly
					// like a foreign scope: the block still named it, so the
					// membership stays unknowable.
					droppedUnclaimable = true
					continue
				}
				for _, expanded := range expandSecurityAlertOrgTarget(normalized) {
					if expanded.ScopeID != hostScope {
						droppedUnclaimable = true
						continue
					}
					out = append(out, expanded)
				}
			}
		}
	}
	if hostScope == "" || shard.HasMarker(hostScope) {
		return out
	}
	if hasSecurityAlertScopeID(out, hostScope) {
		// A surviving host-scope target that names no repository can never
		// cover an anchored read, so like a dropped target it marks the
		// membership unknowable.
		if (droppedUnclaimable || !securityAlertHostScopeTargetNamesRepository(out, hostScope)) && !securityAlertHasHostClaimTarget(out) {
			out = append(out, securityAlertHostClaimTarget(hostScope))
		}
		return out
	}
	return append(out, securityAlertHostClaimTarget(hostScope))
}

// securityAlertHostScopeTargetNamesRepository reports whether any decoded
// target under the host scope names a repository the classifier could
// cover: a repository target with a repository, or an org target with an
// organization or allowlist. Anything else under the host scope (an empty
// repository target, an org target with no organization and no allowlist)
// can never cover an anchored read.
func securityAlertHostScopeTargetNamesRepository(targets []securityAlertTargetConfig, hostScope string) bool {
	for _, target := range targets {
		if target.ScopeID != hostScope {
			continue
		}
		if strings.TrimSpace(target.Repository) != "" {
			return true
		}
		if target.Scope == securityAlertTargetScopeOrg && (strings.TrimSpace(target.Organization) != "" || len(target.AllowedRepositories) != 0) {
			return true
		}
	}
	return false
}

// securityAlertHostClaimTarget synthesizes the bare host-claim target for
// a satellite host scope: it names no repository, so it never covers an
// anchored read, but its HostClaim marker makes an uncovered verdict report
// host_scope_membership_unknown instead of asserting target-set exclusion.
func securityAlertHostClaimTarget(hostScope string) securityAlertTargetConfig {
	return securityAlertTargetConfig{Scope: "repository", ScopeID: hostScope, HostClaim: true}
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

// securityAlertOutsideTargetsVerdict is the verdict when an enabled instance
// exists but no target covers the requested repository. It carries no
// readiness envelope: the collector is configured, only target membership is
// missing, and coverage.reasons already names that.
func securityAlertOutsideTargetsVerdict() securityAlertCoverageVerdict {
	return securityAlertCoverageVerdict{
		coverageState:  securityAlertCoverageNotConfigured,
		reasons:        []string{securityAlertReasonRepositoryOutsideTargets},
		level:          querycontract.TruthLevelFallback,
		freshness:      querycontract.FreshnessUnavailable,
		collectorState: securityAlertCollectorStateOutsideTargets,
		cause:          querycontract.FreshnessCauseMissingCollectorCompletion,
	}
}

// securityAlertHostScopeMembershipUnknownVerdict is the verdict when an
// enabled component-hosted satellite is configured but no decoded target
// provably covers the requested repository. Same shape as the
// outside-targets verdict — the stage log keeps the bounded
// outside_target_set collector state — with a reason that names the
// unknowable membership instead of asserting it.
func securityAlertHostScopeMembershipUnknownVerdict() securityAlertCoverageVerdict {
	return securityAlertCoverageVerdict{
		coverageState:  securityAlertCoverageNotConfigured,
		reasons:        []string{securityAlertReasonHostScopeMembershipUnknown},
		level:          querycontract.TruthLevelFallback,
		freshness:      querycontract.FreshnessUnavailable,
		collectorState: securityAlertCollectorStateOutsideTargets,
		cause:          querycontract.FreshnessCauseMissingCollectorCompletion,
	}
}

// securityAlertHasHostClaimTarget reports whether any decoded target is a
// host-claim synthesis: an enabled satellite whose repository membership no
// read can prove.
func securityAlertHasHostClaimTarget(targets []securityAlertTargetConfig) bool {
	for _, target := range targets {
		if target.HostClaim {
			return true
		}
	}
	return false
}

// securityAlertUncoveredVerdict is the verdict when no decoded target
// provably covers the requested repositories. A configured host-claim
// satellite makes that membership unknowable, so the answer reports
// host_scope_membership_unknown instead of asserting
// repository_outside_target_set.
func securityAlertUncoveredVerdict(targets []securityAlertTargetConfig) securityAlertCoverageVerdict {
	if securityAlertHasHostClaimTarget(targets) {
		return securityAlertHostScopeMembershipUnknownVerdict()
	}
	return securityAlertOutsideTargetsVerdict()
}
