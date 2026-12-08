// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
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
	// host_scope_membership_unknown, never an unconfigured collector.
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

// satelliteEnvelopeForeignBlockTarget is a hand-written static activation
// document whose component_config block names a scope id the planner never
// claims: the envelope's host claim is sa-sat-host, but the block target
// carries sa-block-foreign. The planner writes exactly one work item per
// activation under the host scope id
// (internal/coordinator/planner/component/extension/planner.go), and the
// collector refuses a generation under any other scope
// (internal/collector/claimed_service_validation.go), so the block target
// can never be collected.
const satelliteEnvelopeForeignBlockTarget = `{"schema_version":"eshu.component.instance.v1",` +
	`"component_id":"dev.eshu.collector.security_alerts",` +
	`"component_version":"1.2.3","publisher":"eshu-hq",` +
	`"manifest_digest":"sha256:abc","config_handle":"h",` +
	`"host":{"source_system":"security_alert","scope":{"id":"sa-sat-host","kind":"security_alert"}},` +
	`"runtime":{"sdk_protocol":"eshu.collector/v1alpha3","adapter":"oci"},` +
	`"component_config":{"targets":[{"provider":"github_dependabot","scope":"org",` +
	`"scope_id":"sa-block-foreign","organization":"example-org",` +
	`"allowed_repositories":["example-org/example-repo"]}]}}`

// satelliteEnvelopeMixedBlockTargets carries a two-target component_config
// block: one target for the claimed host scope and one for a foreign scope.
const satelliteEnvelopeMixedBlockTargets = `{"schema_version":"eshu.component.instance.v1",` +
	`"component_id":"dev.eshu.collector.security_alerts",` +
	`"component_version":"1.2.3","publisher":"eshu-hq",` +
	`"manifest_digest":"sha256:abc","config_handle":"h",` +
	`"host":{"source_system":"security_alert","scope":{"id":"sa-sat-host","kind":"security_alert"}},` +
	`"runtime":{"sdk_protocol":"eshu.collector/v1alpha3","adapter":"oci"},` +
	`"component_config":{"targets":[{"provider":"github_dependabot","scope":"repository",` +
	`"scope_id":"sa-sat-host","repository":"Example-Org/Example-Repo",` +
	`"allowed_repositories":["example-org/example-repo"]},` +
	`{"provider":"github_dependabot","scope":"repository",` +
	`"scope_id":"sa-sat-foreign","repository":"Example-Org/Foreign-Repo",` +
	`"allowed_repositories":["example-org/foreign-repo"]}]}}`

// TestSecurityAlertDecoderDropsBlockTargetsOutsideHostClaim is the P2(1)
// regression: a component_config target whose scope id differs from the
// envelope's host scope id names a scope no work item can carry, so it must
// not decode. Only the host-claim target remains, and no anchored read
// treats the foreign scope as covering.
func TestSecurityAlertDecoderDropsBlockTargetsOutsideHostClaim(t *testing.T) {
	t.Parallel()

	targets := decodeSecurityAlertTargets([]string{satelliteEnvelopeForeignBlockTarget})
	if got := securityAlertTargetScopeIDs(targets, nil, false); !slices.Equal(got, []string{"sa-sat-host"}) {
		t.Fatalf("unanchored scope ids = %v, want [sa-sat-host]", got)
	}
	if got := securityAlertTargetScopeIDs(targets, []string{"example-org/example-repo"}, true); len(got) != 0 {
		t.Fatalf("anchored scope ids = %v, want none: the foreign block scope is unclaimable", got)
	}
}

// TestSecurityAlertDecoderKeepsOnlyHostClaimBlockTarget is the P2(1)
// two-target regression: of a block naming the claimed host scope and a
// foreign scope, only the host-scope target decodes. The decoded host-scope
// target already covers the claim, so no bare host-scope target is added.
func TestSecurityAlertDecoderKeepsOnlyHostClaimBlockTarget(t *testing.T) {
	t.Parallel()

	targets := decodeSecurityAlertTargets([]string{satelliteEnvelopeMixedBlockTargets})
	if got := securityAlertTargetScopeIDs(targets, nil, false); !slices.Equal(got, []string{"sa-sat-host"}) {
		t.Fatalf("unanchored scope ids = %v, want [sa-sat-host]", got)
	}
	if got := securityAlertTargetScopeIDs(targets, []string{"example-org/example-repo"}, true); !slices.Equal(got, []string{"sa-sat-host"}) {
		t.Fatalf("anchored scope ids = %v, want [sa-sat-host]", got)
	}
	if got := securityAlertTargetScopeIDs(targets, []string{"example-org/foreign-repo"}, true); len(got) != 0 {
		t.Fatalf("anchored scope ids = %v, want none: the foreign block scope is unclaimable", got)
	}
}

// TestSecurityAlertHostOnlyEnvelopeAnchoredReportsUnknownMembership is the
// P2(2) regression: an anchored read over a host-scope-only satellite cannot
// prove the repository is outside every target — the satellite's repository
// membership lives in its activation file, not in its claim — so it reports
// host_scope_membership_unknown, never repository_outside_target_set.
func TestSecurityAlertHostOnlyEnvelopeAnchoredReportsUnknownMembership(t *testing.T) {
	t.Parallel()

	const cause = "missing_collector_completion"
	for route, target := range coverageRoutes(coverageTestRepositoryID) {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			store := &fakeSecurityAlertCollectionState{configs: []string{satelliteEnvelopeHostOnly}}
			code, body, resp := serveCoverage(context.Background(), t, coverageTestHandler(store, 0), target)
			if code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", code, body)
			}
			assertCoverage(t, resp, coverageWant{"not_configured", []string{"host_scope_membership_unknown"}, "fallback", "unavailable", cause, ""})
			assertNoTargetIdentity(t, body)
			assertCoverageInvariant(t, resp)
		})
	}
}

// TestSecurityAlertHostOnlyEnvelopeGrantReportsUnknownMembership is the P2(2)
// scoped-grant regression: a granted repository no decoded target provably
// covers reads host_scope_membership_unknown while a host-claim satellite is
// configured — alone and beside a legacy target that covers another grant.
func TestSecurityAlertHostOnlyEnvelopeGrantReportsUnknownMembership(t *testing.T) {
	t.Parallel()

	const cause = "missing_collector_completion"
	cases := []struct {
		name    string
		configs []string
		repoIDs []string
		states  map[string]SecurityAlertTargetState
	}{
		{"host-only satellite", []string{satelliteEnvelopeHostOnly}, []string{"repository:r_lonely"}, nil},
		{"host-only satellite beside a legacy target", []string{coverageTestRepoTarget, satelliteEnvelopeHostOnly}, []string{"repository:r_lonely"}, nil},
		// Unmapped-grant regression: a mapped grant beside a grant the
		// catalog never mapped still reports host_scope_membership_unknown
		// while a host-claim satellite is configured, pinning the
		// unmapped-grant branch of the classifier. The mapped grant reads
		// complete off its healthy stored generation, so only the
		// unmapped branch contributes the reason.
		{"mapped grant beside an unknown grant with host-claim satellite", []string{coverageTestRepoTarget, satelliteEnvelopeHostOnly}, []string{"repository:r_example", "repository:r_unknown"}, map[string]SecurityAlertTargetState{"sa-target-repo": {LatestWorkItemStatus: "completed", CommittedGeneration: true}}},
	}
	for _, tc := range cases {
		for route, target := range grantScopeUnanchoredRoutes() {
			t.Run(tc.name+"/"+route, func(t *testing.T) {
				t.Parallel()
				store := &fakeSecurityAlertCollectionState{configs: tc.configs, states: tc.states}
				ctx := grantScopedContext(tc.repoIDs, nil)
				code, body, resp := serveCoverage(ctx, t, grantScopeHandler(store), target)
				if code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", code, body)
				}
				assertCoverage(t, resp, coverageWant{"not_configured", []string{"host_scope_membership_unknown"}, "fallback", "unavailable", cause, ""})
				assertNoTargetIdentity(t, body)
				assertCoverageInvariant(t, resp)
			})
		}
	}
}

// TestSecurityAlertDecoderDropsShardedOrgLeavesOutsideHostClaim is the
// claim-mismatch regression: an org block target over shard.MaxRepositories
// repositories fans out to leaf scopes the planner never claims a work item
// under, so every leaf decodes away and only the bare host-claim target
// remains. An anchored read for an allowlisted repository then reports
// host_scope_membership_unknown instead of pinning a healthy satellite at
// still collecting (no_committed_generation on a shard leaf).
func TestSecurityAlertDecoderDropsShardedOrgLeavesOutsideHostClaim(t *testing.T) {
	t.Parallel()

	allowed := make([]string, 0, shard.MaxRepositories+1)
	for i := range shard.MaxRepositories + 1 {
		allowed = append(allowed, fmt.Sprintf("example-org/repo-%03d", i))
	}
	raw := `{"schema_version":"eshu.component.instance.v1",` +
		`"component_id":"dev.eshu.collector.security_alerts",` +
		`"host":{"source_system":"security_alert","scope":{"id":"sa-sat-host","kind":"security_alert"}},` +
		`"component_config":{"targets":[{"provider":"github_dependabot","scope":"org",` +
		`"scope_id":"sa-sat-host","organization":"example-org",` +
		`"allowed_repositories":["` + strings.Join(allowed, `","`) + `"]}]}}`

	targets := decodeSecurityAlertTargets([]string{raw})
	if len(targets) != 1 {
		t.Fatalf("sharded org block decoded to %d targets, want exactly the bare host-claim target", len(targets))
	}
	if got := targets[0]; got.ScopeID != "sa-sat-host" || !got.HostClaim {
		t.Fatalf("decoded target = %+v, want bare host-claim target for sa-sat-host", got)
	}
	for _, target := range targets {
		if shard.HasMarker(target.ScopeID) {
			t.Fatalf("decoded target scope %q carries a shard marker no work item can carry", target.ScopeID)
		}
	}
	if got := securityAlertTargetScopeIDs(targets, []string{"example-org/repo-000"}, true); len(got) != 0 {
		t.Fatalf("anchored scope ids = %v, want none: the shard leaves are unclaimable", got)
	}
	if verdict := securityAlertUncoveredVerdict(targets); !slices.Equal(verdict.reasons, []string{securityAlertReasonHostScopeMembershipUnknown}) {
		t.Fatalf("uncovered reasons = %v, want [host_scope_membership_unknown]", verdict.reasons)
	}
}

// satelliteEnvelopeShardMarkedBlockTarget carries a host-scope repository
// target plus a repository target whose scope id carries the shard marker
// the collector refuses: normalization drops it, but the block named its
// repository, so the membership stays unknowable.
const satelliteEnvelopeShardMarkedBlockTarget = `{"schema_version":"eshu.component.instance.v1",` +
	`"component_id":"dev.eshu.collector.security_alerts",` +
	`"host":{"source_system":"security_alert","scope":{"id":"sa-sat-host","kind":"security_alert"}},` +
	`"component_config":{"targets":[{"provider":"github_dependabot","scope":"repository",` +
	`"scope_id":"sa-sat-host","repository":"Example-Org/Example-Repo",` +
	`"allowed_repositories":["example-org/example-repo"]},` +
	`{"provider":"github_dependabot","scope":"repository",` +
	`"scope_id":"sa-sat-host#shard-0","repository":"Example-Org/Left-Repo",` +
	`"allowed_repositories":["example-org/left-repo"]}]}}`

// satelliteEnvelopeHostScopeTargetNamesNothing carries a single
// repository-scope target under the host scope id with no repository: it
// survives decoding but can never cover an anchored read, so the
// membership stays unknowable.
const satelliteEnvelopeHostScopeTargetNamesNothing = `{"schema_version":"eshu.component.instance.v1",` +
	`"component_id":"dev.eshu.collector.security_alerts",` +
	`"host":{"source_system":"security_alert","scope":{"id":"sa-sat-host","kind":"security_alert"}},` +
	`"component_config":{"targets":[{"provider":"github_dependabot","scope":"repository",` +
	`"scope_id":"sa-sat-host","allowed_repositories":[]}]}}`

// TestSecurityAlertDecoderDroppedTargetKeepsUnknownMembership is the
// contract-mismatch regression: a satellite block target dropped as
// unclaimable (a foreign scope here) still names a repository the
// satellite considered, so an anchored read for that repository reports
// host_scope_membership_unknown, never repository_outside_target_set.
func TestSecurityAlertDecoderDroppedTargetKeepsUnknownMembership(t *testing.T) {
	t.Parallel()

	const cause = "missing_collector_completion"
	catalog := selectorMatchContent{entries: []querycontract.RepositoryCatalogEntry{
		{ID: "repository:r_foreign", Name: "foreign-repo", RepoSlug: "example-org/foreign-repo"},
		{ID: "repository:r_left", Name: "left-repo", RepoSlug: "example-org/left-repo"},
	}}
	cases := []struct {
		name   string
		config string
		repoID string
	}{
		{"foreign scope", satelliteEnvelopeMixedBlockTargets, "repository:r_foreign"},
		{"shard-marked scope", satelliteEnvelopeShardMarkedBlockTarget, "repository:r_left"},
		{"host-scope target naming nothing", satelliteEnvelopeHostScopeTargetNamesNothing, "repository:r_foreign"},
	}
	for _, tc := range cases {
		handler := &Handler{
			Content:                      catalog,
			SecurityAlerts:               coverageRowsStore{rows: 0},
			SecurityAlertAggregates:      coverageRowsStore{rows: 0},
			SecurityAlertCollectionState: &fakeSecurityAlertCollectionState{configs: []string{tc.config}},
		}
		for route, target := range coverageRoutes(tc.repoID) {
			t.Run(tc.name+"/"+route, func(t *testing.T) {
				t.Parallel()
				code, body, resp := serveCoverage(context.Background(), t, handler, target)
				if code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %s", code, body)
				}
				assertCoverage(t, resp, coverageWant{"not_configured", []string{"host_scope_membership_unknown"}, "fallback", "unavailable", cause, ""})
				assertNoTargetIdentity(t, body)
				assertCoverageInvariant(t, resp)
			})
		}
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
