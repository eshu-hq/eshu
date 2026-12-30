// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope/selection"
	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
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

	families := collector.RollupFamilyProofs([]collector.PromotionProof{healthy, failed})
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

func driftInstances(kinds int, asOf time.Time) []collector.InstanceSummary {
	instances := make([]collector.InstanceSummary, 0, kinds)
	// Descending kind order so the cap must sort before it truncates.
	for i := kinds - 1; i >= 0; i-- {
		instances = append(instances, collector.InstanceSummary{
			InstanceID:     fmt.Sprintf("drift-instance-%04d", i),
			CollectorKind:  fmt.Sprintf("zz-drift-kind-%04d", i),
			Mode:           "continuous",
			Enabled:        true,
			ClaimsEnabled:  true,
			LastObservedAt: asOf,
			UpdatedAt:      asOf,
		})
	}
	return instances
}

func countDriftFamilies(families []OperatorCollectorFamily) int {
	drift := 0
	for _, family := range families {
		if len(family.CollectorKind) > 8 && family.CollectorKind[:8] == "zz-drift" {
			drift++
		}
	}
	return drift
}

// TestControlPlaneBoundsCollectorFamilyDriftTail proves runtime collector kinds
// missing from the catalog cannot grow collector_families without limit: the
// first MaxOperatorDriftCollectorFamilies drift kinds (kind order) are kept,
// every catalog family is kept, and the cut is flagged.
func TestControlPlaneBoundsCollectorFamilyDriftTail(t *testing.T) {
	t.Parallel()

	const extra = 11
	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	catalogFamilies := len(collector.DefaultCatalog())
	cp := ControlPlane(Report{
		AsOf: asOf,
		Coordinator: &CoordinatorSnapshot{
			CollectorInstances: driftInstances(MaxOperatorDriftCollectorFamilies+extra, asOf),
		},
	})

	if got := countDriftFamilies(cp.CollectorFamilies); got != MaxOperatorDriftCollectorFamilies {
		t.Fatalf("drift families = %d, want %d", got, MaxOperatorDriftCollectorFamilies)
	}
	if got, want := len(cp.CollectorFamilies), catalogFamilies+MaxOperatorDriftCollectorFamilies; got != want {
		t.Fatalf("len(CollectorFamilies) = %d, want %d (catalog plus capped drift)", got, want)
	}
	if !cp.CollectorFamiliesTruncated {
		t.Fatal("CollectorFamiliesTruncated = false, want true when drift rows were dropped")
	}
	last := cp.CollectorFamilies[len(cp.CollectorFamilies)-1]
	if want := fmt.Sprintf("zz-drift-kind-%04d", MaxOperatorDriftCollectorFamilies-1); last.CollectorKind != want {
		t.Fatalf("last family = %q, want %q (first drift kinds in kind order are kept)", last.CollectorKind, want)
	}
}

// TestControlPlaneDriftAtTheCapIsNotTruncated pins that exactly the cap keeps
// every drift family and does not flag truncation.
func TestControlPlaneDriftAtTheCapIsNotTruncated(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	cp := ControlPlane(Report{
		AsOf: asOf,
		Coordinator: &CoordinatorSnapshot{
			CollectorInstances: driftInstances(MaxOperatorDriftCollectorFamilies, asOf),
		},
	})
	if got := countDriftFamilies(cp.CollectorFamilies); got != MaxOperatorDriftCollectorFamilies {
		t.Fatalf("drift families = %d, want %d", got, MaxOperatorDriftCollectorFamilies)
	}
	if cp.CollectorFamiliesTruncated {
		t.Fatal("CollectorFamiliesTruncated = true at the cap, want false")
	}
}

func TestBuildReportCarriesTheActiveWorkSource(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	source := ActiveWorkSource{
		Source: ActiveWorkSourceModel, Reason: ActiveWorkReasonFresh, AsOf: asOf.Add(-9 * time.Second), Age: 9 * time.Second,
	}
	report := BuildReport(RawSnapshot{AsOf: asOf, ActiveWorkSource: source}, DefaultOptions())
	if report.ActiveWorkSource != source {
		t.Fatalf("report.ActiveWorkSource = %+v, want %+v", report.ActiveWorkSource, source)
	}
}

func TestActiveWorkSourceJSONNamesTheContract(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	view := ActiveWorkSource{
		Source: ActiveWorkSourceLiveFallback, Reason: ActiveWorkReasonStale, AsOf: asOf, Age: 0,
	}.JSON()
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"source":"live_fallback","reason":"stale","as_of":"2026-10-06T12:00:00Z","age_seconds":0,"stale":false}`
	if string(encoded) != want {
		t.Fatalf("json = %s, want %s", encoded, want)
	}
}

func TestActiveWorkSourceIsOmittedWhenTheReaderReportsNone(t *testing.T) {
	t.Parallel()

	if got := (ActiveWorkSource{}).JSON(); got != nil {
		t.Fatalf("zero source JSON = %+v, want nil so a reader that does not report one adds no key", got)
	}
	payload, err := RenderJSON(BuildReport(RawSnapshot{}, DefaultOptions()))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, present := decoded["active_work_source"]; present {
		t.Fatal("RenderJSON emitted active_work_source for a snapshot with no source")
	}
}

func TestRenderJSONEmitsTheActiveWorkSource(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	raw := RawSnapshot{AsOf: asOf, ActiveWorkSource: ActiveWorkSource{
		Source: ActiveWorkSourceModel, Reason: ActiveWorkReasonFresh, AsOf: asOf.Add(-4500 * time.Millisecond), Age: 4500 * time.Millisecond,
	}}
	payload, err := RenderJSON(BuildReport(raw, DefaultOptions()))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Source *struct {
			Source string  `json:"source"`
			Reason string  `json:"reason"`
			AsOf   string  `json:"as_of"`
			Age    float64 `json:"age_seconds"`
			Stale  bool    `json:"stale"`
		} `json:"active_work_source"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Source == nil {
		t.Fatalf("active_work_source missing from %s", payload)
	}
	if got := *decoded.Source; got.Source != "model" || got.Reason != "fresh" || got.Age != 4.5 || got.Stale || got.AsOf != "2026-10-06T11:59:55.5Z" {
		t.Fatalf("active_work_source = %+v", got)
	}
}

func TestBuildReportCarriesTheTerraformStateSource(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 10, 7, 9, 30, 0, 0, time.UTC)
	source := ActiveWorkSource{
		Source: ActiveWorkSourceModel, Reason: ActiveWorkReasonFresh, AsOf: asOf.Add(-12 * time.Second), Age: 12 * time.Second,
	}
	report := BuildReport(RawSnapshot{AsOf: asOf, TerraformStateSource: source}, DefaultOptions())
	if report.TerraformStateSource != source {
		t.Fatalf("report.TerraformStateSource = %+v, want %+v", report.TerraformStateSource, source)
	}
	if report.ActiveWorkSource != (ActiveWorkSource{}) {
		t.Fatalf("report.ActiveWorkSource = %+v, want it untouched by the Terraform-state marker", report.ActiveWorkSource)
	}
}

// TestRenderJSONEmitsTheTerraformStateSourceBesideTheSection: the marker is a
// sibling of terraform_state, so it is present even when the section is empty
// and omitted from the payload (an empty section renders no key).
func TestRenderJSONEmitsTheTerraformStateSourceBesideTheSection(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 10, 7, 9, 30, 0, 0, time.UTC)
	raw := RawSnapshot{AsOf: asOf, TerraformStateSource: ActiveWorkSource{
		Source: ActiveWorkSourceLiveFallback, Reason: ActiveWorkReasonStale, AsOf: asOf,
	}}
	payload, err := RenderJSON(BuildReport(raw, DefaultOptions()))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, present := decoded["terraform_state"]; present {
		t.Fatal("an empty Terraform-state section rendered a key; the marker must not depend on it")
	}
	var source ActiveWorkSourceJSON
	if err := json.Unmarshal(decoded["terraform_state_source"], &source); err != nil {
		t.Fatalf("terraform_state_source: %v in %s", err, payload)
	}
	if source.Source != "live_fallback" || source.Reason != "stale" || source.AsOf != "2026-10-07T09:30:00Z" || source.Stale {
		t.Fatalf("terraform_state_source = %+v", source)
	}
	if _, present := decoded["active_work_source"]; present {
		t.Fatal("RenderJSON emitted active_work_source for a snapshot with none")
	}
}

func TestRenderJSONOmitsTheTerraformStateSourceWhenTheReaderReportsNone(t *testing.T) {
	t.Parallel()

	payload, err := RenderJSON(BuildReport(RawSnapshot{}, DefaultOptions()))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, present := decoded["terraform_state_source"]; present {
		t.Fatal("RenderJSON emitted terraform_state_source for a snapshot with no source")
	}
}

func TestChangedSinceFilterNormalizeClampsSampleLimit(t *testing.T) {
	t.Parallel()

	zero := changedsince.Filter{ScopeID: "  s  ", SampleLimit: 0}.Normalize()
	if zero.ScopeID != "s" {
		t.Fatalf("ScopeID = %q, want trimmed", zero.ScopeID)
	}
	if zero.SampleLimit != changedsince.DefaultSampleLimit {
		t.Fatalf("SampleLimit = %d, want default %d", zero.SampleLimit, changedsince.DefaultSampleLimit)
	}

	over := changedsince.Filter{Repository: "acme/app", SampleLimit: changedsince.MaxSampleLimit + 100}.Normalize()
	if over.SampleLimit != changedsince.MaxSampleLimit {
		t.Fatalf("SampleLimit = %d, want clamp %d", over.SampleLimit, changedsince.MaxSampleLimit)
	}
}

func TestChangedSinceFilterSelectorsAndReferences(t *testing.T) {
	t.Parallel()

	if (changedsince.Filter{}).HasScopeSelector() {
		t.Fatal("empty filter should not have a scope selector")
	}
	if !(changedsince.Filter{Repository: "acme/app"}).HasScopeSelector() {
		t.Fatal("repository filter should have a scope selector")
	}
	if (changedsince.Filter{}).HasSinceReference() {
		t.Fatal("empty filter should not have a since reference")
	}
	if !(changedsince.Filter{SinceGenerationID: "gen-1"}).HasSinceReference() {
		t.Fatal("generation filter should have a since reference")
	}
	if !(changedsince.Filter{SinceObservedAt: time.Now()}).HasSinceReference() {
		t.Fatal("observed-at filter should have a since reference")
	}
}

func TestChangedSinceCountsTotal(t *testing.T) {
	t.Parallel()

	counts := changedsince.Counts{Added: 1, Updated: 2, Unchanged: 3, Retired: 4, Superseded: 5}
	if got, want := counts.Total(), 15; got != want {
		t.Fatalf("Total() = %d, want %d", got, want)
	}
}

func TestChangedSinceClassificationsClosedSet(t *testing.T) {
	t.Parallel()

	if got, want := len(changedsince.Classifications), 5; got != want {
		t.Fatalf("classification count = %d, want %d", got, want)
	}
	if changedsince.Classifications[0] != changedsince.Added ||
		changedsince.Classifications[3] != changedsince.Retired {
		t.Fatalf("classification order changed: %v", changedsince.Classifications)
	}
}

func TestChangedSinceTimestampZeroIsEmpty(t *testing.T) {
	t.Parallel()

	if got := changedsince.Timestamp(time.Time{}); got != "" {
		t.Fatalf("zero timestamp = %q, want empty", got)
	}
	at := time.Date(2026, 6, 9, 10, 0, 0, 0, time.UTC)
	if got, want := changedsince.Timestamp(at), "2026-06-09T10:00:00Z"; got != want {
		t.Fatalf("timestamp = %q, want %q", got, want)
	}
}

func TestGenerationLifecycleFilterNormalizeClampsLimit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		limit int
		want  int
	}{
		{name: "zero defaults", limit: 0, want: generation.DefaultLifecycleLimit},
		{name: "negative defaults", limit: -5, want: generation.DefaultLifecycleLimit},
		{name: "within range preserved", limit: 75, want: 75},
		{name: "above cap clamped", limit: generation.MaxLifecycleLimit + 100, want: generation.MaxLifecycleLimit},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := generation.LifecycleFilter{Limit: tc.limit}.Normalize()
			if got.Limit != tc.want {
				t.Fatalf("Normalize().Limit = %d, want %d", got.Limit, tc.want)
			}
		})
	}
}

func TestGenerationLifecycleFilterNormalizeTrimsSelectors(t *testing.T) {
	t.Parallel()

	got := generation.LifecycleFilter{
		ScopeID:       "  scope-1 ",
		Repository:    " github.com/acme/app ",
		CollectorKind: " git ",
		SourceSystem:  " github ",
		GenerationID:  " gen-1 ",
		Status:        " active ",
	}.Normalize()

	if got.ScopeID != "scope-1" || got.Repository != "github.com/acme/app" ||
		got.CollectorKind != "git" || got.SourceSystem != "github" ||
		got.GenerationID != "gen-1" || got.Status != "active" {
		t.Fatalf("Normalize() did not trim selectors: %+v", got)
	}
}

func TestGenerationLifecycleFilterHasScopeSelector(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		filter generation.LifecycleFilter
		want   bool
	}{
		{name: "scope id", filter: generation.LifecycleFilter{ScopeID: "scope-1"}, want: true},
		{name: "repository", filter: generation.LifecycleFilter{Repository: "repo"}, want: true},
		{name: "generation id", filter: generation.LifecycleFilter{GenerationID: "gen-1"}, want: true},
		{name: "collector only is broad", filter: generation.LifecycleFilter{CollectorKind: "git"}, want: false},
		{name: "status only is broad", filter: generation.LifecycleFilter{Status: "active"}, want: false},
		{name: "empty is broad", filter: generation.LifecycleFilter{}, want: false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.filter.HasScopeSelector(); got != tc.want {
				t.Fatalf("HasScopeSelector() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGenerationLifecycleTimestamp(t *testing.T) {
	t.Parallel()

	if got := generation.LifecycleTimestamp(time.Time{}); got != "" {
		t.Fatalf("zero time = %q, want empty", got)
	}
	ts := time.Date(2026, 6, 9, 12, 30, 0, 0, time.FixedZone("x", 3600))
	if got := generation.LifecycleTimestamp(ts); got != "2026-06-09T11:30:00Z" {
		t.Fatalf("formatted time = %q, want RFC3339 UTC", got)
	}
}

func selectionCountsFixture() RepositorySelectionCounts {
	return RepositorySelectionCounts{
		States:          map[string]int{"selected": 777, "not_listed": 25},
		Classifications: map[string]int{"transferred": 22, "renamed": 1, "not_found_or_inaccessible": 1, "unclassified": 1},
	}
}

func TestBuildReportCarriesRepositorySelection(t *testing.T) {
	t.Parallel()

	raw := RawSnapshot{RepositorySelection: selectionCountsFixture()}
	got := BuildReport(raw, DefaultOptions()).RepositorySelection
	if len(got.States) != 2 || got.States["not_listed"] != 25 || len(got.Classifications) != 4 {
		t.Fatalf("RepositorySelection = %+v, want the fixture counts", got)
	}
	got.States["not_listed"] = 0
	if raw.RepositorySelection.States["not_listed"] != 25 {
		t.Fatal("BuildReport aliases the reader maps: later reader mutations leak into the report")
	}
}

func TestRenderJSONRepositorySelection(t *testing.T) {
	t.Parallel()

	populated, err := RenderJSON(BuildReport(RawSnapshot{RepositorySelection: selectionCountsFixture()}, DefaultOptions()))
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(populated, &body); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	section, ok := body["repository_selection"].(map[string]any)
	if !ok {
		t.Fatalf("repository_selection = %#v, want the counts section", body["repository_selection"])
	}
	states, ok := section["states"].(map[string]any)
	if !ok || states["not_listed"] != float64(25) || states["selected"] != float64(777) {
		t.Fatalf("states = %#v, want selected 777 and not_listed 25", section["states"])
	}
	classes, ok := section["classifications"].(map[string]any)
	if !ok || classes["transferred"] != float64(22) || classes["unclassified"] != float64(1) {
		t.Fatalf("classifications = %#v, want the verdict shares", section["classifications"])
	}

	empty, err := RenderJSON(BuildReport(RawSnapshot{}, DefaultOptions()))
	if err != nil {
		t.Fatalf("RenderJSON() error = %v", err)
	}
	if strings.Contains(string(empty), "repository_selection") {
		t.Fatal("empty selection evidence must stay out of the JSON surface")
	}
}

func TestRenderTextRepositorySelection(t *testing.T) {
	t.Parallel()

	text := RenderText(BuildReport(RawSnapshot{RepositorySelection: selectionCountsFixture()}, DefaultOptions()))
	if !strings.Contains(text, "Repository selection: ") || !strings.Contains(text, "not_listed") || !strings.Contains(text, "transferred") {
		t.Fatalf("text missing the selection line:\n%s", text)
	}
	if strings.Contains(RenderText(BuildReport(RawSnapshot{}, DefaultOptions())), "Repository selection:") {
		t.Fatal("empty selection evidence must stay out of the text surface")
	}
}

// TestComputeRepositoryFreshnessVerdict exercises every branch of the
// verdict precedence documented on ComputeRepositoryFreshnessVerdict,
// including the empty-observed-commit honesty cases (#5143) and the
// shared-enrichment-only building case that must never be attributed to the
// repo's own stages.
func TestComputeRepositoryFreshnessVerdict(t *testing.T) {
	t.Parallel()

	baseGeneration := RepositoryFreshnessGeneration{ID: "gen-1", Status: "active", TriggerKind: "push"}

	tests := []struct {
		name           string
		snapshot       RepositoryFreshnessSnapshot
		expectedCommit string
		want           RepositoryFreshnessVerdict
	}{
		{
			name:     "unresolved repository has no scope at all",
			snapshot: RepositoryFreshnessSnapshot{Resolved: false},
			want:     RepositoryFreshnessUnknown,
		},
		{
			name: "resolved scope with no generation",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:      true,
				ScopeKind:     "repository",
				HasGeneration: false,
			},
			want: RepositoryFreshnessUnknown,
		},
		{
			name: "non-git scope with empty commit is unknown even though stages are drained",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "aws_account",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
			},
			want: RepositoryFreshnessUnknown,
		},
		{
			name: "git scope with empty commit (pre-delta-baseline) still computes current honestly",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
			},
			want: RepositoryFreshnessCurrent,
		},
		{
			name: "queued webhook push not yet observed takes precedence over drained stages",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
				UnobservedPush: &RepositoryFreshnessUnobservedPush{TargetSHA: "def456"},
			},
			want: RepositoryFreshnessUnobserved,
		},
		{
			name: "expected commit mismatch while generation is still progressing is behind",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: false, Projected: false},
			},
			expectedCommit: "def456",
			want:           RepositoryFreshnessBehind,
		},
		{
			name: "expected commit mismatch while everything else is idle is still behind, never fabricated current",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
			},
			expectedCommit: "def456",
			want:           RepositoryFreshnessBehind,
		},
		{
			name: "own reduced stage outstanding is building",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: false, Projected: true, Materialized: true},
			},
			want: RepositoryFreshnessBuilding,
		},
		{
			name: "own projected stage outstanding is building",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: false, Materialized: true},
			},
			want: RepositoryFreshnessBuilding,
		},
		{
			name: "shared enrichment pending only (own stages fully drained) is still building",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: false},
				SharedEnrichment: RepositoryFreshnessSharedEnrichment{
					Pending:        true,
					PendingDomains: []RepositoryFreshnessPendingDomain{{Domain: "deployment_mapping", Count: 3}},
				},
			},
			want: RepositoryFreshnessBuilding,
		},
		{
			name: "fully drained with no expected commit is current",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
			},
			want: RepositoryFreshnessCurrent,
		},
		{
			name: "fully drained with matching expected commit is current",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
			},
			expectedCommit: "abc123",
			want:           RepositoryFreshnessCurrent,
		},
		{
			name: "expected commit is trimmed before comparison",
			snapshot: RepositoryFreshnessSnapshot{
				Resolved:       true,
				ScopeKind:      "repository",
				HasGeneration:  true,
				Generation:     baseGeneration,
				ObservedCommit: "abc123",
				Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
			},
			expectedCommit: "  abc123  ",
			want:           RepositoryFreshnessCurrent,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := ComputeRepositoryFreshnessVerdict(tt.snapshot, tt.expectedCommit)
			if got != tt.want {
				t.Fatalf("ComputeRepositoryFreshnessVerdict() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestComputeRepositoryFreshnessVerdictRetirementRuleZero proves the #7766
// rule-0 precedence: an open non-complete tombstone answers retiring and a
// complete tombstone answers retired, ahead of every commit, build,
// selection, and unknown rule below. The tombstone is the operator's explicit
// retirement act, so it outranks even a fully drained current read.
func TestComputeRepositoryFreshnessVerdictRetirementRuleZero(t *testing.T) {
	t.Parallel()

	drained := RepositoryFreshnessSnapshot{
		Resolved:       true,
		ScopeKind:      "repository",
		HasGeneration:  true,
		Generation:     RepositoryFreshnessGeneration{ID: "gen-1", Status: "active", TriggerKind: "push"},
		ObservedCommit: "abc123",
		Stages:         RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true},
	}

	tests := []struct {
		name     string
		snapshot RepositoryFreshnessSnapshot
		want     RepositoryFreshnessVerdict
	}{
		{
			name: "open pending tombstone on a drained repo is retiring, not current",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := drained
				s.Retirement = &RepositoryFreshnessRetirement{State: "pending", RetirementID: "rr_1"}
				return s
			}(),
			want: RepositoryFreshnessRetiring,
		},
		{
			name: "open running tombstone with outstanding work is retiring, not building",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := drained
				s.Stages.Reduced = false
				s.Retirement = &RepositoryFreshnessRetirement{State: "running", RetirementID: "rr_1"}
				return s
			}(),
			want: RepositoryFreshnessRetiring,
		},
		{
			name: "complete tombstone on a drained repo is retired, not current",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := drained
				s.Retirement = &RepositoryFreshnessRetirement{State: "complete", RetirementID: "rr_1"}
				return s
			}(),
			want: RepositoryFreshnessRetired,
		},
		{
			name: "complete tombstone with no resolved scope is retired, not unknown",
			snapshot: RepositoryFreshnessSnapshot{
				RepositoryID: "repo-gone",
				Retirement:   &RepositoryFreshnessRetirement{State: "complete", RetirementID: "rr_1"},
			},
			want: RepositoryFreshnessRetired,
		},
		{
			name:     "no tombstone keeps the drained repo current",
			snapshot: drained,
			want:     RepositoryFreshnessCurrent,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ComputeRepositoryFreshnessVerdict(tt.snapshot, ""); got != tt.want {
				t.Fatalf("ComputeRepositoryFreshnessVerdict() = %q, want %q", got, tt.want)
			}
		})
	}
}

var (
	verdictNow    = time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	verdictWindow = 48 * time.Hour
	// verdictSince is when every excluded fixture row entered its state.
	verdictSince = verdictNow.Add(-time.Hour)
)

// selectionFor runs the production aggregation over rows at verdictNow with
// the scope's newest generation observed at latest, so these cases exercise
// the same liveness, confirmation, and rule (d) checks the reader applies.
func selectionFor(t *testing.T, latest time.Time, rows ...selection.Observation) RepositoryFreshnessSelection {
	t.Helper()
	summary, err := selection.Summarize(rows, verdictNow, func() (time.Time, error) { return latest, nil })
	if err != nil {
		t.Fatalf("Summarize() error = %v", err)
	}
	return summary
}

func observation(selectorID string, state selection.State, cycles int) selection.Observation {
	return selection.Observation{
		SelectorID:      selectorID,
		State:           state,
		LastListedAt:    verdictSince,
		StateSince:      verdictSince,
		StateCycleCount: cycles,
		EvaluatedAt:     verdictNow,
		LivenessWindow:  verdictWindow,
	}
}

func expired(o selection.Observation) selection.Observation {
	o.EvaluatedAt = verdictNow.Add(-verdictWindow - time.Second)
	return o
}

// TestComputeRepositoryFreshnessVerdictSelection covers the #7625
// not_selected verdict at precedence 2: after unknown, before unobserved,
// behind, building, and current. Only selection state not_selected changes
// the verdict; unknown, selected, pending_confirmation, and
// excluded_still_ingested all fall through.
func TestComputeRepositoryFreshnessVerdictSelection(t *testing.T) {
	t.Parallel()

	drained := RepositoryFreshnessStages{Collected: true, Reduced: true, Projected: true, Materialized: true}
	built := func(sel RepositoryFreshnessSelection) RepositoryFreshnessSnapshot {
		return RepositoryFreshnessSnapshot{
			Resolved:       true,
			ScopeKind:      "repository",
			HasGeneration:  true,
			Generation:     RepositoryFreshnessGeneration{ID: "gen-1", Status: "active", TriggerKind: "push"},
			ObservedCommit: "abc123",
			Stages:         drained,
			Selection:      sel,
		}
	}
	before := verdictSince.Add(-time.Hour)
	unknown := selectionFor(t, before)
	confirmed := selectionFor(t, before, observation("sel-a", selection.StateNotListed, 2))
	push := &RepositoryFreshnessUnobservedPush{TargetSHA: "def456"}

	tests := []struct {
		name           string
		snapshot       RepositoryFreshnessSnapshot
		expectedCommit string
		want           RepositoryFreshnessVerdict
	}{
		{name: "no live rows keeps current", snapshot: built(unknown), want: RepositoryFreshnessCurrent},
		{name: "a read that stopped before selection keeps current", snapshot: built(RepositoryFreshnessSelection{}), want: RepositoryFreshnessCurrent},
		{
			name: "no live rows keeps unobserved",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := built(unknown)
				s.UnobservedPush = push
				return s
			}(),
			want: RepositoryFreshnessUnobserved,
		},
		{name: "no live rows keeps behind", snapshot: built(unknown), expectedCommit: "def456", want: RepositoryFreshnessBehind},
		{
			name: "no live rows keeps building",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := built(unknown)
				s.Stages.Projected = false
				return s
			}(),
			want: RepositoryFreshnessBuilding,
		},
		{
			name: "expired selector rows read unknown",
			snapshot: built(selectionFor(t, before,
				expired(observation("sel-a", selection.StateArchivedExcluded, 9)),
				expired(observation("sel-b", selection.StateNotListed, 9)))),
			want: RepositoryFreshnessCurrent,
		},
		{name: "live selected keeps current", snapshot: built(selectionFor(t, before, observation("sel-a", selection.StateSelected, 3))), want: RepositoryFreshnessCurrent},
		{name: "one unlisted cycle is pending", snapshot: built(selectionFor(t, before, observation("sel-a", selection.StateNotListed, 1))), want: RepositoryFreshnessCurrent},
		{name: "confirmed unlisted is not_selected", snapshot: built(confirmed), want: RepositoryFreshnessNotSelected},
		{
			name:     "a first archived exclusion is pending, not immediate",
			snapshot: built(selectionFor(t, before, observation("sel-a", selection.StateArchivedExcluded, 1))),
			want:     RepositoryFreshnessCurrent,
		},
		{
			name:     "confirmed archived exclusion is not_selected",
			snapshot: built(selectionFor(t, before, observation("sel-a", selection.StateArchivedExcluded, 2))),
			want:     RepositoryFreshnessNotSelected,
		},
		{
			name: "explicit selected beside a confirmed org rule exclusion keeps current",
			snapshot: built(selectionFor(t, before,
				observation("explicit@token:abc", selection.StateSelected, 5),
				observation("org@app:1:2", selection.StateRuleExcluded, 5))),
			want: RepositoryFreshnessCurrent,
		},
		{
			name:     "a generation observed after the exclusion keeps current",
			snapshot: built(selectionFor(t, verdictSince.Add(time.Microsecond), observation("sel-a", selection.StateRuleExcluded, 2))),
			want:     RepositoryFreshnessCurrent,
		},
		{
			name:     "a generation observed exactly at the exclusion start is not_selected",
			snapshot: built(selectionFor(t, verdictSince, observation("sel-a", selection.StateRuleExcluded, 2))),
			want:     RepositoryFreshnessNotSelected,
		},
		{
			name: "expired selected row does not mask a live exclusion",
			snapshot: built(selectionFor(t, before,
				expired(observation("sel-a", selection.StateSelected, 3)),
				observation("sel-b", selection.StateNotListed, 2))),
			want: RepositoryFreshnessNotSelected,
		},
		{
			name:     "unresolved repository stays unknown",
			snapshot: RepositoryFreshnessSnapshot{Resolved: false, Selection: confirmed},
			want:     RepositoryFreshnessUnknown,
		},
		{
			name: "non-git scope without a commit stays unknown",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := built(confirmed)
				s.ScopeKind, s.ObservedCommit = "aws_account", ""
				return s
			}(),
			want: RepositoryFreshnessUnknown,
		},
		{
			name: "not_selected outranks unobserved",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := built(confirmed)
				s.UnobservedPush = push
				return s
			}(),
			want: RepositoryFreshnessNotSelected,
		},
		{name: "not_selected outranks behind", snapshot: built(confirmed), expectedCommit: "def456", want: RepositoryFreshnessNotSelected},
		{
			name: "not_selected outranks building",
			snapshot: func() RepositoryFreshnessSnapshot {
				s := built(confirmed)
				s.SharedEnrichment.Pending = true
				return s
			}(),
			want: RepositoryFreshnessNotSelected,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ComputeRepositoryFreshnessVerdict(tt.snapshot, tt.expectedCommit); got != tt.want {
				t.Fatalf("ComputeRepositoryFreshnessVerdict() = %q, want %q (selection %+v)", got, tt.want, tt.snapshot.Selection)
			}
		})
	}
}
