// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	reducerreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// The #12785 sweep safety matrix. Every case seeds a scope with gen-a
// scanning alerts, then applies a gen-b write whose coverage signal varies;
// only an explicit proven-complete, whole-generation, zero-quarantine signal
// may sweep gen-a rows the gen-b write no longer lists.

var (
	sweepT0 = time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	sweepT1 = sweepT0.Add(time.Hour)
	sweepT2 = sweepT1.Add(time.Hour)
)

func sweepAlert(f readmodel.Fence, repoID, key string) readmodel.ScanningAlert {
	return readmodel.ScanningAlert{
		Fence: f, AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
		RepositoryID: repoID, AlertKey: key, State: "open", Severity: "high", RuleID: "js/sql-injection",
	}
}

func sweepKeys(ctx context.Context, t *testing.T, db *sql.DB, scopeID string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx,
		`SELECT repository_id || '/' || alert_key FROM security_scanning_alerts_current WHERE scope_id = $1`, scopeID)
	if err != nil {
		t.Fatalf("list alert keys: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatalf("scan alert key: %v", err)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate alert keys: %v", err)
	}
	sort.Strings(out)
	return out
}

func coverageState(ctx context.Context, t *testing.T, db *sql.DB, scopeID string) string {
	t.Helper()
	var state string
	err := db.QueryRowContext(ctx,
		`SELECT coverage_state FROM security_scanning_alert_coverage_current WHERE scope_id = $1 AND alert_kind = 'code_scanning' AND provider = 'github'`, scopeID).Scan(&state)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		t.Fatalf("read coverage state: %v", err)
	}
	return state
}

// sweepGen names a per-scope generation: the active-generation unique
// index allows one scope per generation id across the shared proof DB.
func sweepGen(scopeID, suffix string) string { return scopeID + "-" + suffix }

// seedSweepGenA writes two canonical gen-a alerts for the scope.
func seedSweepGenA(ctx context.Context, t *testing.T, db *sql.DB, store *readmodel.Store, scopeID string) {
	t.Helper()
	seedScope(ctx, t, db, scopeID, sweepGen(scopeID, "gen-a"), sweepGen(scopeID, "gen-a"), sweepT0)
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: scopeID, GenerationID: sweepGen(scopeID, "gen-a"),
		Alerts: []readmodel.ScanningAlert{
			sweepAlert(fence(1, sweepT0), "repository:r_1", "1"),
			sweepAlert(fence(1, sweepT0), "repository:r_1", "2"),
		},
	}); err != nil {
		t.Fatalf("gen-a write: %v", err)
	}
	seedScope(ctx, t, db, scopeID, sweepGen(scopeID, "gen-b"), sweepGen(scopeID, "gen-b"), sweepT1)
}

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

// verifyScanningAlertCoverageQueryAndPostureLive proves live Postgres execution
// of PostgresStore.ListIncompleteScanningAlertCoverage and PostureEnricher.ForService
// against populated security_scanning_alert_coverage_current rows (#12785):
// complete vs incomplete vs truncated-marked-complete, multi-scope isolation,
// and shared-scope cross-tenant rejection.
func verifyScanningAlertCoverageQueryAndPostureLive(ctx context.Context, t *testing.T, db *sql.DB, store *readmodel.Store) {
	t.Helper()
	// Seed three scopes:
	// - scope-cov-inc: incomplete code_scanning covering both repository:r_a and repository:r_b
	// - scope-cov-trunc: complete-but-truncated secret_scanning covering repository:r_a
	// - scope-cov-clean: complete code_scanning covering repository:r_clean
	seedScope(ctx, t, db, "scope-cov-inc", "scope-cov-inc-g1", "scope-cov-inc-g1", sweepT1)
	seedScope(ctx, t, db, "scope-cov-trunc", "scope-cov-trunc-g1", "scope-cov-trunc-g1", sweepT1)
	seedScope(ctx, t, db, "scope-cov-clean", "scope-cov-clean-g1", "scope-cov-clean-g1", sweepT1)

	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-cov-inc", GenerationID: "scope-cov-inc-g1",
		Alerts: []readmodel.ScanningAlert{
			sweepAlert(fence(1, sweepT1), "repository:r_a", "c1"),
			sweepAlert(fence(1, sweepT1), "repository:r_b", "c2"),
		},
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateIncomplete, Truncated: true, IncompleteReasons: []string{"page_cap"}, WholeGeneration: true,
		}},
	}); err != nil {
		t.Fatalf("seed scope-cov-inc: %v", err)
	}
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-cov-trunc", GenerationID: "scope-cov-trunc-g1",
		Alerts: []readmodel.ScanningAlert{{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindSecretScanning, Provider: "github",
			RepositoryID: "repository:r_a", AlertKey: "s1", State: "open", SecretType: "example_token",
		}},
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindSecretScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, Truncated: true, WholeGeneration: true,
		}},
	}); err != nil {
		t.Fatalf("seed scope-cov-trunc: %v", err)
	}
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-cov-clean", GenerationID: "scope-cov-clean-g1",
		Alerts: []readmodel.ScanningAlert{sweepAlert(fence(1, sweepT1), "repository:r_clean", "ok1")},
		Coverage: []readmodel.ScanningAlertCoverage{{
			Fence: fence(1, sweepT1), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github",
			State: readmodel.CoverageStateComplete, WholeGeneration: true,
		}},
	}); err != nil {
		t.Fatalf("seed scope-cov-clean: %v", err)
	}

	readStore := supplyreadmodel.NewPostgresStoreWithReadStore(liveSQLReadStore{db: db})
	// 1. Authorized caller on repository:r_a sees scope-cov-inc (incomplete) and scope-cov-trunc (truncated-complete), never scope-cov-clean.
	codeRows, err := readStore.ListIncompleteScanningAlertCoverage(ctx, supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning, RepositoryID: "repository:r_a"},
		Grant: supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
	})
	if err != nil || len(codeRows) != 1 || codeRows[0].ScopeID != "scope-cov-inc" {
		t.Fatalf("ListIncompleteScanningAlertCoverage(r_a code) = %+v err=%v, want [scope-cov-inc]", codeRows, err)
	}
	secretRows, err := readStore.ListIncompleteScanningAlertCoverage(ctx, supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindSecretScanning, RepositoryID: "repository:r_a"},
		Grant: supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
	})
	if err != nil || len(secretRows) != 1 || secretRows[0].ScopeID != "scope-cov-trunc" || !secretRows[0].Truncated {
		t.Fatalf("ListIncompleteScanningAlertCoverage(r_a secret truncated) = %+v err=%v, want [scope-cov-trunc]", secretRows, err)
	}
	// 2. Shared-scope cross-tenant rejection: tenant A querying repository:r_b must get 0 rows even though scope-cov-inc holds both repos.
	denied, err := readStore.ListIncompleteScanningAlertCoverage(ctx, supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning, RepositoryID: "repository:r_b"},
		Grant: supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
	})
	if err != nil || len(denied) != 0 {
		t.Fatalf("cross-tenant shared-scope repo filter leaked coverage: %+v err=%v", denied, err)
	}
	// 3. Multi-scope isolation: caller allowed on scope-cov-inc querying repository:r_clean must NOT see scope-cov-inc.
	noLeak, err := readStore.ListIncompleteScanningAlertCoverage(ctx, supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning, RepositoryID: "repository:r_clean"},
		Grant: supplyreadmodel.Grant{AllowedScopeIDs: []string{"scope-cov-inc", "scope-cov-clean"}},
	})
	if err != nil || len(noLeak) != 0 {
		t.Fatalf("unrelated allowed scope leaked into r_clean coverage: %+v err=%v", noLeak, err)
	}
	// 4. PostureEnricher.ForService sets CoverageIncomplete on r_a, keeps r_clean false despite AllowedScopeIDs containing scope-cov-inc, and denies cross-tenant r_b.
	mustExecLive(ctx, t, db, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, $3)
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = EXCLUDED.completed_at`,
		storagepostgres.SupplyChainImpactSupportsBackfillMarker,
		storagepostgres.SupplyChainImpactSupportsContractVersion,
		sweepT1)
	enricher := supplyreadmodel.NewPostureEnricher(liveSQLReadStore{db: db})
	secA, err := enricher.ForService(ctx, "repository:r_a", "", supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}})
	if err != nil || !secA.CodeScanning.CoverageIncomplete || !secA.SecretScanning.CoverageIncomplete || secA.Status != "present" {
		t.Fatalf("ForService(r_a) = %+v err=%v, want both CoverageIncomplete=true and Status=present", secA, err)
	}
	secClean, err := enricher.ForService(ctx, "repository:r_clean", "", supplyreadmodel.Grant{AllowedScopeIDs: []string{"scope-cov-inc", "scope-cov-clean"}})
	if err != nil || secClean.CodeScanning.CoverageIncomplete || secClean.SecretScanning.CoverageIncomplete {
		t.Fatalf("ForService(r_clean with scope-cov-inc in grant) leaked CoverageIncomplete: %+v err=%v", secClean, err)
	}
	secDenied, err := enricher.ForService(ctx, "repository:r_b", "", supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}})
	if err != nil || secDenied.CodeScanning.CoverageIncomplete || secDenied.HasData() {
		t.Fatalf("ForService(r_b with tenant A grant) leaked posture: %+v err=%v", secDenied, err)
	}
}

// TestScanningAlertSweepEmptyCompleteGenerationLive proves the store-level
// sweep gate handles an empty-alerts write carrying an explicit proven-complete
// whole-generation verdict (for example, a tombstone-only generation or a
// future explicit coverage-summary write). The production reconciliation
// handler currently fails closed on zero scanning-alert envelopes without
// calling UpsertScanningAlerts until an explicit collector coverage-summary
// fact lands (#12785, eshu-collector-security-alerts#38).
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
