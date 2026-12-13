// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

// The #12769 generation-aware fence proofs. fact_records.fencing_token is
// the per-work-item lease token: it restarts at 1 for every new generation
// and climbs only when that generation's own work item retries. So an older
// generation that retried once (token 2) must never freeze a newer
// generation that succeeded on its first lease (token 1).

var (
	genFenceT  = time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC)
	genFenceT1 = genFenceT.Add(time.Hour)
)

func scanningAlert(f readmodel.Fence, state string) readmodel.ScanningAlert {
	return readmodel.ScanningAlert{
		Fence: f, AlertKind: readmodel.AlertKindCodeScanning, Provider: "github", RepositoryID: "repository:r_1",
		AlertKey: "101", State: state, Severity: "high", RuleID: "js/sql-injection",
	}
}

var scanningAlertKey = readmodel.ScanningAlertKey{
	AlertKind: readmodel.AlertKindCodeScanning, Provider: "github", RepositoryID: "repository:r_1", AlertKey: "101",
}

func alertState(ctx context.Context, t *testing.T, db *sql.DB, scopeID string) string {
	t.Helper()
	var state string
	if err := db.QueryRowContext(ctx,
		`SELECT state FROM security_scanning_alerts_current WHERE scope_id = $1 AND alert_key = '101'`, scopeID).Scan(&state); err != nil {
		t.Fatalf("read alert state: %v", err)
	}
	return state
}

// TestScanningAlertsNewerGenerationBeatsOlderRetriedTokenLive is the
// ops-qa freeze: gen-a retried once (token 2), gen-b succeeded on its first
// lease (token 1) an hour later. gen-b must win the upsert and the tombstone.
func TestScanningAlertsNewerGenerationBeatsOlderRetriedTokenLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	seedScope(ctx, t, db, "scope-gen-alerts", "gen-a", "gen-a", genFenceT)
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts", GenerationID: "gen-a",
		Alerts: []readmodel.ScanningAlert{scanningAlert(fence(2, genFenceT), "open")},
	}); err != nil {
		t.Fatalf("gen-a write: %v", err)
	}

	seedScope(ctx, t, db, "scope-gen-alerts", "gen-b", "gen-b", genFenceT1)
	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts", GenerationID: "gen-b",
		Alerts: []readmodel.ScanningAlert{scanningAlert(fence(1, genFenceT1), "dismissed")},
	})
	if err != nil {
		t.Fatalf("gen-b write: %v", err)
	}
	table := res.Tables[readmodel.TableSecurityScanningAlerts]
	if table.Upserted != 1 || table.StaleSkipped != 0 {
		t.Fatalf("gen-b token 1 after gen-a token 2: upserted=%d stale_skipped=%d, want 1 and 0", table.Upserted, table.StaleSkipped)
	}
	if got := alertState(ctx, t, db, "scope-gen-alerts"); got != "dismissed" {
		t.Fatalf("alert state = %q, want the gen-b value", got)
	}

	// Replay of gen-b converges with nothing stale.
	before := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, "scope-gen-alerts")
	res, err = store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts", GenerationID: "gen-b",
		Alerts: []readmodel.ScanningAlert{scanningAlert(fence(1, genFenceT1), "dismissed")},
	})
	if err != nil {
		t.Fatalf("gen-b replay: %v", err)
	}
	if got := res.Tables[readmodel.TableSecurityScanningAlerts].StaleSkipped; got != 0 {
		t.Fatalf("gen-b replay stale_skipped = %d, want 0", got)
	}
	if after := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, "scope-gen-alerts"); len(after) != 1 || after[0] != before[0] {
		t.Fatalf("gen-b replay changed durable state:\nbefore=%v\nafter=%v", before, after)
	}

	// A gen-d tombstone on its first lease removes the row a retried gen-c
	// wrote.
	t2 := genFenceT1.Add(time.Hour)
	seedScope(ctx, t, db, "scope-gen-alerts", "gen-c", "gen-c", t2)
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts", GenerationID: "gen-c",
		Alerts: []readmodel.ScanningAlert{scanningAlert(fence(3, t2), "open")},
	}); err != nil {
		t.Fatalf("gen-c write: %v", err)
	}
	t3 := t2.Add(time.Hour)
	seedScope(ctx, t, db, "scope-gen-alerts", "gen-d", "gen-d", t3)
	res, err = store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts", GenerationID: "gen-d",
		Deletions: []readmodel.ScanningAlertDeletion{{Fence: fence(1, t3), ScanningAlertKey: scanningAlertKey}},
	})
	if err != nil {
		t.Fatalf("gen-d tombstone: %v", err)
	}
	if got := res.Tables[readmodel.TableSecurityScanningAlerts].Deleted; got != 1 {
		t.Fatalf("gen-d token 1 tombstone after gen-c token 3: deleted = %d, want 1", got)
	}
}

// TestScanningAlertsOlderGenerationRetryNeverRegressesLive proves the reverse:
// with no active generation recorded (so the scope gate cannot decide), a
// late retry of gen-a (token 2, an hour older) is rejected by the fence
// alone, for both the upsert and the tombstone.
func TestScanningAlertsOlderGenerationRetryNeverRegressesLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	seedScope(ctx, t, db, "scope-gen-alerts-rev", "gen-b", "", genFenceT1)
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts-rev", GenerationID: "gen-b",
		Alerts: []readmodel.ScanningAlert{scanningAlert(fence(1, genFenceT1), "dismissed")},
	}); err != nil {
		t.Fatalf("gen-b write: %v", err)
	}
	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts-rev", GenerationID: "gen-a",
		Alerts:    []readmodel.ScanningAlert{scanningAlert(fence(2, genFenceT), "open")},
		Deletions: []readmodel.ScanningAlertDeletion{{Fence: fence(2, genFenceT), ScanningAlertKey: scanningAlertKey}},
	})
	if err != nil {
		t.Fatalf("gen-a late retry: %v", err)
	}
	table := res.Tables[readmodel.TableSecurityScanningAlerts]
	if res.Superseded || table.StaleSkipped != 1 || table.Upserted != 0 || table.Deleted != 0 {
		t.Fatalf("gen-a late retry: %+v superseded=%v, want stale_skipped=1, upserted=0, deleted=0", table, res.Superseded)
	}
	if got := alertState(ctx, t, db, "scope-gen-alerts-rev"); got != "dismissed" {
		t.Fatalf("alert state = %q, want the gen-b value kept", got)
	}
}

// TestScanningAlertsSameGenerationLeaseOrderLive proves a generation's own
// retry outranks its stale first lease even when the stale lease observed a
// later clock reading.
func TestScanningAlertsSameGenerationLeaseOrderLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	seedScope(ctx, t, db, "scope-gen-alerts-lease", "gen-a", "gen-a", genFenceT)
	if _, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts-lease", GenerationID: "gen-a",
		Alerts: []readmodel.ScanningAlert{scanningAlert(fence(2, genFenceT), "dismissed")},
	}); err != nil {
		t.Fatalf("lease 2 write: %v", err)
	}
	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-gen-alerts-lease", GenerationID: "gen-a",
		Alerts:    []readmodel.ScanningAlert{scanningAlert(fence(1, genFenceT.Add(5*time.Second)), "open")},
		Deletions: []readmodel.ScanningAlertDeletion{{Fence: fence(1, genFenceT.Add(5*time.Second)), ScanningAlertKey: scanningAlertKey}},
	})
	if err != nil {
		t.Fatalf("stale lease 1 write: %v", err)
	}
	table := res.Tables[readmodel.TableSecurityScanningAlerts]
	if table.StaleSkipped != 1 || table.Deleted != 0 {
		t.Fatalf("stale lease 1: %+v, want stale_skipped=1 deleted=0", table)
	}
	if got := alertState(ctx, t, db, "scope-gen-alerts-lease"); got != "dismissed" {
		t.Fatalf("alert state = %q, want the lease 2 value kept", got)
	}
}

// TestSBOMComponentsNewerGenerationBeatsOlderRetriedTokenLive covers the
// SBOM upsert, tombstone, and document prune across generations.
func TestSBOMComponentsNewerGenerationBeatsOlderRetriedTokenLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	seedScope(ctx, t, db, "scope-gen-sbom", "gen-a", "gen-a", genFenceT)
	if _, err := store.ReplaceSBOMComponents(ctx, readmodel.SBOMComponentWrite{
		ScopeID: "scope-gen-sbom", GenerationID: "gen-a",
		Components: []readmodel.SBOMComponent{
			sbomComponent("doc-a", "c1", "pkg:npm/lib-c1@1.0.0", fence(2, genFenceT)),
			sbomComponent("doc-a", "c2", "pkg:npm/lib-c2@1.0.0", fence(2, genFenceT)),
			sbomComponent("doc-b", "c3", "pkg:npm/lib-c3@1.0.0", fence(2, genFenceT)),
		},
		Documents: []readmodel.SBOMDocumentReplace{{Fence: fence(2, genFenceT), DocumentID: "doc-a"}},
	}); err != nil {
		t.Fatalf("gen-a write: %v", err)
	}

	seedScope(ctx, t, db, "scope-gen-sbom", "gen-b", "gen-b", genFenceT1)
	res, err := store.ReplaceSBOMComponents(ctx, readmodel.SBOMComponentWrite{
		ScopeID: "scope-gen-sbom", GenerationID: "gen-b",
		Components: []readmodel.SBOMComponent{sbomComponent("doc-a", "c1", "pkg:npm/lib-c1@2.0.0", fence(1, genFenceT1))},
		Deletions:  []readmodel.SBOMComponentDeletion{{Fence: fence(1, genFenceT1), DocumentID: "doc-b", ComponentKey: "c3"}},
		Documents:  []readmodel.SBOMDocumentReplace{{Fence: fence(1, genFenceT1), DocumentID: "doc-a"}},
	})
	if err != nil {
		t.Fatalf("gen-b write: %v", err)
	}
	table := res.Tables[readmodel.TableSBOMComponents]
	if table.Upserted != 1 || table.StaleSkipped != 0 || table.Deleted != 1 || table.Pruned != 1 {
		t.Fatalf("gen-b token 1 after gen-a token 2: %+v, want upserted=1 stale_skipped=0 deleted=1 pruned=1", table)
	}
	if n := countRows(ctx, t, db, `SELECT count(*) FROM sbom_components_current WHERE scope_id = 'scope-gen-sbom'`); n != 1 {
		t.Fatalf("rows = %d, want only gen-b's doc-a/c1", n)
	}

	// Reverse: with no active generation recorded, a late gen-a retry is
	// rejected by the fence alone and deletes or prunes nothing gen-b wrote.
	seedScope(ctx, t, db, "scope-gen-sbom", "gen-b", "", genFenceT1)
	res, err = store.ReplaceSBOMComponents(ctx, readmodel.SBOMComponentWrite{
		ScopeID: "scope-gen-sbom", GenerationID: "gen-a",
		Components: []readmodel.SBOMComponent{sbomComponent("doc-a", "c2", "pkg:npm/lib-c2@1.0.0", fence(2, genFenceT))},
		Deletions:  []readmodel.SBOMComponentDeletion{{Fence: fence(2, genFenceT), DocumentID: "doc-a", ComponentKey: "c1"}},
		Documents:  []readmodel.SBOMDocumentReplace{{Fence: fence(2, genFenceT), DocumentID: "doc-a"}},
	})
	if err != nil {
		t.Fatalf("gen-a late retry: %v", err)
	}
	table = res.Tables[readmodel.TableSBOMComponents]
	if table.Deleted != 0 || table.Pruned != 0 {
		t.Fatalf("gen-a late retry: %+v, want deleted=0 pruned=0", table)
	}
	var purl string
	if err := db.QueryRowContext(ctx, `SELECT purl FROM sbom_components_current WHERE scope_id = 'scope-gen-sbom' AND component_key = 'c1'`).Scan(&purl); err != nil {
		t.Fatalf("read c1: %v", err)
	}
	if purl != "pkg:npm/lib-c1@2.0.0" {
		t.Fatalf("c1 purl = %q, want the gen-b value", purl)
	}
}

// TestCICDNewerGenerationBeatsOlderRetriedTokenLive covers the CI/CD
// tables' upserts and tombstones across generations.
func TestCICDNewerGenerationBeatsOlderRetriedTokenLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	seedScope(ctx, t, db, "scope-gen-ci", "gen-a", "gen-a", genFenceT)
	run := func(f readmodel.Fence, status string) readmodel.CICDRun {
		return readmodel.CICDRun{Fence: f, Provider: "github_actions", RunID: "900", RunAttempt: "1", RepositoryID: "repository:r_1", Status: status}
	}
	deploy := func(id string, f readmodel.Fence, status string) readmodel.CICDDeployment {
		return readmodel.CICDDeployment{Fence: f, Provider: "github", DeploymentID: id, RepositoryID: "repository:r_1", Environment: "prod", Status: status}
	}
	if _, err := store.UpsertCICD(ctx, readmodel.CICDWrite{
		ScopeID: "scope-gen-ci", GenerationID: "gen-a",
		Runs:        []readmodel.CICDRun{run(fence(2, genFenceT), "in_progress")},
		Deployments: []readmodel.CICDDeployment{deploy("d-1", fence(2, genFenceT), "in_progress"), deploy("d-2", fence(2, genFenceT), "in_progress")},
	}); err != nil {
		t.Fatalf("gen-a write: %v", err)
	}
	seedScope(ctx, t, db, "scope-gen-ci", "gen-b", "gen-b", genFenceT1)
	res, err := store.UpsertCICD(ctx, readmodel.CICDWrite{
		ScopeID: "scope-gen-ci", GenerationID: "gen-b",
		Runs:                []readmodel.CICDRun{run(fence(1, genFenceT1), "completed")},
		Deployments:         []readmodel.CICDDeployment{deploy("d-1", fence(1, genFenceT1), "success")},
		DeploymentDeletions: []readmodel.CICDDeploymentDeletion{{Fence: fence(1, genFenceT1), Provider: "github", DeploymentID: "d-2"}},
	})
	if err != nil {
		t.Fatalf("gen-b write: %v", err)
	}
	runs, deploys := res.Tables[readmodel.TableCICDRuns], res.Tables[readmodel.TableCICDDeployments]
	if runs.Upserted != 1 || runs.StaleSkipped != 0 || deploys.Upserted != 1 || deploys.StaleSkipped != 0 || deploys.Deleted != 1 {
		t.Fatalf("gen-b token 1 after gen-a token 2: runs=%+v deployments=%+v, want both upserted=1 and d-2 deleted", runs, deploys)
	}

	seedScope(ctx, t, db, "scope-gen-ci", "gen-b", "", genFenceT1)
	res, err = store.UpsertCICD(ctx, readmodel.CICDWrite{
		ScopeID: "scope-gen-ci", GenerationID: "gen-a",
		Runs:         []readmodel.CICDRun{run(fence(2, genFenceT), "in_progress")},
		RunDeletions: []readmodel.CICDRunDeletion{{Fence: fence(2, genFenceT), Provider: "github_actions", RunID: "900", RunAttempt: "1"}},
	})
	if err != nil {
		t.Fatalf("gen-a late retry: %v", err)
	}
	if runs := res.Tables[readmodel.TableCICDRuns]; runs.StaleSkipped != 1 || runs.Deleted != 0 {
		t.Fatalf("gen-a late retry runs = %+v, want stale_skipped=1 deleted=0", runs)
	}
}
