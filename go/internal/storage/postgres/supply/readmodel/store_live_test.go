// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
)

func sbomComponent(doc, key, purl string, f readmodel.Fence) readmodel.SBOMComponent {
	return readmodel.SBOMComponent{
		Fence: f, DocumentID: doc, ComponentKey: key, FactID: "fact-" + key, PURL: purl,
		PackageName: "lib-" + key, Ecosystem: "npm", Version: "1.0.0", Licenses: []string{"MIT"},
		SubjectDigest: "sha256:subject", RepositoryIDs: []string{"repository:r_1"}, WorkloadIDs: []string{"workload:w_1"},
	}
}

// TestSBOMComponentsReplayPruneAndFencingLive proves the SBOM writer is
// idempotent under replay, prunes only a replaced document's absent
// components, never lets a late lower-token retry regress or prune newer
// rows, and deletes on tombstones.
func TestSBOMComponentsReplayPruneAndFencingLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	t0 := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	seedScope(ctx, t, db, "scope-sbom", "gen-1", "gen-1", t0)

	first := readmodel.SBOMComponentWrite{
		ScopeID: "scope-sbom", GenerationID: "gen-1",
		Components: []readmodel.SBOMComponent{
			sbomComponent("doc-a", "c1", "pkg:npm/lib-c1@1.0.0", fence(5, t0)),
			sbomComponent("doc-a", "c2", "pkg:npm/lib-c2@1.0.0", fence(5, t0)),
			sbomComponent("doc-b", "c3", "pkg:npm/lib-c3@1.0.0", fence(5, t0)),
		},
		Documents: []readmodel.SBOMDocumentReplace{{Fence: fence(5, t0), DocumentID: "doc-a"}, {Fence: fence(5, t0), DocumentID: "doc-b"}},
	}
	res, err := store.ReplaceSBOMComponents(ctx, first)
	if err != nil {
		t.Fatalf("first write: %v", err)
	}
	if got := res.Tables[readmodel.TableSBOMComponents].Upserted; got != 3 {
		t.Fatalf("first write upserted = %d, want 3", got)
	}
	before := tableSnapshot(ctx, t, db, readmodel.TableSBOMComponents, "scope-sbom")
	if _, err := store.ReplaceSBOMComponents(ctx, first); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if after := tableSnapshot(ctx, t, db, readmodel.TableSBOMComponents, "scope-sbom"); !slices.Equal(before, after) {
		t.Fatalf("replay changed durable state:\nbefore=%v\nafter=%v", before, after)
	}

	// A newer generation re-lists doc-a without c2: c2 is pruned, doc-b (not
	// replaced by this write) keeps c3.
	t1 := t0.Add(time.Hour)
	seedScope(ctx, t, db, "scope-sbom", "gen-2", "gen-2", t1)
	res, err = store.ReplaceSBOMComponents(ctx, readmodel.SBOMComponentWrite{
		ScopeID: "scope-sbom", GenerationID: "gen-2",
		Components: []readmodel.SBOMComponent{sbomComponent("doc-a", "c1", "pkg:npm/lib-c1@2.0.0", fence(9, t1))},
		Documents:  []readmodel.SBOMDocumentReplace{{Fence: fence(9, t1), DocumentID: "doc-a"}},
	})
	if err != nil {
		t.Fatalf("second generation: %v", err)
	}
	if got := res.Tables[readmodel.TableSBOMComponents].Pruned; got != 1 {
		t.Fatalf("pruned = %d, want 1 (doc-a/c2)", got)
	}
	if n := countRows(ctx, t, db, `SELECT count(*) FROM sbom_components_current WHERE scope_id = 'scope-sbom' AND component_key = 'c3'`); n != 1 {
		t.Fatalf("doc-b/c3 rows = %d, want 1 (an unreplaced document is never pruned)", n)
	}

	// A late retry of gen-1 is superseded whole: it must not re-insert c2
	// nor regress c1's purl.
	res, err = store.ReplaceSBOMComponents(ctx, first)
	if err != nil {
		t.Fatalf("late retry: %v", err)
	}
	if !res.Superseded {
		t.Fatal("late retry of gen-1 was not reported superseded")
	}
	var purl string
	if err := db.QueryRowContext(ctx, `SELECT purl FROM sbom_components_current WHERE scope_id = 'scope-sbom' AND component_key = 'c1'`).Scan(&purl); err != nil {
		t.Fatalf("read c1: %v", err)
	}
	if purl != "pkg:npm/lib-c1@2.0.0" {
		t.Fatalf("c1 purl = %q, want the gen-2 value", purl)
	}

	// Same generation, lower token: the fencing guard skips the stale row.
	res, err = store.ReplaceSBOMComponents(ctx, readmodel.SBOMComponentWrite{
		ScopeID: "scope-sbom", GenerationID: "gen-2",
		Components: []readmodel.SBOMComponent{sbomComponent("doc-a", "c1", "pkg:npm/lib-c1@0.0.1", fence(3, t1))},
	})
	if err != nil {
		t.Fatalf("stale write: %v", err)
	}
	if got := res.Tables[readmodel.TableSBOMComponents].StaleSkipped; got != 1 {
		t.Fatalf("stale skipped = %d, want 1", got)
	}

	// A tombstone at the stored fence removes the row; a stale tombstone does
	// not.
	res, err = store.ReplaceSBOMComponents(ctx, readmodel.SBOMComponentWrite{
		ScopeID: "scope-sbom", GenerationID: "gen-2",
		Deletions: []readmodel.SBOMComponentDeletion{
			{Fence: fence(1, t0), DocumentID: "doc-b", ComponentKey: "c3"},
			{Fence: fence(9, t1), DocumentID: "doc-a", ComponentKey: "c1"},
		},
	})
	if err != nil {
		t.Fatalf("tombstones: %v", err)
	}
	if got := res.Tables[readmodel.TableSBOMComponents].Deleted; got != 1 {
		t.Fatalf("deleted = %d, want 1 (only the non-stale tombstone)", got)
	}
}

// TestScanningAlertsStateChangeAndMetadataOnlyLive proves alert rows change
// state in place, replay converges, tombstones delete, and the stored table
// has no raw-secret column.
func TestScanningAlertsStateChangeAndMetadataOnlyLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	t0 := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	seedScope(ctx, t, db, "scope-alerts", "gen-1", "gen-1", t0)
	number := int64(42)
	bypassed := true
	write := readmodel.ScanningAlertWrite{ScopeID: "scope-alerts", GenerationID: "gen-1", Alerts: []readmodel.ScanningAlert{
		{
			Fence: fence(2, t0), AlertKind: readmodel.AlertKindCodeScanning, Provider: "github", RepositoryID: "repository:r_1",
			AlertKey: "101", ProviderAlertNumber: &number, State: "open", Severity: "high", RuleID: "js/sql-injection", CWEs: []string{"CWE-89"},
		},
		{
			Fence: fence(2, t0), AlertKind: readmodel.AlertKindSecretScanning, Provider: "github", RepositoryID: "repository:r_1",
			AlertKey: "7", State: "open", SecretType: "example_token", Validity: "active", PushProtectionBypassed: &bypassed,
		},
	}}
	if _, err := store.UpsertScanningAlerts(ctx, write); err != nil {
		t.Fatalf("first write: %v", err)
	}
	before := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, "scope-alerts")
	if _, err := store.UpsertScanningAlerts(ctx, write); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if after := tableSnapshot(ctx, t, db, readmodel.TableSecurityScanningAlerts, "scope-alerts"); !slices.Equal(before, after) {
		t.Fatalf("replay changed durable state:\nbefore=%v\nafter=%v", before, after)
	}
	if len(before) != 2 || rowField(t, before[0], "rule_id") != "js/sql-injection" {
		t.Fatalf("snapshot = %v, want the code alert first", before)
	}

	t1 := t0.Add(time.Hour)
	write.Alerts[0].Fence, write.Alerts[0].State = fence(3, t1), "dismissed"
	write.Alerts = write.Alerts[:1]
	if _, err := store.UpsertScanningAlerts(ctx, write); err != nil {
		t.Fatalf("state change: %v", err)
	}
	if n := countRows(ctx, t, db, `SELECT count(*) FROM security_scanning_alerts_current WHERE scope_id = 'scope-alerts' AND state = 'dismissed'`); n != 1 {
		t.Fatalf("dismissed rows = %d, want 1", n)
	}
	if n := countRows(ctx, t, db, `SELECT count(*) FROM security_scanning_alerts_current WHERE scope_id = 'scope-alerts'`); n != 2 {
		t.Fatalf("rows = %d, want 2 (an alert absent from a write is never pruned)", n)
	}
	res, err := store.UpsertScanningAlerts(ctx, readmodel.ScanningAlertWrite{
		ScopeID: "scope-alerts", GenerationID: "gen-1",
		Deletions: []readmodel.ScanningAlertDeletion{{Fence: fence(2, t0), ScanningAlertKey: readmodel.ScanningAlertKey{
			AlertKind: readmodel.AlertKindSecretScanning, Provider: "github", RepositoryID: "repository:r_1", AlertKey: "7",
		}}},
	})
	if err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	if got := res.Tables[readmodel.TableSecurityScanningAlerts].Deleted; got != 1 {
		t.Fatalf("deleted = %d, want 1", got)
	}
	if n := countRows(ctx, t, db, `
SELECT count(*) FROM information_schema.columns
WHERE table_name = 'security_scanning_alerts_current'
  AND column_name IN ('secret', 'secret_value', 'raw_secret', 'snippet', 'match', 'token', 'plaintext', 'resolution_comment', 'message')`); n != 0 {
		t.Fatalf("security_scanning_alerts_current has %d raw-secret-shaped columns, want 0", n)
	}
}

// TestCICDRunsAndDeploymentsLive proves runs and deployments commit together,
// a deployment-only generation upserts without touching runs, replay
// converges, and a superseded generation writes nothing.
func TestCICDRunsAndDeploymentsLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	t0 := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	seedScope(ctx, t, db, "scope-ci", "gen-1", "gen-1", t0)
	prod := true
	write := readmodel.CICDWrite{
		ScopeID: "scope-ci", GenerationID: "gen-1",
		Runs: []readmodel.CICDRun{{
			Fence: fence(1, t0), Provider: "github_actions", RunID: "900", RunAttempt: "1",
			RepositoryID: "repository:r_1", WorkflowName: "build", Branch: "main", CommitSHA: "abc123", Status: "completed", Result: "success", Environment: "prod", StartedAt: &t0,
		}},
		Deployments: []readmodel.CICDDeployment{{
			Fence: fence(1, t0), Provider: "github", DeploymentID: "d-1",
			RepositoryID: "repository:r_1", Environment: "prod", CommitSHA: "abc123", Branch: "main", Status: "success", ProductionEnvironment: &prod, ProviderCreatedAt: &t0,
		}},
	}
	if _, err := store.UpsertCICD(ctx, write); err != nil {
		t.Fatalf("first write: %v", err)
	}
	runs := tableSnapshot(ctx, t, db, readmodel.TableCICDRuns, "scope-ci")
	deploys := tableSnapshot(ctx, t, db, readmodel.TableCICDDeployments, "scope-ci")
	if _, err := store.UpsertCICD(ctx, write); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !slices.Equal(runs, tableSnapshot(ctx, t, db, readmodel.TableCICDRuns, "scope-ci")) ||
		!slices.Equal(deploys, tableSnapshot(ctx, t, db, readmodel.TableCICDDeployments, "scope-ci")) {
		t.Fatal("replay changed durable CI/CD state")
	}

	t1 := t0.Add(time.Hour)
	seedScope(ctx, t, db, "scope-ci", "gen-2", "gen-2", t1)
	res, err := store.UpsertCICD(ctx, readmodel.CICDWrite{
		ScopeID: "scope-ci", GenerationID: "gen-2",
		Deployments: []readmodel.CICDDeployment{{
			Fence: fence(4, t1), Provider: "github", DeploymentID: "d-2",
			RepositoryID: "repository:r_1", Environment: "staging", CommitSHA: "def456", Status: "in_progress",
		}},
	})
	if err != nil {
		t.Fatalf("deployment-only generation: %v", err)
	}
	if got := res.Tables[readmodel.TableCICDDeployments].Upserted; got != 1 {
		t.Fatalf("deployment upserted = %d, want 1", got)
	}
	if n := countRows(ctx, t, db, `SELECT count(*) FROM cicd_runs_current WHERE scope_id = 'scope-ci'`); n != 1 {
		t.Fatalf("runs = %d, want 1 (a deployment-only generation never prunes runs)", n)
	}

	res, err = store.UpsertCICD(ctx, write)
	if err != nil {
		t.Fatalf("superseded write: %v", err)
	}
	if !res.Superseded {
		t.Fatal("gen-1 write after gen-2 activation was not superseded")
	}
	if n := countRows(ctx, t, db, `SELECT count(*) FROM cicd_deployments_current WHERE scope_id = 'scope-ci'`); n != 2 {
		t.Fatalf("deployments = %d, want 2", n)
	}
}

func sbomDocumentFact(scopeID, generationID, documentID string, token int64, observed time.Time, tombstone bool) facts.Envelope {
	return facts.Envelope{
		FactID: "doc-fact-" + generationID, ScopeID: scopeID, GenerationID: generationID,
		FactKind: chain.SBOMDocumentFactKind, StableFactKey: "sbom-document:" + documentID,
		FencingToken: token, ObservedAt: observed, IsTombstone: tombstone,
		Payload: map[string]any{"document_id": documentID},
	}
}

// TestSBOMTombstonedDocumentRetractsComponentsLive proves, through the
// reducer projector and the real store, that a tombstoned sbom.document
// prunes every stored component of the retracted document, leaves other
// documents alone, and that a stale-fenced tombstone retracts nothing.
func TestSBOMTombstonedDocumentRetractsComponentsLive(t *testing.T) {
	ctx, db, store := openReadModelProofDB(t)
	projector := supplyreadmodel.NewProjector(store, nil)
	const scope = "scope-sbom-tombstone"
	t0 := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	seedScope(ctx, t, db, scope, "gen-1", "gen-1", t0)
	if _, err := store.ReplaceSBOMComponents(ctx, readmodel.SBOMComponentWrite{
		ScopeID: scope, GenerationID: "gen-1",
		Components: []readmodel.SBOMComponent{
			sbomComponent("doc-a", "c1", "pkg:npm/lib-c1@1.0.0", fence(5, t0)),
			sbomComponent("doc-a", "c2", "pkg:npm/lib-c2@1.0.0", fence(5, t0)),
			sbomComponent("doc-b", "c3", "pkg:npm/lib-c3@1.0.0", fence(5, t0)),
		},
		Documents: []readmodel.SBOMDocumentReplace{{Fence: fence(5, t0), DocumentID: "doc-a"}, {Fence: fence(5, t0), DocumentID: "doc-b"}},
	}); err != nil {
		t.Fatalf("seed components: %v", err)
	}
	docA := `SELECT count(*) FROM sbom_components_current WHERE scope_id = $1 AND document_id = 'doc-a'`
	docB := `SELECT count(*) FROM sbom_components_current WHERE scope_id = $1 AND document_id = 'doc-b'`

	// A stale-fenced tombstone (lower token) retracts nothing.
	t1 := t0.Add(time.Hour)
	seedScope(ctx, t, db, scope, "gen-2", "gen-2", t1)
	stale, err := projector.ProjectSBOMComponents(ctx, supplyreadmodel.SBOMRequest{
		ScopeID: scope, GenerationID: "gen-2",
		Envelopes: []facts.Envelope{sbomDocumentFact(scope, "gen-2", "doc-a", 4, t1, true)},
	})
	if err != nil {
		t.Fatalf("stale tombstone: %v", err)
	}
	if got := stale.Tables[readmodel.TableSBOMComponents].Pruned; got != 0 {
		t.Fatalf("stale tombstone pruned = %d, want 0", got)
	}
	if n := countRows(ctx, t, db, docA, scope); n != 2 {
		t.Fatalf("doc-a rows after stale tombstone = %d, want 2", n)
	}

	// A tombstone that outranks the stored fence retracts all of doc-a.
	t2 := t1.Add(time.Hour)
	seedScope(ctx, t, db, scope, "gen-3", "gen-3", t2)
	retracted, err := projector.ProjectSBOMComponents(ctx, supplyreadmodel.SBOMRequest{
		ScopeID: scope, GenerationID: "gen-3",
		Envelopes: []facts.Envelope{sbomDocumentFact(scope, "gen-3", "doc-a", 9, t2, true)},
	})
	if err != nil {
		t.Fatalf("tombstone: %v", err)
	}
	if got := retracted.Tables[readmodel.TableSBOMComponents].Pruned; got != 2 {
		t.Fatalf("tombstone pruned = %d, want 2 (doc-a/c1, doc-a/c2)", got)
	}
	if n := countRows(ctx, t, db, docA, scope); n != 0 {
		t.Fatalf("doc-a rows after tombstone = %d, want 0", n)
	}
	if n := countRows(ctx, t, db, docB, scope); n != 1 {
		t.Fatalf("doc-b rows = %d, want 1 (another document is never pruned)", n)
	}
}
