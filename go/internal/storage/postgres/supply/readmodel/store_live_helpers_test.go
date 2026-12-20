// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	reducersecurityalert "github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// openReadModelProofDB opens a disposable clone of a bootstrapped template
// database. It skips unless ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DSN and
// ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DISPOSABLE=1 are set.
func openReadModelProofDB(t *testing.T) (context.Context, *sql.DB, *readmodel.Store) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		if dsn, err = postgresproof.WithDatabase(dsn, "postgres"); err != nil {
			t.Fatalf("retarget supply-chain read model proof DSN: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	ctx, db := postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
	return ctx, db, readmodel.NewStore(postgres.SQLDB{DB: db})
}

func mustExecLive(ctx context.Context, t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

// seedScope upserts a scope whose active generation is activeGen (empty =
// NULL) and records generation genID.
func seedScope(ctx context.Context, t *testing.T, db *sql.DB, scopeID, genID, activeGen string, observed time.Time) {
	t.Helper()
	mustExecLive(ctx, t, db, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'github', $1, 'supply_chain', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, observed, activeGen)
	mustExecLive(ctx, t, db,
		`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`,
		scopeID, genID)
	mustExecLive(ctx, t, db, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`, genID, scopeID, observed)
}

// tableSnapshot returns every row of table for scopeID as sorted JSON lines,
// excluding updated_at, so replay proofs compare full durable state.
func tableSnapshot(ctx context.Context, t *testing.T, db *sql.DB, table, scopeID string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx,
		`SELECT (to_jsonb(r) - 'updated_at')::text FROM `+table+` AS r WHERE r.scope_id = $1`, scopeID)
	if err != nil {
		t.Fatalf("snapshot %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan %s snapshot: %v", table, err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s snapshot: %v", table, err)
	}
	sort.Strings(out)
	return out
}

// rowField decodes one column of one snapshot line.
func rowField(t *testing.T, line, field string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("decode snapshot line: %v", err)
	}
	return m[field]
}

func countRows(ctx context.Context, t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func fence(token int64, observed time.Time) readmodel.Fence {
	return readmodel.Fence{Token: token, ObservedAt: observed}
}

func stampedCodeAlertFact(scopeID, genID, alertKey, state string, truncated bool, observed time.Time, reasons ...string) facts.Envelope {
	payload := map[string]any{
		"repository_id": "repository:r_1", "rule_id": "js/xss", "provider": "github_code_scanning",
		"provider_alert_id": alertKey, "provider_state": "open", "severity": "high",
		"source_freshness": "active", "collection_coverage_state": state, "collection_truncated": truncated,
		"collection_pages_fetched": int64(2), "collection_state_filter": "all",
	}
	if len(reasons) > 0 {
		payload["source_freshness"] = "partial"
		payload["collection_incomplete_reasons"] = reasons
	}
	return facts.Envelope{
		FactID: "f-code-" + genID + "-" + alertKey, ScopeID: scopeID, GenerationID: genID,
		FactKind: facts.SecurityAlertCodeScanningAlertFactKind, StableFactKey: "code:" + alertKey,
		FencingToken: 1, ObservedAt: observed, Payload: payload,
	}
}

func stampedSecretAlertFact(scopeID, genID, alertKey, state string, truncated bool, observed time.Time, extra map[string]any) facts.Envelope {
	payload := map[string]any{
		"repository_id": "repository:r_1", "secret_type": "github_personal_access_token", "provider": "github_secret_scanning",
		"provider_alert_id": alertKey, "provider_state": "open", "validity": "active",
		"source_freshness": "active", "collection_coverage_state": state, "collection_truncated": truncated,
		"collection_pages_fetched": int64(1), "collection_state_filter": "all",
	}
	for k, v := range extra {
		payload[k] = v
	}
	return facts.Envelope{
		FactID: "f-secret-" + genID + "-" + alertKey, ScopeID: scopeID, GenerationID: genID,
		FactKind: facts.SecurityAlertSecretScanningAlertFactKind, StableFactKey: "secret:" + alertKey,
		FencingToken: 1, ObservedAt: observed, Payload: payload,
	}
}

func scanningCoverageFact(scopeID, genID, alertKind, provider, state string, truncated bool, observed time.Time, extra map[string]any) facts.Envelope {
	payload := map[string]any{
		"alert_kind":                alertKind,
		"provider":                  provider,
		"collection_coverage_state": state,
		"collection_truncated":      truncated,
		"collection_pages_fetched":  int64(1),
		"collection_state_filter":   "all",
		"source_freshness":          "active",
		"alert_count":               int64(0),
	}
	for k, v := range extra {
		payload[k] = v
	}
	return facts.Envelope{
		FactID: "f-cov-" + genID + "-" + alertKind + "-" + provider, ScopeID: scopeID, GenerationID: genID,
		FactKind: facts.SecurityAlertScanningCoverageFactKind, SchemaVersion: facts.SecurityAlertSchemaVersionV1,
		StableFactKey: "cov:" + alertKind + ":" + provider,
		FencingToken:  1, ObservedAt: observed, Payload: payload,
	}
}

// verifyScanningAlertCoverageQueryAndPostureLive proves live Postgres execution
// of PostgresStore.ListIncompleteScanningAlertCoverage and PostureEnricher.ForService
// against populated security_scanning_alert_coverage_current rows (#12785):
// complete vs incomplete vs truncated-marked-complete, multi-scope isolation,
// and shared-scope cross-tenant rejection.
func verifyScanningAlertCoverageQueryAndPostureLive(ctx context.Context, t *testing.T, db *sql.DB, store *readmodel.Store) {
	t.Helper()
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
	denied, err := readStore.ListIncompleteScanningAlertCoverage(ctx, supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning, RepositoryID: "repository:r_b"},
		Grant: supplyreadmodel.Grant{AllowedRepositoryIDs: []string{"repository:r_a"}},
	})
	if err != nil || len(denied) != 0 {
		t.Fatalf("cross-tenant shared-scope repo filter leaked coverage: %+v err=%v", denied, err)
	}
	noLeak, err := readStore.ListIncompleteScanningAlertCoverage(ctx, supplyreadmodel.ScanningAlertFilter{
		Match: supplyreadmodel.ScanningAlertMatch{AlertKind: supplyreadmodel.AlertKindCodeScanning, RepositoryID: "repository:r_clean"},
		Grant: supplyreadmodel.Grant{AllowedScopeIDs: []string{"scope-cov-inc", "scope-cov-clean"}},
	})
	if err != nil || len(noLeak) != 0 {
		t.Fatalf("unrelated allowed scope leaked into r_clean coverage: %+v err=%v", noLeak, err)
	}
	mustExecLive(ctx, t, db, `
INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at)
VALUES ($1, $2, $3)
ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = EXCLUDED.completed_at`,
		postgres.SupplyChainImpactSupportsBackfillMarker,
		postgres.SupplyChainImpactSupportsContractVersion,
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

type coverageSweepFactLoader struct {
	envelopes    []facts.Envelope
	catalogCalls int
}

func (l *coverageSweepFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return append([]facts.Envelope(nil), l.envelopes...), nil
}

func (l *coverageSweepFactLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, env := range l.envelopes {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

func (l *coverageSweepFactLoader) ListActiveFactsByKind(context.Context, string) ([]facts.Envelope, error) {
	l.catalogCalls++
	return nil, nil
}

type noopReconciliationWriter struct{}

func (noopReconciliationWriter) WriteSecurityAlertReconciliations(context.Context, reducersecurityalert.SecurityAlertReconciliationWrite) (reducersecurityalert.SecurityAlertReconciliationWriteResult, error) {
	return reducersecurityalert.SecurityAlertReconciliationWriteResult{}, nil
}
