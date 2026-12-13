// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"sort"
	"strings"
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
// cross-generation freeze: gen-a retried once (token 2), gen-b succeeded on its first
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

// TestCICDRetainedPatchSnapshotKeepsFenceGenerationLive proves a retained
// PatchSnapshot run, carried forward into a gen-2 write with its own gen-1
// fence (token 2), is stored under gen-1, so a later gen-2 first-lease
// (token 1) update and tombstone compare across generations and win on the
// newer observation instead of losing to a same-generation token 2.
func TestCICDRetainedPatchSnapshotKeepsFenceGenerationLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	const scope = "scope-gen-ci-retained"
	t2 := genFenceT1.Add(time.Hour)
	seedScope(ctx, t, db, scope, "gen-2", "gen-2", genFenceT1)
	run := func(id string, f readmodel.Fence, status string) readmodel.CICDRun {
		return readmodel.CICDRun{Fence: f, Provider: "github_actions", RunID: id, RunAttempt: "1", RepositoryID: "repository:r_1", Status: status}
	}
	retained := readmodel.Fence{GenerationID: "gen-1", Token: 2, ObservedAt: genFenceT1}
	if _, err := store.UpsertCICD(ctx, readmodel.CICDWrite{
		ScopeID: scope, GenerationID: "gen-2",
		Runs: []readmodel.CICDRun{run("900", retained, "in_progress"), run("901", retained, "in_progress")},
	}); err != nil {
		t.Fatalf("gen-2 write with retained gen-1 runs: %v", err)
	}
	if n := countRows(ctx, t, db,
		`SELECT count(*) FROM cicd_runs_current WHERE scope_id = $1 AND generation_id = 'gen-1' AND fencing_token = 2`, scope); n != 2 {
		t.Fatalf("retained runs stored under gen-1 token 2 = %d, want 2", n)
	}

	res, err := store.UpsertCICD(ctx, readmodel.CICDWrite{
		ScopeID: scope, GenerationID: "gen-2",
		Runs:         []readmodel.CICDRun{run("900", fence(1, t2), "completed")},
		RunDeletions: []readmodel.CICDRunDeletion{{Fence: fence(1, t2), Provider: "github_actions", RunID: "901", RunAttempt: "1"}},
	})
	if err != nil {
		t.Fatalf("gen-2 token 1 write: %v", err)
	}
	if runs := res.Tables[readmodel.TableCICDRuns]; runs.Upserted != 1 || runs.StaleSkipped != 0 || runs.Deleted != 1 {
		t.Fatalf("gen-2 token 1 after retained gen-1 token 2: %+v, want upserted=1 stale_skipped=0 deleted=1", runs)
	}
	if n := countRows(ctx, t, db,
		`SELECT count(*) FROM cicd_runs_current WHERE scope_id = $1 AND run_id = '900' AND generation_id = 'gen-2' AND status = 'completed'`, scope); n != 1 {
		t.Fatalf("run 900 gen-2 completed rows = %d, want 1", n)
	}
	if n := countRows(ctx, t, db, `SELECT count(*) FROM cicd_runs_current WHERE scope_id = $1`, scope); n != 1 {
		t.Fatalf("rows = %d, want only run 900 after the 901 tombstone", n)
	}
}

// TestScanningAlertsCrossGenerationTieIsAntisymmetricLive proves two
// generations with the same (observed_at, fencing_token) never both win: the
// bytewise greater generation_id (gen-b) holds the row whichever generation
// writes first, so a replay of either never flaps it. No active generation
// is recorded, so the fence alone decides.
func TestScanningAlertsCrossGenerationTieIsAntisymmetricLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	tie := fence(1, genFenceT)
	write := func(scopeID, gen, state string, tombstone bool) readmodel.TableResult {
		t.Helper()
		w := readmodel.ScanningAlertWrite{ScopeID: scopeID, GenerationID: gen, Alerts: []readmodel.ScanningAlert{scanningAlert(tie, state)}}
		if tombstone {
			w.Alerts = nil
			w.Deletions = []readmodel.ScanningAlertDeletion{{Fence: tie, ScanningAlertKey: scanningAlertKey}}
		}
		res, err := store.UpsertScanningAlerts(ctx, w)
		if err != nil || res.Superseded {
			t.Fatalf("%s %s write: superseded=%v err=%v", scopeID, gen, res.Superseded, err)
		}
		return res.Tables[readmodel.TableSecurityScanningAlerts]
	}

	seedScope(ctx, t, db, "scope-gen-tie-ab", "gen-b", "", genFenceT)
	write("scope-gen-tie-ab", "gen-a", "open", false)
	if got := write("scope-gen-tie-ab", "gen-b", "dismissed", false); got.Upserted != 1 || got.StaleSkipped != 0 {
		t.Fatalf("gen-b over gen-a at a tie: %+v, want upserted=1 (greater generation wins)", got)
	}
	if got := write("scope-gen-tie-ab", "gen-a", "open", false); got.Upserted != 0 || got.StaleSkipped != 1 {
		t.Fatalf("gen-a replay over gen-b at a tie: %+v, want stale_skipped=1 (lesser generation loses)", got)
	}
	if got := write("scope-gen-tie-ab", "gen-a", "", true); got.Deleted != 0 {
		t.Fatalf("gen-a tombstone over gen-b at a tie: %+v, want deleted=0", got)
	}
	if got := alertState(ctx, t, db, "scope-gen-tie-ab"); got != "dismissed" {
		t.Fatalf("alert state = %q, want the gen-b value", got)
	}

	seedScope(ctx, t, db, "scope-gen-tie-ba", "gen-b", "", genFenceT)
	write("scope-gen-tie-ba", "gen-b", "dismissed", false)
	if got := write("scope-gen-tie-ba", "gen-a", "open", false); got.Upserted != 0 || got.StaleSkipped != 1 {
		t.Fatalf("gen-a over gen-b at a tie: %+v, want stale_skipped=1", got)
	}
	if got := alertState(ctx, t, db, "scope-gen-tie-ba"); got != "dismissed" {
		t.Fatalf("alert state = %q, want the gen-b value in either arrival order", got)
	}
	if got := write("scope-gen-tie-ba", "gen-b", "", true); got.Deleted != 1 {
		t.Fatalf("gen-b tombstone at its own fence: %+v, want deleted=1", got)
	}
}

// #12784 superseded-alias cleanup: a scanning alert stored before the
// reducer canonicalized its repository_id is keyed by the raw provider id.
const aliasRepo = "security-alert:github:example-org/api"

func aliasedAlert(f readmodel.Fence, key, repo, alias string) readmodel.ScanningAlert {
	a := scanningAlert(f, "open")
	a.AlertKey, a.RepositoryID, a.SupersededRepositoryID = key, repo, alias
	return a
}

func alertRepos(ctx context.Context, t *testing.T, db *sql.DB, scopeID string) []string {
	t.Helper()
	var out []string
	for _, line := range tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, scopeID) {
		out = append(out, rowField(t, line, "alert_key").(string)+"="+rowField(t, line, "repository_id").(string))
	}
	sort.Strings(out)
	return out
}

func upsertAlerts(ctx context.Context, t *testing.T, store *readmodel.Store, scopeID, genID string, w readmodel.ScanningAlertWrite) readmodel.TableResult {
	t.Helper()
	w.ScopeID, w.GenerationID = scopeID, genID
	res, err := store.UpsertScanningAlerts(ctx, w)
	if err != nil {
		t.Fatalf("%s write: %v", genID, err)
	}
	return res.Tables[readmodel.TableSecurityScanningAlerts]
}

// TestScanningAlertsSupersededAliasCleanupLive proves a canonicalized write
// deletes the raw-keyed row in its own transaction (pruned=1, one row per
// alert), keeps an unresolved alert under its raw id, replays with zero
// prunes and unchanged state, never prunes a raw row whose fence is newer,
// and that a canonicalized tombstone removes both keys.
func TestScanningAlertsSupersededAliasCleanupLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	const scope = "scope-alias"
	seedScope(ctx, t, db, scope, "gen-a", "", genFenceT)
	upsertAlerts(ctx, t, store, scope, "gen-a", readmodel.ScanningAlertWrite{Alerts: []readmodel.ScanningAlert{
		aliasedAlert(fence(1, genFenceT), "1", aliasRepo, ""),
		aliasedAlert(fence(1, genFenceT), "2", "security-alert:github:example-org/missing", ""),
		aliasedAlert(fence(1, genFenceT1.Add(time.Hour)), "3", aliasRepo, ""),
	}})

	canonical := readmodel.ScanningAlertWrite{Alerts: []readmodel.ScanningAlert{
		aliasedAlert(fence(1, genFenceT1), "1", "repository:r_1", aliasRepo),
		aliasedAlert(fence(1, genFenceT1), "2", "security-alert:github:example-org/missing", ""),
		aliasedAlert(fence(1, genFenceT1), "3", "repository:r_1", aliasRepo),
	}}
	got := upsertAlerts(ctx, t, store, scope, "gen-b", canonical)
	if got.Pruned != 1 || got.Upserted != 3 {
		t.Fatalf("canonical write = %+v, want pruned=1 (alert 3's raw row is newer) and upserted=3", got)
	}
	want := []string{"1=repository:r_1", "2=security-alert:github:example-org/missing", "3=repository:r_1", "3=" + aliasRepo}
	if repos := alertRepos(ctx, t, db, scope); strings.Join(repos, ",") != strings.Join(want, ",") {
		t.Fatalf("rows = %v, want %v", repos, want)
	}

	before := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, scope)
	if got := upsertAlerts(ctx, t, store, scope, "gen-b", canonical); got.Pruned != 0 || got.Deleted != 0 {
		t.Fatalf("replay = %+v, want 0 alias rows pruned", got)
	}
	if after := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, scope); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("replay changed durable state:\nbefore=%v\nafter=%v", before, after)
	}

	t3 := genFenceT1.Add(2 * time.Hour)
	got = upsertAlerts(ctx, t, store, scope, "gen-c", readmodel.ScanningAlertWrite{Deletions: []readmodel.ScanningAlertDeletion{{
		Fence: fence(1, t3), SupersededRepositoryID: aliasRepo, ScanningAlertKey: readmodel.ScanningAlertKey{
			AlertKind: readmodel.AlertKindCodeScanning, Provider: "github", RepositoryID: "repository:r_1", AlertKey: "3",
		},
	}}})
	if got.Deleted != 2 {
		t.Fatalf("canonicalized tombstone deleted = %d, want the canonical and the raw alias row", got.Deleted)
	}
	want = []string{"1=repository:r_1", "2=security-alert:github:example-org/missing"}
	if repos := alertRepos(ctx, t, db, scope); strings.Join(repos, ",") != strings.Join(want, ",") {
		t.Fatalf("rows after tombstone = %v, want %v", repos, want)
	}
}
