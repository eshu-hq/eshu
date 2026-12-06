// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
)

// TestControlPlaneProjectsQueueClaimLatencyAndStuckWork verifies the unified
// read model surfaces queue depth, claim-latency, and stuck-work signals
// without inventing data the Report does not carry.
func TestControlPlaneProjectsQueueClaimLatencyAndStuckWork(t *testing.T) {
	report := Report{
		AsOf: time.Date(2026, 6, 19, 3, 0, 0, 0, time.UTC),
		Queue: QueueSnapshot{
			Total:                40,
			Outstanding:          12,
			Pending:              8,
			InFlight:             4,
			Retrying:             3,
			DeadLetter:           2,
			OverdueClaims:        5,
			OldestOutstandingAge: 9 * time.Minute,
		},
		Coordinator: &CoordinatorSnapshot{OldestPendingAge: 7 * time.Minute},
		QueueBlockages: []queue.Blockage{
			{Stage: "reducer", Domain: "workload_materialization", Blocked: 3, OldestAge: 6 * time.Minute},
			{Stage: "reducer", Domain: "deployable_unit_correlation", Blocked: 1, OldestAge: 2 * time.Minute},
		},
		RetryPolicies: []RetryPolicySummary{
			{Stage: "projector", MaxAttempts: 3, RetryDelay: 30 * time.Second},
		},
	}

	cp := ControlPlane(report)

	if cp.AsOf != report.AsOf {
		t.Fatalf("AsOf = %v, want %v", cp.AsOf, report.AsOf)
	}
	if cp.Queue.Outstanding != 12 || cp.Queue.Pending != 8 || cp.Queue.InFlight != 4 {
		t.Fatalf("queue depth not projected: %+v", cp.Queue)
	}
	if cp.Queue.OverdueClaims != 5 {
		t.Fatalf("OverdueClaims = %d, want 5", cp.Queue.OverdueClaims)
	}
	if cp.Queue.OldestOutstandingAge != 9*time.Minute {
		t.Fatalf("OldestOutstandingAge = %v, want 9m", cp.Queue.OldestOutstandingAge)
	}
	if cp.Queue.OldestPendingAge != 7*time.Minute {
		t.Fatalf("OldestPendingAge = %v, want 7m (from coordinator)", cp.Queue.OldestPendingAge)
	}
	if cp.Queue.BlockedConflicts != 2 {
		t.Fatalf("BlockedConflicts = %d, want 2 (one per blockage row)", cp.Queue.BlockedConflicts)
	}
	if len(cp.RetryPolicies) != 1 || cp.RetryPolicies[0].MaxAttempts != 3 {
		t.Fatalf("retry policies not projected: %+v", cp.RetryPolicies)
	}
}

// TestControlPlaneProjectsDeadLetterClasses verifies dead-letter pressure is
// surfaced by reducer-domain class, by the collector-generation commit path,
// and with the newest failure class for correlation.
func TestControlPlaneProjectsDeadLetterClasses(t *testing.T) {
	report := Report{
		AsOf: time.Date(2026, 6, 19, 3, 0, 0, 0, time.UTC),
		Queue: QueueSnapshot{
			DeadLetter: 4,
		},
		DomainBacklogs: []DomainBacklog{
			{Domain: "workload_materialization", DeadLetter: 3, OldestAge: 11 * time.Minute},
			{Domain: "deployable_unit_correlation", DeadLetter: 1, OldestAge: 4 * time.Minute},
			{Domain: "cloud_asset_resolution", DeadLetter: 0, Outstanding: 5},
		},
		CollectorGenerationDeadLetters: collector.GenerationDeadLetterSnapshot{
			DeadLetter:          2,
			ReplayRequested:     1,
			OldestDeadLetterAge: 20 * time.Minute,
		},
		LatestQueueFailure: &queue.FailureSnapshot{
			Stage:        "reducer",
			Domain:       "workload_materialization",
			Status:       "dead_letter",
			WorkItemID:   "wi-123",
			ScopeID:      "scope-abc",
			GenerationID: "gen-xyz",
			FailureClass: "merge_conflict",
			UpdatedAt:    time.Date(2026, 6, 19, 2, 55, 0, 0, time.UTC),
		},
	}

	cp := ControlPlane(report)

	if cp.DeadLetters.QueueDeadLetter != 4 {
		t.Fatalf("QueueDeadLetter = %d, want 4", cp.DeadLetters.QueueDeadLetter)
	}
	// Only domains with dead letters should appear in the class breakdown.
	if len(cp.DeadLetters.ByDomain) != 2 {
		t.Fatalf("ByDomain len = %d, want 2 (zero-deadletter domains excluded): %+v", len(cp.DeadLetters.ByDomain), cp.DeadLetters.ByDomain)
	}
	// Highest dead-letter domain first.
	if cp.DeadLetters.ByDomain[0].Domain != "workload_materialization" || cp.DeadLetters.ByDomain[0].DeadLetter != 3 {
		t.Fatalf("ByDomain[0] = %+v, want workload_materialization=3", cp.DeadLetters.ByDomain[0])
	}
	if cp.DeadLetters.CollectorGeneration.DeadLetter != 2 {
		t.Fatalf("collector generation dead letter not projected: %+v", cp.DeadLetters.CollectorGeneration)
	}
	if cp.DeadLetters.LatestFailureClass != "merge_conflict" {
		t.Fatalf("LatestFailureClass = %q, want merge_conflict", cp.DeadLetters.LatestFailureClass)
	}
	if cp.DeadLetters.LatestFailureScopeID != "scope-abc" || cp.DeadLetters.LatestFailureGenerationID != "gen-xyz" {
		t.Fatalf("latest failure correlation IDs not projected: %+v", cp.DeadLetters)
	}
}

// TestControlPlaneProjectsCollectorFamilies verifies collector families are
// grouped by kind with a promotion verdict and the newest proof artifact
// timestamp, and that the catalog spine yields at least one family.
func TestControlPlaneProjectsCollectorFamilies(t *testing.T) {
	report := Report{AsOf: time.Date(2026, 6, 19, 3, 0, 0, 0, time.UTC)}

	cp := ControlPlane(report)

	if len(cp.CollectorFamilies) == 0 {
		t.Fatalf("expected catalog-spine collector families, got none")
	}
	for _, fam := range cp.CollectorFamilies {
		if fam.CollectorKind == "" {
			t.Fatalf("collector family missing kind: %+v", fam)
		}
		if fam.PromotionState == "" {
			t.Fatalf("collector family missing promotion state: %+v", fam)
		}
	}
}

// TestControlPlaneCollectorFamilyWorstVerdictCarriesItsRuntimeFields guards the
// rollup: when a worse-verdict instance is selected, its claim and readback
// state must travel with the verdict so the row never mixes a failed verdict
// with a healthy sibling's runtime state.
func TestControlPlaneCollectorFamilyWorstVerdictCarriesItsRuntimeFields(t *testing.T) {
	healthy := collector.PromotionProof{
		CollectorKind:   "aws",
		PromotionState:  collector.PromotionImplemented,
		Health:          "healthy",
		ClaimState:      "claim_driven",
		ReducerReadback: "available",
		LastObservedAt:  time.Date(2026, 6, 19, 2, 0, 0, 0, time.UTC),
	}
	failed := collector.PromotionProof{
		CollectorKind:   "aws",
		PromotionState:  collector.PromotionFailed,
		Health:          "degraded",
		ClaimState:      "direct",
		ReducerReadback: "unavailable",
		LastObservedAt:  time.Date(2026, 6, 19, 1, 0, 0, 0, time.UTC),
	}

	families := rollupOperatorCollectorFamilies([]collector.PromotionProof{healthy, failed})
	if len(families) != 1 {
		t.Fatalf("families len = %d, want 1", len(families))
	}
	fam := families[0]
	if fam.PromotionState != collector.PromotionFailed {
		t.Fatalf("PromotionState = %q, want failed (worst verdict)", fam.PromotionState)
	}
	if fam.ClaimState != "direct" || fam.ReducerReadback != "unavailable" {
		t.Fatalf("worst-verdict runtime fields not carried: claim=%q readback=%q", fam.ClaimState, fam.ReducerReadback)
	}
	if !fam.LastObservedAt.Equal(time.Date(2026, 6, 19, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("LastObservedAt = %v, want newest across instances", fam.LastObservedAt)
	}
}

// TestControlPlaneAgedOutVulnerabilitySourceRollsUpAsStale pins the family
// rollup of #9477: one instance with a fresh partial run and one stopped
// instance whose sources aged out roll up to stale, the more severe verdict,
// with the source freshness blocker. Combining instances never lowers severity.
func TestControlPlaneAgedOutVulnerabilitySourceRollsUpAsStale(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-2 * time.Minute)
	old := now.Add(-15 * 24 * time.Hour)
	report := BuildReport(RawSnapshot{
		AsOf: now,
		Coordinator: &CoordinatorSnapshot{CollectorInstances: []collector.InstanceSummary{
			{InstanceID: "vuln-running", CollectorKind: "vulnerability_intelligence", Mode: "claim", Enabled: true, ClaimsEnabled: true, LastObservedAt: recent, UpdatedAt: recent},
			{InstanceID: "vuln-stopped", CollectorKind: "vulnerability_intelligence", Mode: "claim", Enabled: true, ClaimsEnabled: true, LastObservedAt: old, UpdatedAt: old},
		}},
		VulnerabilitySources: []collector.VulnerabilitySourceState{
			{CollectorInstanceID: "vuln-running", ScopeID: "a", Source: "osv", FreshnessState: "fresh", TerminalStatus: "partial", UpdatedAt: recent},
			{CollectorInstanceID: "vuln-stopped", ScopeID: "b", Source: "osv", FreshnessState: "stale", TerminalStatus: "succeeded", UpdatedAt: old},
		},
	}, Options{})

	for _, fam := range ControlPlane(report).CollectorFamilies {
		if fam.CollectorKind != "vulnerability_intelligence" {
			continue
		}
		if fam.PromotionState != collector.PromotionStale || fam.Health != "stale" {
			t.Fatalf("family = %q health %q (blockers %v), want stale/stale", fam.PromotionState, fam.Health, fam.Blockers)
		}
		if len(fam.Blockers) != 1 || fam.Blockers[0] != "vulnerability source stale: last success outside the source freshness window" {
			t.Fatalf("family blockers = %v, want the source freshness blocker", fam.Blockers)
		}
		return
	}
	t.Fatalf("vulnerability_intelligence family missing")
}

// TestControlPlaneReducerDomainsSortedAndCarryRetryState confirms reducer
// domains preserve retry/dead-letter/oldest-age signals for diagnosis.
func TestControlPlaneReducerDomainsSortedAndCarryRetryState(t *testing.T) {
	report := Report{
		AsOf: time.Date(2026, 6, 19, 3, 0, 0, 0, time.UTC),
		DomainBacklogs: []DomainBacklog{
			{Domain: "deployable_unit_correlation", Outstanding: 2, Retrying: 1, OldestAge: 3 * time.Minute},
			{Domain: "workload_materialization", Outstanding: 9, Retrying: 4, DeadLetter: 1, OldestAge: 12 * time.Minute},
		},
	}

	cp := ControlPlane(report)

	if len(cp.ReducerDomains) != 2 {
		t.Fatalf("ReducerDomains len = %d, want 2", len(cp.ReducerDomains))
	}
	if cp.ReducerDomains[0].Domain != "workload_materialization" {
		t.Fatalf("ReducerDomains not sorted by pressure: %+v", cp.ReducerDomains)
	}
	if cp.ReducerDomains[0].Retrying != 4 {
		t.Fatalf("reducer-domain retry state lost: %+v", cp.ReducerDomains[0])
	}
}

// TestControlPlaneCollectorFamilyActiveNotOverriddenByDisabledLegacy pins #12218:
// a retired disabled legacy instance coexisting with an enabled healthy sibling
// must not override the family verdict to disabled, and must surface separately
// in RetiredDisabledInstances; an all-disabled family still reports disabled.
func TestControlPlaneCollectorFamilyActiveNotOverriddenByDisabledLegacy(t *testing.T) {
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	retiredAt := now.Add(-48 * time.Hour)
	recent := now.Add(-2 * time.Minute)
	report := BuildReport(RawSnapshot{
		AsOf: now,
		Coordinator: &CoordinatorSnapshot{CollectorInstances: []collector.InstanceSummary{
			{
				InstanceID: "collector-aws-legacy", CollectorKind: "aws", Mode: "claim",
				Enabled: false, ClaimsEnabled: false, DeactivatedAt: retiredAt,
				LastObservedAt: retiredAt, UpdatedAt: retiredAt,
			},
			{
				InstanceID: "ext-aws-satellite", CollectorKind: "aws", Mode: "claim",
				Enabled: true, ClaimsEnabled: true,
				LastObservedAt: recent, UpdatedAt: recent,
			},
			{
				InstanceID: "collector-sbom-legacy", CollectorKind: "sbom_attestation", Mode: "claim",
				Enabled: false, ClaimsEnabled: false, DeactivatedAt: retiredAt,
				LastObservedAt: retiredAt, UpdatedAt: retiredAt,
			},
		}},
		CollectorFactEvidence: []collector.FactEvidence{{
			InstanceID: "ext-aws-satellite", CollectorKind: "aws", EvidenceSource: "reducer_facts",
			SourceSystems: []string{"aws"}, ObservationCount: 12,
			LastObservedAt: recent, UpdatedAt: recent,
		}},
	}, Options{})

	byKind := map[string]OperatorCollectorFamily{}
	for _, fam := range ControlPlane(report).CollectorFamilies {
		byKind[fam.CollectorKind] = fam
	}

	aws, ok := byKind["aws"]
	if !ok {
		t.Fatal("aws collector family missing")
	}
	if aws.PromotionState != collector.PromotionImplemented || aws.Health != "observed" {
		t.Fatalf("aws family = %q health=%q (blockers=%v), want implemented/observed", aws.PromotionState, aws.Health, aws.Blockers)
	}
	if len(aws.Blockers) != 0 {
		t.Fatalf("aws blockers = %v, want empty", aws.Blockers)
	}
	if len(aws.RetiredDisabledInstances) != 1 || aws.RetiredDisabledInstances[0].InstanceID != "collector-aws-legacy" {
		t.Fatalf("aws RetiredDisabledInstances = %#v, want [collector-aws-legacy]", aws.RetiredDisabledInstances)
	}

	sbom, ok := byKind["sbom_attestation"]
	if !ok {
		t.Fatal("sbom_attestation collector family missing")
	}
	if sbom.PromotionState != collector.PromotionDisabled {
		t.Fatalf("sbom_attestation PromotionState = %q, want disabled", sbom.PromotionState)
	}
	if len(sbom.RetiredDisabledInstances) != 0 {
		t.Fatalf("all-disabled sbom_attestation RetiredDisabledInstances = %#v, want empty", sbom.RetiredDisabledInstances)
	}
}
