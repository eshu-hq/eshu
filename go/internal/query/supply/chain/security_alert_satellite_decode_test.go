// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"net/http"
	"slices"
	"testing"
)

// Satellite envelopes. A component-hosted security_alert instance stores its
// collector_instances configuration as an eshu.component.instance.v1
// activation document (coordinator/component/activation/config.go), not raw
// {"targets":[...]}. Registry-planned activations carry no component_config
// block (only vulnerability_intelligence, terraform_state, and the Go
// reachability scanner keep one), so their only signal is the host claim;
// static activation documents may carry the full targets block.
const (
	satelliteEnvelopeOrgTarget = `{"schema_version":"eshu.component.instance.v1",` +
		`"component_id":"dev.eshu.collector.security_alerts",` +
		`"component_version":"1.2.3","publisher":"eshu-hq",` +
		`"manifest_digest":"sha256:abc","config_handle":"h",` +
		`"host":{"source_system":"security_alert","scope":{"id":"sa-sat-org","kind":"security_alert"}},` +
		`"runtime":{"sdk_protocol":"eshu.collector/v1alpha3","adapter":"oci"},` +
		`"component_config":{"targets":[{"provider":"github_dependabot","scope":"org",` +
		`"scope_id":"sa-sat-org","organization":"Example-Org",` +
		`"allowed_repositories":["example-org/Example-Repo"]}]}}`

	satelliteEnvelopeHostOnly = `{"schema_version":"eshu.component.instance.v1",` +
		`"component_id":"dev.eshu.collector.security_alerts",` +
		`"component_version":"1.2.3","publisher":"eshu-hq",` +
		`"manifest_digest":"sha256:abc","config_handle":"h",` +
		`"host":{"source_system":"security_alert","scope":{"id":"sa-sat-host","kind":"security_alert"}},` +
		`"runtime":{"sdk_protocol":"eshu.collector/v1alpha3","adapter":"oci"}}`

	otherComponentEnvelope = `{"schema_version":"eshu.component.instance.v1",` +
		`"component_id":"dev.eshu.collector.vulnerability-intelligence",` +
		`"component_version":"1.2.3","publisher":"eshu-hq",` +
		`"manifest_digest":"sha256:abc","config_handle":"h",` +
		`"host":{"source_system":"vulnerability_intelligence","scope":{"id":"vuln-scope","kind":"vulnerability_intelligence"}},` +
		`"runtime":{"sdk_protocol":"eshu.collector/v1alpha3","adapter":"oci"},` +
		`"component_config":{"targets":[{"scope":"org","scope_id":"vuln-scope",` +
		`"organization":"example-org","allowed_repositories":["example-org/example-repo"]}]}}`
)

// TestSecurityAlertDecoderUnwrapsComponentConfigTargets is the NEW-2
// regression: a satellite envelope whose component_config carries targets
// decodes to those targets, so the instance is not misread as unconfigured.
func TestSecurityAlertDecoderUnwrapsComponentConfigTargets(t *testing.T) {
	t.Parallel()

	targets := decodeSecurityAlertTargets([]string{satelliteEnvelopeOrgTarget})
	if got := securityAlertTargetScopeIDs(targets, []string{"example-org/example-repo"}, true); !slices.Equal(got, []string{"sa-sat-org"}) {
		t.Fatalf("anchored covering scope ids = %v, want [sa-sat-org]", got)
	}
}

// TestSecurityAlertDecoderSynthesizesHostScopeTarget covers the
// registry-planned satellite activation, whose stored configuration carries
// no component_config block: the host claim alone must mark the scope as
// configured, so an unanchored read reaches the real per-scope state
// instead of reporting collector_not_configured.
func TestSecurityAlertDecoderSynthesizesHostScopeTarget(t *testing.T) {
	t.Parallel()

	targets := decodeSecurityAlertTargets([]string{satelliteEnvelopeHostOnly})
	if len(targets) == 0 {
		t.Fatal("host-only satellite envelope decoded to zero targets, want one host-scope target")
	}
	if got := securityAlertTargetScopeIDs(targets, nil, false); !slices.Equal(got, []string{"sa-sat-host"}) {
		t.Fatalf("unanchored scope ids = %v, want [sa-sat-host]", got)
	}
	// The bare host scope names no repository, so an anchored read reports
	// the repository outside the target set, never an unconfigured
	// collector.
	if got := securityAlertTargetScopeIDs(targets, []string{"example-org/example-repo"}, true); len(got) != 0 {
		t.Fatalf("anchored scope ids = %v, want none for a repository the bare host scope cannot prove it covers", got)
	}
}

// TestSecurityAlertDecoderIgnoresNonSatelliteEnvelopes proves the unwrap
// never steals another component's targets: only a security_alert satellite
// envelope contributes security-alert targets.
func TestSecurityAlertDecoderIgnoresNonSatelliteEnvelopes(t *testing.T) {
	t.Parallel()

	if targets := decodeSecurityAlertTargets([]string{otherComponentEnvelope}); len(targets) != 0 {
		t.Fatalf("non-satellite envelope decoded to %d targets, want zero", len(targets))
	}
}

// TestSecurityAlertDecoderDropsEnvelopeWithShardMarkerHostScope proves a
// host scope id the collector would refuse contributes no target.
func TestSecurityAlertDecoderDropsEnvelopeWithShardMarkerHostScope(t *testing.T) {
	t.Parallel()

	raw := `{"schema_version":"eshu.component.instance.v1",` +
		`"component_id":"dev.eshu.collector.security_alerts",` +
		`"host":{"source_system":"security_alert","scope":{"id":"sa#shard-01","kind":"security_alert"}}}`
	if targets := decodeSecurityAlertTargets([]string{raw}); len(targets) != 0 {
		t.Fatalf("shard-marker host scope decoded to %d targets, want zero", len(targets))
	}
}

// TestSecurityAlertDecoderKeepsLegacyAlongsideEnvelope proves legacy raw
// configurations and satellite envelopes decode together.
func TestSecurityAlertDecoderKeepsLegacyAlongsideEnvelope(t *testing.T) {
	t.Parallel()

	targets := decodeSecurityAlertTargets([]string{coverageTestRepoTarget, satelliteEnvelopeOrgTarget})
	if got := securityAlertTargetScopeIDs(targets, nil, false); !slices.Equal(got, []string{"sa-sat-org", "sa-target-repo"}) {
		t.Fatalf("unanchored scope ids = %v, want [sa-sat-org sa-target-repo]", got)
	}
}

// TestSecurityAlertSatelliteEnvelopeReadsConfiguredNotNotConfigured runs the
// full empty-answer verdict: a configured satellite instance behind an empty
// page reports its real state (here a healthy target with a drained queue
// reads complete), never collector_not_configured.
func TestSecurityAlertSatelliteEnvelopeReadsConfiguredNotNotConfigured(t *testing.T) {
	t.Parallel()

	committed := SecurityAlertTargetState{LatestWorkItemStatus: "completed", CommittedGeneration: true}
	store := &fakeSecurityAlertCollectionState{
		configs: []string{satelliteEnvelopeOrgTarget},
		states:  map[string]SecurityAlertTargetState{"sa-sat-org": committed},
		targetSets: map[string][]string{
			"sa-sat-org": {"example-org/example-repo"},
		},
	}
	for route, target := range coverageRoutes(coverageTestRepositoryID) {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			code, body, resp := serveCoverage(context.Background(), t, coverageTestHandler(store, 0), target)
			if code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", code, body)
			}
			assertCoverage(t, resp, coverageWant{"complete", nil, "exact", "fresh", "", "ready_zero_results"})
			assertNoTargetIdentity(t, body)
			assertCoverageInvariant(t, resp)
		})
	}
}

// TestSecurityAlertHostOnlyEnvelopeSurfacesBacklog runs the full verdict for
// the registry-planned (host-only) shape on an unanchored read: outstanding
// reducer work reads as reducer_backlog, proving the queue state is reached
// instead of short-circuiting to collector_not_configured.
func TestSecurityAlertHostOnlyEnvelopeSurfacesBacklog(t *testing.T) {
	t.Parallel()

	const target = "/api/v0/supply-chain/security-alerts/reconciliations?limit=10&cve_id=CVE-2026-0001"
	committed := SecurityAlertTargetState{LatestWorkItemStatus: "completed", CommittedGeneration: true}
	store := &fakeSecurityAlertCollectionState{
		configs: []string{satelliteEnvelopeHostOnly},
		states:  map[string]SecurityAlertTargetState{"sa-sat-host": committed},
		queueStates: map[string]SecurityAlertReconciliationQueueState{
			"sa-sat-host": {Outstanding: 2},
		},
	}
	code, body, resp := serveCoverage(context.Background(), t, coverageTestHandler(store, 0), target)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", code, body)
	}
	assertCoverage(t, resp, coverageWant{"target_incomplete", []string{"reducer_backlog"}, "derived", "building", "reducer_backlog", ""})
	assertNoTargetIdentity(t, body)
	assertCoverageInvariant(t, resp)
}
