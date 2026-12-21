// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	projectorsecurity "github.com/eshu-hq/eshu/go/internal/projector/security"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	reducersecurityalert "github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	reducerreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// The #12785 sweep safety matrix. Every case seeds a scope with gen-a
// scanning alerts, then applies a gen-b write whose coverage signal varies;
// only an explicit proven-complete, whole-generation, zero-quarantine signal
// may sweep gen-a rows the gen-b write no longer lists.

func TestScanningAlertSweepSafetyMatrixLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)

	complete := func() readmodel.ScanningAlertCoverage {
		return readmodel.ScanningAlertCoverage{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}
	}
	cases := []struct {
		name       string
		coverage   *readmodel.ScanningAlertCoverage
		wantKeys   []string
		wantSwept  int64
		wantCovRow string
	}{
		{"partial generation never sweeps", func() *readmodel.ScanningAlertCoverage {
			c := complete()
			c.State = readmodel.CoverageStateIncomplete
			return &c
		}(), []string{"repository:r_1/1", "repository:r_1/2"}, 0, "incomplete"},
		{"page capped generation never sweeps", func() *readmodel.ScanningAlertCoverage {
			c := complete()
			c.Truncated = true
			return &c
		}(), []string{"repository:r_1/1", "repository:r_1/2"}, 0, "complete"},
		{"unstamped legacy generation never sweeps", nil, []string{"repository:r_1/1", "repository:r_1/2"}, 0, ""},
		{"quarantined generation never sweeps", func() *readmodel.ScanningAlertCoverage {
			c := complete()
			c.QuarantineCount = 1
			return &c
		}(), []string{"repository:r_1/1", "repository:r_1/2"}, 0, "incomplete"},
		{"single partition write never sweeps", func() *readmodel.ScanningAlertCoverage {
			c := complete()
			c.WholeGeneration = false
			return &c
		}(), []string{"repository:r_1/1", "repository:r_1/2"}, 0, "complete"},
		{"proven complete whole generation sweeps", func() *readmodel.ScanningAlertCoverage {
			c := complete()
			return &c
		}(), []string{"repository:r_1/1"}, 1, "complete"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scopeID := "scope-sweep-" + string(rune('a'+i))
			seedSweepGenA(ctx, t, db, store, scopeID)
			write := readmodel.ScanningAlertWrite{
				ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-b"),
				Alerts: []readmodel.ScanningAlert{sweepAlert(fence(1, sweepT1), "repository:r_1", "1")},
			}
			if tc.coverage != nil {
				write.Coverage = []readmodel.ScanningAlertCoverage{*tc.coverage}
			}
			res, err := store.UpsertScanningAlerts(ctx, write)
			if err != nil {
				t.Fatalf("gen-b write: %v", err)
			}
			if got := sweepKeys(ctx, t, db, scopeID); !slices.Equal(got, tc.wantKeys) {
				t.Fatalf("keys = %v, want %v", got, tc.wantKeys)
			}
			if got := res.Tables[readmodel.TableSecurityScanningAlerts].Swept; got != tc.wantSwept {
				t.Fatalf("Swept = %d, want %d", got, tc.wantSwept)
			}
			if got := coverageState(ctx, t, db, scopeID); got != tc.wantCovRow {
				t.Fatalf("coverage_state = %q, want %q", got, tc.wantCovRow)
			}
		})
	}

	t.Run("query and posture coverage isolation live", func(t *testing.T) {
		verifyScanningAlertCoverageQueryAndPostureLive(ctx, t, db, store)
	})
}

// TestScanningAlertSweepEmptyCompleteGenerationLive proves the store-level
// sweep gate handles an empty-alerts write carrying an explicit proven-complete
// whole-generation verdict (#12785, #13065).
func TestScanningAlertSweepEmptyCompleteGenerationLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	scopeID := "scope-sweep-empty"
	seedSweepGenA(ctx, t, db, store, scopeID)

	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-b"),
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}},
	})
	if err != nil {
		t.Fatalf("empty-complete write: %v", err)
	}
	if got := res.Tables[readmodel.TableSecurityScanningAlerts].Swept; got != 2 {
		t.Fatalf("Swept = %d, want 2 (both superseded rows)", got)
	}
	if got := sweepKeys(ctx, t, db, scopeID); len(got) != 0 {
		t.Fatalf("keys = %v, want none", got)
	}
}

func TestScanningAlertSweepLateRetryFencingLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	scopeID := "scope-sweep-fence"
	seedSweepGenA(ctx, t, db, store, scopeID)

	// gen-b is active and proven complete: stale key 2 is swept.
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-b"),
		Alerts: []readmodel.ScanningAlert{sweepAlert(fence(1, sweepT1), "repository:r_1", "1")},
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}},
	}); err != nil {
		t.Fatalf("gen-b write: %v", err)
	}

	// A late gen-a retry arrives while gen-b is the active generation. The
	// whole write, sweep included, must be superseded (#12769).
	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-a"),
		Alerts: []readmodel.ScanningAlert{sweepAlert(fence(9, sweepT0), "repository:r_1", "2")},
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(9, sweepT0), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}},
	})
	if err != nil {
		t.Fatalf("late gen-a retry: %v", err)
	}
	if !res.Superseded {
		t.Fatalf("late gen-a retry Superseded = false, want true")
	}
	if got := sweepKeys(ctx, t, db, scopeID); len(got) != 1 || got[0] != "repository:r_1/1" {
		t.Fatalf("keys after late retry = %v, want only the gen-b row", got)
	}

	// A gen-c sweep whose fence is older than the stored gen-b row (a stale
	// lease's observed_at) never deletes the newer row.
	seedScope(ctx, t, db, scopeID, sweepGen(scopeID, "gen-c"), sweepGen(scopeID, "gen-c"), sweepT2)
	res, err = store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-c"),
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT0), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}},
	})
	if err != nil {
		t.Fatalf("stale-fence gen-c sweep: %v", err)
	}
	if got := res.Tables[readmodel.TableSecurityScanningAlerts].Swept; got != 0 {
		t.Fatalf("stale-fence Swept = %d, want 0", got)
	}
	if got := sweepKeys(ctx, t, db, scopeID); len(got) != 1 {
		t.Fatalf("keys after stale-fence sweep = %v, want the gen-b row retained", got)
	}
}

// TestScanningAlertSweepKeepsListedStaleSkippedRowLive proves the sweep
// deletes only rows absent from the complete write: a listed alert whose
// own fence loses to the stored row (stale-skipped) keeps that stored row,
// even when another alert's later fence sets the coverage fence that would
// outrank it.
func TestScanningAlertSweepKeepsListedStaleSkippedRowLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	scopeID := "scope-sweep-listed"
	seedScope(ctx, t, db, scopeID, sweepGen(scopeID, "gen-a"), sweepGen(scopeID, "gen-a"), sweepT0)
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-a"),
		Alerts: []readmodel.ScanningAlert{
			sweepAlert(fence(1, sweepT1), "repository:r_1", "keep"),
			sweepAlert(fence(1, sweepT0), "repository:r_1", "drop"),
		},
	}); err != nil {
		t.Fatalf("gen-a write: %v", err)
	}
	seedScope(ctx, t, db, scopeID, sweepGen(scopeID, "gen-b"), sweepGen(scopeID, "gen-b"), sweepT2)
	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-b"),
		Alerts: []readmodel.ScanningAlert{
			// Older than the stored "keep" row: stale-skipped, but listed.
			sweepAlert(fence(1, sweepT0), "repository:r_1", "keep"),
			sweepAlert(fence(1, sweepT2), "repository:r_1", "fresh"),
		},
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT2), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}},
	})
	if err != nil {
		t.Fatalf("gen-b write: %v", err)
	}
	if got := res.Tables[readmodel.TableSecurityScanningAlerts].Swept; got != 1 {
		t.Fatalf("Swept = %d, want 1 (only the unlisted row)", got)
	}
	want := []string{"repository:r_1/fresh", "repository:r_1/keep"}
	if got := sweepKeys(ctx, t, db, scopeID); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("keys = %v, want %v", got, want)
	}
}

func TestScanningAlertSweepLegacyRekeyLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	scopeID := "scope-sweep-legacy"
	seedScope(ctx, t, db, scopeID, sweepGen(scopeID, "gen-a"), sweepGen(scopeID, "gen-a"), sweepT0)
	// gen-a rows: a resolvable legacy row under its raw provider id, an
	// unresolvable legacy row, and a canonical stale row.
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-a"),
		Alerts: []readmodel.ScanningAlert{
			sweepAlert(fence(1, sweepT0), "github.com/org/api", "L1"),
			sweepAlert(fence(1, sweepT0), "github.com/org/gone", "U1"),
			sweepAlert(fence(1, sweepT0), "repository:r_1", "9"),
		},
	}); err != nil {
		t.Fatalf("gen-a legacy write: %v", err)
	}
	seedScope(ctx, t, db, scopeID, sweepGen(scopeID, "gen-b"), sweepGen(scopeID, "gen-b"), sweepT1)

	rekeyed := sweepAlert(fence(1, sweepT1), "repository:r_1", "L1")
	rekeyed.SupersededRepositoryID = "github.com/org/api"
	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-b"),
		Alerts: []readmodel.ScanningAlert{rekeyed},
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}},
	})
	if err != nil {
		t.Fatalf("gen-b rekey write: %v", err)
	}
	table := res.Tables[readmodel.TableSecurityScanningAlerts]
	if table.Pruned < 1 {
		t.Fatalf("Pruned = %d, want the resolvable legacy alias pruned (#12784)", table.Pruned)
	}
	if table.Swept != 1 {
		t.Fatalf("Swept = %d, want 1 (only the canonical stale row)", table.Swept)
	}
	if table.LegacyRetained != 1 {
		t.Fatalf("LegacyRetained = %d, want 1 (unresolvable legacy row counted, not deleted)", table.LegacyRetained)
	}
	want := []string{"github.com/org/gone/U1", "repository:r_1/L1"}
	if got := sweepKeys(ctx, t, db, scopeID); len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("keys = %v, want %v", got, want)
	}
}

// TestScanningAlertProjectorStampedSecretAndCodeEndToEndLive proves under
// factschema/v0.1.0-rc.28 (#12785) that stamped code+secret alerts decode,
// complete sweeps stale rows, incomplete retains them, and raw-secret canaries
// still quarantine and block sweeping.
func TestScanningAlertProjectorStampedSecretAndCodeEndToEndLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	projector := reducerreadmodel.NewProjector(store, nil)
	const scopeID = "scope-e2e-rc28"
	g1, g2, g3 := sweepGen(scopeID, "gen-1"), sweepGen(scopeID, "gen-2"), sweepGen(scopeID, "gen-3")
	seedScope(ctx, t, db, scopeID, g1, g1, sweepT0)
	if res, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g1, WholeGeneration: true, Envelopes: []facts.Envelope{
			stampedCodeAlertFact(scopeID, g1, "C1", "complete", false, sweepT0), stampedCodeAlertFact(scopeID, g1, "C2", "complete", false, sweepT0),
			stampedSecretAlertFact(scopeID, g1, "S1", "complete", false, sweepT0, nil), stampedSecretAlertFact(scopeID, g1, "S2", "complete", false, sweepT0, nil),
		},
	}); err != nil || len(res.Quarantined) != 0 {
		t.Fatalf("gen-1 project: err=%v quarantined=%+v", err, res.Quarantined)
	}
	seedScope(ctx, t, db, scopeID, g2, g2, sweepT1)
	if res, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g2, WholeGeneration: true, Envelopes: []facts.Envelope{
			stampedCodeAlertFact(scopeID, g2, "C1", "incomplete", true, sweepT1, "code_scanning_page_limit_reached"),
			stampedSecretAlertFact(scopeID, g2, "S1", "complete", false, sweepT1, nil),
		},
	}); err != nil || len(res.Quarantined) != 0 || res.Tables[readmodel.TableSecurityScanningAlerts].Swept != 1 {
		t.Fatalf("gen-2 project: err=%v quarantined=%+v tables=%+v", err, res.Quarantined, res.Tables)
	}
	if got, want := sweepKeys(ctx, t, db, scopeID), []string{"repository:r_1/C1", "repository:r_1/C2", "repository:r_1/S1"}; !slices.Equal(got, want) {
		t.Fatalf("gen-2 keys = %v, want %v", got, want)
	}
	seedScope(ctx, t, db, scopeID, g3, g3, sweepT2)
	res, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g3, WholeGeneration: true, Envelopes: []facts.Envelope{
			stampedCodeAlertFact(scopeID, g3, "C1", "complete", false, sweepT2),
			stampedSecretAlertFact(scopeID, g3, "S-BAD", "complete", false, sweepT2, map[string]any{"secret": "must-quarantine"}),
		},
	})
	if err != nil || len(res.Quarantined) != 1 || res.Tables[readmodel.TableSecurityScanningAlerts].Swept != 0 {
		t.Fatalf("gen-3 project: err=%v quarantined=%+v tables=%+v", err, res.Quarantined, res.Tables)
	}
	if got, want := sweepKeys(ctx, t, db, scopeID), []string{"repository:r_1/C1", "repository:r_1/C2", "repository:r_1/S1"}; !slices.Equal(got, want) {
		t.Fatalf("gen-3 keys = %v, want %v (quarantine must block sweep)", got, want)
	}
}

// TestScanningAlertExplicitCoverageZeroAlertSweepEndToEndLive proves #13065 on
// live PostgreSQL 18.7: literal zero-alert sweep via security_alert.scanning_coverage
// (projector -> handler -> readmodel -> Postgres store), idempotent replay,
// mixed-surface empty-kind sweep, and unavailable/partial/quarantined fail-closed
// retention.
func TestScanningAlertExplicitCoverageZeroAlertSweepEndToEndLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	projector := reducerreadmodel.NewProjector(store, nil)
	const scopeID = "scope-e2e-13065"
	t3, t4, t5 := sweepT2.Add(time.Hour), sweepT2.Add(2*time.Hour), sweepT2.Add(3*time.Hour)
	g1, g2 := sweepGen(scopeID, "gen-1"), sweepGen(scopeID, "gen-2")
	g3, g4 := sweepGen(scopeID, "gen-3"), sweepGen(scopeID, "gen-4")
	g5, g6 := sweepGen(scopeID, "gen-5"), sweepGen(scopeID, "gen-6")

	// 1. Seed gen-1 with code + secret scanning alerts.
	seedScope(ctx, t, db, scopeID, g1, g1, sweepT0)
	if res, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g1, WholeGeneration: true, Envelopes: []facts.Envelope{
			stampedCodeAlertFact(scopeID, g1, "C1", "complete", false, sweepT0),
			stampedCodeAlertFact(scopeID, g1, "C2", "complete", false, sweepT0),
			stampedSecretAlertFact(scopeID, g1, "S1", "complete", false, sweepT0, nil),
			stampedSecretAlertFact(scopeID, g1, "S2", "complete", false, sweepT0, nil),
		},
	}); err != nil || len(res.Quarantined) != 0 {
		t.Fatalf("gen-1 project: err=%v quarantined=%+v", err, res.Quarantined)
	}

	// 2. Commit gen-2 with ONLY complete security_alert.scanning_coverage facts,
	// prove projector intent emission and end-to-end handler sweep with 0 catalog loads.
	seedScope(ctx, t, db, scopeID, g2, g2, sweepT1)
	gen2Facts := []facts.Envelope{
		scanningCoverageFact(scopeID, g2, "code_scanning", "github_code_scanning", "complete", false, sweepT1, nil),
		scanningCoverageFact(scopeID, g2, "secret_scanning", "github_secret_scanning", "complete", false, sweepT1, nil),
	}
	intents := projectorsecurity.BuildSecurityAlertReconciliationReducerIntents(
		scope.IngestionScope{ScopeID: scopeID, CollectorKind: scope.CollectorSecurityAlert},
		scope.ScopeGeneration{ScopeID: scopeID, GenerationID: g2},
		projectorintent.NewFactLookup(gen2Facts),
	)
	if len(intents) != 1 || intents[0].Domain != reducercontract.DomainSecurityAlertReconciliation {
		t.Fatalf("gen-2 projector intents = %+v, want 1 security_alert_reconciliation intent", intents)
	}
	loader := &coverageSweepFactLoader{envelopes: gen2Facts}
	handler := reducersecurityalert.SecurityAlertReconciliationHandler{
		FactLoader: loader,
		Writer:     noopReconciliationWriter{},
		ExtractManifestConsumptions: func([]reducersecurityalert.ProviderSecurityAlert, []facts.Envelope) []reducersecurityalert.SecurityAlertConsumption {
			return nil
		},
		ScanningAlertProjector: projector,
	}
	if _, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID: "intent-g2", ScopeID: scopeID, GenerationID: g2,
		Domain: reducercontract.DomainSecurityAlertReconciliation, AttemptCount: 1,
	}); err != nil {
		t.Fatalf("gen-2 handle: %v", err)
	}
	if loader.catalogCalls != 0 {
		t.Fatalf("gen-2 catalogCalls = %d, want 0", loader.catalogCalls)
	}
	if got := sweepKeys(ctx, t, db, scopeID); len(got) != 0 {
		t.Fatalf("gen-2 keys = %v, want all prior rows swept", got)
	}
	if n := countRows(ctx, t, db,
		`SELECT count(*) FROM security_scanning_alert_coverage_current WHERE scope_id = $1 AND generation_id = $2 AND coverage_state = 'complete'`,
		scopeID, g2); n != 2 {
		t.Fatalf("gen-2 complete coverage rows = %d, want 2", n)
	}

	// 3. Idempotent replay of gen-2 keeps durable state byte-identical.
	alertsBefore := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, scopeID)
	covBefore := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlertCoverage, scopeID)
	if res, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g2, WholeGeneration: true, Envelopes: gen2Facts,
	}); err != nil || res.Tables[readmodel.TableSecurityScanningAlerts].Swept != 0 {
		t.Fatalf("gen-2 replay: err=%v tables=%+v", err, res.Tables)
	}
	if !slices.Equal(alertsBefore, tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, scopeID)) ||
		!slices.Equal(covBefore, tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlertCoverage, scopeID)) {
		t.Fatal("gen-2 replay mutated durable snapshots")
	}

	// 4. Mixed-surface empty-kind sweep: seed gen-3 with code+secret alerts,
	// then gen-4 has code C1 + zero-alert complete secret_scanning coverage.
	seedScope(ctx, t, db, scopeID, g3, g3, sweepT2)
	if _, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g3, WholeGeneration: true, Envelopes: []facts.Envelope{
			stampedCodeAlertFact(scopeID, g3, "C1", "complete", false, sweepT2),
			stampedCodeAlertFact(scopeID, g3, "C2", "complete", false, sweepT2),
			stampedSecretAlertFact(scopeID, g3, "S1", "complete", false, sweepT2, nil),
		},
	}); err != nil {
		t.Fatalf("gen-3 project: %v", err)
	}
	seedScope(ctx, t, db, scopeID, g4, g4, t3)
	res4, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g4, WholeGeneration: true, Envelopes: []facts.Envelope{
			stampedCodeAlertFact(scopeID, g4, "C1", "complete", false, t3),
			scanningCoverageFact(scopeID, g4, "secret_scanning", "github_secret_scanning", "complete", false, t3, nil),
		},
	})
	if err != nil || res4.Tables[readmodel.TableSecurityScanningAlerts].Swept != 2 {
		t.Fatalf("gen-4 mixed sweep: err=%v tables=%+v, want Swept=2 (C2 + S1)", err, res4.Tables)
	}
	if got, want := sweepKeys(ctx, t, db, scopeID), []string{"repository:r_1/C1"}; !slices.Equal(got, want) {
		t.Fatalf("gen-4 keys = %v, want %v", got, want)
	}

	// 5. Unavailable/partial explicit coverage fails closed (retains C1).
	seedScope(ctx, t, db, scopeID, g5, g5, t4)
	res5, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g5, WholeGeneration: true, Envelopes: []facts.Envelope{
			scanningCoverageFact(scopeID, g5, "code_scanning", "github_code_scanning", "incomplete", false, t4, map[string]any{
				"source_freshness":              "partial",
				"collection_incomplete_reasons": []string{"code_scanning_unavailable"},
			}),
		},
	})
	if err != nil || res5.Tables[readmodel.TableSecurityScanningAlerts].Swept != 0 {
		t.Fatalf("gen-5 unavailable: err=%v tables=%+v, want Swept=0", err, res5.Tables)
	}
	if got, want := sweepKeys(ctx, t, db, scopeID), []string{"repository:r_1/C1"}; !slices.Equal(got, want) {
		t.Fatalf("gen-5 keys = %v, want %v retained", got, want)
	}

	// 6. Quarantined explicit coverage blocks sweep even alongside complete coverage.
	seedScope(ctx, t, db, scopeID, g6, g6, t5)
	res6, err := projector.ProjectScanningAlerts(ctx, reducerreadmodel.ScanningAlertsRequest{
		ScopeID: scopeID, GenerationID: g6, WholeGeneration: true, Envelopes: []facts.Envelope{
			scanningCoverageFact(scopeID, g6, "code_scanning", "github_code_scanning", "complete", false, t5, nil),
			scanningCoverageFact(scopeID, g6, "secret_scanning", "github_secret_scanning", "complete", false, t5, map[string]any{
				"undeclared_secret": "must-quarantine",
			}),
		},
	})
	if err != nil || len(res6.Quarantined) != 1 || res6.Tables[readmodel.TableSecurityScanningAlerts].Swept != 0 {
		t.Fatalf("gen-6 quarantined: err=%v quarantined=%+v tables=%+v, want 1 quarantined and Swept=0", err, res6.Quarantined, res6.Tables)
	}
	if got, want := sweepKeys(ctx, t, db, scopeID), []string{"repository:r_1/C1"}; !slices.Equal(got, want) {
		t.Fatalf("gen-6 keys = %v, want %v retained", got, want)
	}
}
