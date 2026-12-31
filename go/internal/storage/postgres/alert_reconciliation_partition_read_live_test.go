// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12962 disposable PostgreSQL 18 proof, on the production bootstrap schema, that ListSecurityAlertPartitionFacts returns exactly the kind-filtered generation read restricted to a partition's repositories (live alerts, tombstones, unscoped alerts, package registry facts, other repositories, another scope) and that its auto and generic plans drive from fact_records_security_alert_repository_lookup_idx and fact_records_changed_since_tombstone_keys_idx then fetch by key, never walking fact_records_scope_generation_idx; local run about 10s on postgres:18, timings logged, not gated
//eshu:readiness:env ESHU_REDUCER_FAIRNESS_PROOF_DSN ESHU_POSTGRES_DSN

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/facts"
	securityalert "github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
)

const (
	partitionProofScope      = "scope-12962"
	partitionProofGeneration = "gen-12962"
)

// securityAlertPartitionProofPlan is the index evidence of one EXPLAIN
// (ANALYZE, BUFFERS) of the partition read.
type securityAlertPartitionProofPlan struct {
	indexes   map[string]bool
	seqScans  []string
	tree      []string
	buffers   int64
	execMS    float64
	actualOut int64
}

// TestListSecurityAlertPartitionFactsParityAndPlanLive proves the indexed
// partition read (#12962) on live PostgreSQL 18 with the production bootstrap
// schema: for every repository partition of a 1,200-alert, 24-repository
// generation it returns exactly the rows the kind-filtered generation read
// returns once restricted to the partition in memory (same rows, same order,
// same tombstones), and its auto and generic plans never walk
// fact_records_scope_generation_idx.
func TestListSecurityAlertPartitionFactsParityAndPlanLive(t *testing.T) {
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #12962 partition read proof")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	seedSecurityAlertPartitionProof(t, ctx, db)
	store := factstore.NewFactStore(SQLDB{DB: db})

	fullStarted := time.Now()
	full, err := store.ListFactsByKind(ctx, partitionProofScope, partitionProofGeneration,
		[]string{facts.SecurityAlertRepositoryAlertFactKind, "package_registry.package"})
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v", err)
	}
	t.Logf("generation kind read (every page, what each partition read before #12962): %d rows in %s", len(full), time.Since(fullStarted))
	partitions := [][]string{{"repo-00"}, {"repo-23", "repo-absent"}}
	for start := 0; start < 24; start += 10 {
		var part []string
		for i := start; i < min(start+10, 24); i++ {
			part = append(part, fmt.Sprintf("repo-%02d", i))
		}
		partitions = append(partitions, part)
	}
	totalPartitionRows := 0
	for _, repoIDs := range partitions {
		started := time.Now()
		got, err := store.ListSecurityAlertPartitionFacts(ctx, partitionProofScope, partitionProofGeneration, repoIDs)
		elapsed := time.Since(started)
		if err != nil {
			t.Fatalf("ListSecurityAlertPartitionFacts(%v) error = %v", repoIDs, err)
		}
		want := restrictToSecurityAlertPartition(full, repoIDs)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("partition %v: indexed read returned %d rows, generation read filtered returned %d; first diff %s",
				repoIDs, len(got), len(want), firstEnvelopeDiff(got, want))
		}
		totalPartitionRows += len(got)
		t.Logf("partition %v: %d rows (tombstones %d) in %s", repoIDs[:min(2, len(repoIDs))], len(got), countTombstones(got), elapsed)
	}
	// The three repository partitions cover every canonical repository-scoped
	// alert exactly once; the unscoped alert, the whitespace-padded alerts, and
	// the package registry fact belong to partition 0's generation read only.
	if scoped := len(restrictToSecurityAlertPartition(full, allPartitionProofRepos())); scoped != 1240 {
		t.Fatalf("repository-scoped alerts in the generation read = %d, want 1240 (1200 live + 40 tombstones)", scoped)
	}
	if totalPartitionRows < 1240 {
		t.Fatalf("partition reads returned %d rows, want at least 1240", totalPartitionRows)
	}
	// Confirm the padded live and tombstone alerts exist in the full generation
	// read (owned by partition 0) and are absent from the non-zero partition
	// read for repo-00.
	var paddedInFull int
	for _, env := range full {
		if env.FactID == "padded-live-1" || env.FactID == "padded-tomb-1" {
			paddedInFull++
		}
	}
	if paddedInFull != 2 {
		t.Fatalf("padded alerts in generation read = %d, want 2 (padded-live-1, padded-tomb-1)", paddedInFull)
	}

	partitionArgs := []any{partitionProofScope, partitionProofGeneration, partitions[2]}
	for _, mode := range []string{"auto", "force_generic_plan"} {
		plan := explainSecurityAlertPartitionPlan(t, ctx, db, mode, listSecurityAlertPartitionFactsQuery, partitionArgs)
		t.Logf("partition read plan_cache_mode=%s: indexes=%v buffers=%d execution=%.3fms rows=%d",
			mode, sortedPlanIndexes(plan.indexes), plan.buffers, plan.execMS, plan.actualOut)
		for _, index := range []string{
			"fact_records_security_alert_repository_lookup_idx",
			"fact_records_changed_since_tombstone_keys_idx",
			"fact_records_pkey",
		} {
			if !planUsesIndex(plan.indexes, index) {
				t.Fatalf("plan_cache_mode=%s: plan indexes %v, want %s", mode, sortedPlanIndexes(plan.indexes), index)
			}
		}
		if planUsesIndex(plan.indexes, "fact_records_scope_generation_idx") {
			t.Fatalf("plan_cache_mode=%s: plan walks fact_records_scope_generation_idx: %v", mode, sortedPlanIndexes(plan.indexes))
		}
		if len(plan.seqScans) > 0 {
			t.Fatalf("plan_cache_mode=%s: sequential scans on %v", mode, plan.seqScans)
		}
	}
	const baselineKindPageSQL = `
SELECT fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
       collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
       COALESCE(source_uri, ''), COALESCE(source_record_id, ''), observed_at, is_tombstone, payload
FROM fact_records
WHERE scope_id = $1 AND generation_id = $2 AND fact_kind = ANY($3::text[])
ORDER BY observed_at ASC, fact_id ASC LIMIT $4`
	baseline := explainSecurityAlertPartitionPlan(t, ctx, db, "auto", baselineKindPageSQL, []any{
		partitionProofScope, partitionProofGeneration,
		[]string{facts.SecurityAlertRepositoryAlertFactKind, "package_registry.package"},
		pgshared.ListFactsByKindPageSize,
	})
	t.Logf("baseline generation kind read (first page): indexes=%v buffers=%d execution=%.3fms rows=%d",
		sortedPlanIndexes(baseline.indexes), baseline.buffers, baseline.execMS, baseline.actualOut)

	t.Run("scoped_active_fact_stream_excludes_foreign_repo_fanout", func(t *testing.T) {
		verifyScopedActiveAlertFactStreamLive(t, ctx, db, store)
	})
}

// verifyScopedActiveAlertFactStreamLive proves #12981 on the full PG18 schema:
// when ListActiveSecurityAlertReconciliationFacts receives RepositoryIDs
// alongside a hot shared PackageID/CVEID present across all 24 repositories,
// Stream A binds only the repository arm — returning repo-00's alerts and
// package consumptions with zero foreign-repo rows and cutting buffers sharply
// vs the 4-arm union under force_generic_plan.
func verifyScopedActiveAlertFactStreamLive(t *testing.T, ctx context.Context, db *sql.DB, store *factstore.FactStore) {
	t.Helper()
	for _, stmt := range []string{
		`INSERT INTO fact_records (
		    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
		    source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		 SELECT 'cons-' || lpad(g::text, 4, '0'), 'scope-12962', 'gen-12962',
		        'reducer_package_consumption_correlation', 'c-' || g, 'reducer', 'c-' || g,
		        NOW(), NOW(), FALSE,
		        jsonb_build_object('repository_id', 'repo-' || lpad((g % 24)::text, 2, '0'), 'package_id', 'pkg:npm/shared'),
		        fact_domain_family('reducer_package_consumption_correlation')
		 FROM generate_series(1, 240) AS g`,
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value)
		 SELECT fact_id, scope_id, generation_id, 'repository', payload->>'repository_id'
		 FROM fact_records
		 WHERE scope_id = 'scope-12962' AND generation_id = 'gen-12962'
		   AND fact_kind IN ('security_alert.repository_alert', 'reducer_package_consumption_correlation')
		   AND is_tombstone = FALSE AND COALESCE(payload->>'repository_id', '') <> ''
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO security_alert_reconciliation_keys (fact_id, scope_id, generation_id, key_kind, key_value)
		 SELECT fact_id, scope_id, generation_id, 'package', 'pkg:npm/shared'
		 FROM fact_records
		 WHERE scope_id = 'scope-12962' AND generation_id = 'gen-12962'
		   AND fact_kind IN ('security_alert.repository_alert', 'reducer_package_consumption_correlation')
		   AND is_tombstone = FALSE
		 ON CONFLICT DO NOTHING`,
		fmt.Sprintf(`INSERT INTO supply_chain_impact_finding_supports_backfill (marker_name, contract_version, completed_at) VALUES ('%s', %d, NOW()) ON CONFLICT (marker_name) DO UPDATE SET contract_version = EXCLUDED.contract_version, completed_at = NOW()`,
			supplyimpact.SupplyChainImpactSupportsBackfillMarker, supplyfanout.SupplyChainImpactSupportsContractVersion),
		`ANALYZE fact_records, security_alert_reconciliation_keys`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed #12981 active fact stream: %v\n%s", err, stmt)
		}
	}

	scoped, err := store.ListActiveSecurityAlertReconciliationFacts(ctx, securityalert.SecurityAlertReconciliationFactFilter{
		RepositoryIDs: []string{"repo-00"},
		PackageIDs:    []string{"pkg:npm/shared"},
		CVEIDs:        []string{"CVE-2026-0001"},
	})
	if err != nil {
		t.Fatalf("ListActiveSecurityAlertReconciliationFacts(scoped) error = %v", err)
	}
	var alerts, consumptions int
	for _, env := range scoped {
		if gotRepo, _ := env.Payload["repository_id"].(string); gotRepo != "repo-00" {
			t.Fatalf("scoped active stream leaked foreign repository_id %q (fact %s)", gotRepo, env.FactID)
		}
		switch env.FactKind {
		case facts.SecurityAlertRepositoryAlertFactKind:
			alerts++
		case "reducer_package_consumption_correlation":
			consumptions++
		}
	}
	if alerts != 50 || consumptions != 10 {
		t.Fatalf("scoped active rows = (%d alerts, %d consumptions), want (50, 10)", alerts, consumptions)
	}
	// Unscoped package-only filter still returns across all 24 repositories.
	unscoped, err := store.ListActiveSecurityAlertReconciliationFacts(ctx, securityalert.SecurityAlertReconciliationFactFilter{
		PackageIDs: []string{"pkg:npm/shared"},
	})
	if err != nil {
		t.Fatalf("ListActiveSecurityAlertReconciliationFacts(unscoped) error = %v", err)
	}
	if len(unscoped) < 1400 {
		t.Fatalf("unscoped package-only rows = %d, want >= 1400 across all 24 repos", len(unscoped))
	}
	// Verify force_generic_plan with NULL package/cve/advisory uses lookup index
	// and cuts buffers sharply vs binding the hot shared package across all repos.
	scopedPlan := explainSecurityAlertPartitionPlan(t, ctx, db, "force_generic_plan",
		listActiveSecurityAlertReconciliationFactsKeyedQuery,
		[]any{[]string{"repo-00"}, nil, nil, nil, "", pgshared.ListFactsByKindPageSize})
	unscopedPlan := explainSecurityAlertPartitionPlan(t, ctx, db, "force_generic_plan",
		listActiveSecurityAlertReconciliationFactsKeyedQuery,
		[]any{[]string{"repo-00"}, []string{"pkg:npm/shared"}, nil, nil, "", pgshared.ListFactsByKindPageSize})
	t.Logf("#12981 PG18 force_generic_plan: scoped=%d buffers (%.3fms, %d rows) vs 4-arm=%d buffers (%.3fms, %d rows)",
		scopedPlan.buffers, scopedPlan.execMS, scopedPlan.actualOut, unscopedPlan.buffers, unscopedPlan.execMS, unscopedPlan.actualOut)
	if !planUsesIndex(scopedPlan.indexes, "security_alert_reconciliation_keys_lookup_idx") || !planUsesIndex(scopedPlan.indexes, "fact_records_pkey") {
		t.Fatalf("scoped plan indexes = %v, want lookup_idx and pkey", sortedPlanIndexes(scopedPlan.indexes))
	}
	if scopedPlan.buffers >= unscopedPlan.buffers {
		t.Fatalf("scoped buffers %d >= 4-arm buffers %d", scopedPlan.buffers, unscopedPlan.buffers)
	}
}

func allPartitionProofRepos() []string {
	repos := make([]string, 0, 24)
	for i := range 24 {
		repos = append(repos, fmt.Sprintf("repo-%02d", i))
	}
	return repos
}

// seedSecurityAlertPartitionProof writes the target generation (24
// repositories x 50 live alerts, 40 tombstones, one unscoped alert, one
// package registry fact, 20,000 unrelated facts), a superseded generation and
// a second scope carrying the same repository ids, then refreshes statistics.
func seedSecurityAlertPartitionProof(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	insertFacts := `INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT %s, %s, %s, %s, 'k-' || g, 'github', 'k-' || g,
       TIMESTAMPTZ '2026-12-01 00:00:00+00' + (g %% 97) * INTERVAL '1 second', NOW(), %s, %s,
       fact_domain_family(%s)
FROM generate_series(1, %d) AS g`
	alert := `'security_alert.repository_alert'`
	repoPayload := `jsonb_build_object('repository_id', 'repo-' || lpad((g % 24)::text, 2, '0'), 'package_id', 'pkg:npm/p' || g)`
	statements := []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
		    partition_key, observed_at, ingested_at, status, active_generation_id)
		 VALUES ('scope-12962', 'repository', 'github', 'scope-12962', 'security_alert', 'scope-12962', NOW(), NOW(), 'active', 'gen-12962'),
		        ('scope-12962-other', 'repository', 'github', 'scope-12962-other', 'security_alert', 'scope-12962-other', NOW(), NOW(), 'active', 'gen-12962-other')`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
		 VALUES ('gen-12962', 'scope-12962', 'snapshot', NOW(), NOW(), 'active'),
		        ('gen-12962-old', 'scope-12962', 'snapshot', NOW(), NOW(), 'superseded'),
		        ('gen-12962-other', 'scope-12962-other', 'snapshot', NOW(), NOW(), 'active')`,
		fmt.Sprintf(insertFacts, `'live-' || lpad(g::text, 5, '0')`, `'scope-12962'`, `'gen-12962'`, alert, "FALSE", repoPayload, alert, 1200),
		fmt.Sprintf(insertFacts, `'tomb-' || lpad(g::text, 5, '0')`, `'scope-12962'`, `'gen-12962'`, alert, "TRUE", repoPayload, alert, 40),
		fmt.Sprintf(insertFacts, `'unscoped-' || g`, `'scope-12962'`, `'gen-12962'`, alert, "FALSE", `jsonb_build_object('package_id', 'pkg:npm/orphan')`, alert, 1),
		fmt.Sprintf(insertFacts, `'padded-live-' || g`, `'scope-12962'`, `'gen-12962'`, alert, "FALSE", `jsonb_build_object('repository_id', ' repo-00 ', 'package_id', 'pkg:npm/padded-live')`, alert, 1),
		fmt.Sprintf(insertFacts, `'padded-tomb-' || g`, `'scope-12962'`, `'gen-12962'`, alert, "TRUE", `jsonb_build_object('repository_id', ' repo-00 ', 'package_id', 'pkg:npm/padded-tomb')`, alert, 1),
		fmt.Sprintf(insertFacts, `'registry-' || g`, `'scope-12962'`, `'gen-12962'`, `'package_registry.package'`, "FALSE",
			`jsonb_build_object('package_id', 'pkg:npm/p1', 'repository_id', 'repo-01')`, `'package_registry.package'`, 1),
		fmt.Sprintf(insertFacts, `'noise-' || lpad(g::text, 6, '0')`, `'scope-12962'`, `'gen-12962'`, `'security_alert.code_scanning_alert'`, "FALSE",
			`jsonb_build_object('repository_id', 'repo-01', 'padding', repeat('x', 200))`, `'security_alert.code_scanning_alert'`, 20000),
		fmt.Sprintf(insertFacts, `'old-' || g`, `'scope-12962'`, `'gen-12962-old'`, alert, "FALSE", repoPayload, alert, 600),
		fmt.Sprintf(insertFacts, `'old-tomb-' || g`, `'scope-12962'`, `'gen-12962-old'`, alert, "TRUE", repoPayload, alert, 30),
		fmt.Sprintf(insertFacts, `'other-' || g`, `'scope-12962-other'`, `'gen-12962-other'`, alert, "FALSE", repoPayload, alert, 2400),
		fmt.Sprintf(insertFacts, `'other-tomb-' || g`, `'scope-12962-other'`, `'gen-12962-other'`, alert, "TRUE", repoPayload, alert, 60),
		`ANALYZE fact_records`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatalf("seed #12962 partition proof: %v\n%s", err, statement)
		}
	}
}

// restrictToSecurityAlertPartition mirrors the handler's partition filter for a
// partition that excludes unscoped alerts: repository alerts whose raw
// canonical (non-padded) repository_id is in the set, in input order.
func restrictToSecurityAlertPartition(envelopes []facts.Envelope, repoIDs []string) []facts.Envelope {
	var out []facts.Envelope
	for _, envelope := range envelopes {
		if envelope.FactKind != facts.SecurityAlertRepositoryAlertFactKind {
			continue
		}
		raw, ok := envelope.Payload["repository_id"]
		if !ok || raw == nil {
			continue
		}
		rawText := fmt.Sprint(raw)
		trimmed := strings.TrimSpace(rawText)
		if trimmed == "" || trimmed == "<nil>" || rawText != trimmed {
			continue
		}
		if slices.Contains(repoIDs, trimmed) {
			out = append(out, envelope)
		}
	}
	return out
}

func countTombstones(envelopes []facts.Envelope) int {
	count := 0
	for _, envelope := range envelopes {
		if envelope.IsTombstone {
			count++
		}
	}
	return count
}

func firstEnvelopeDiff(got, want []facts.Envelope) string {
	for i := range max(len(got), len(want)) {
		var g, w string
		if i < len(got) {
			g = got[i].FactID
		}
		if i < len(want) {
			w = want[i].FactID
		}
		if i >= len(got) || i >= len(want) || !reflect.DeepEqual(got[i], want[i]) {
			return fmt.Sprintf("at %d: got %q want %q", i, g, w)
		}
	}
	return "none"
}

// planUsesIndex matches a parent index name or its partition-leaf clone:
// after the fact_records LIST partition cutover a leaf-local index carries a
// _<family> suffix (fact_records_changed_since_tombstone_keys_idx_supply_chain)
// and a leaf primary key is fact_records_<family>_pkey.
func planUsesIndex(indexes map[string]bool, name string) bool {
	for index := range indexes {
		if index == name || strings.HasPrefix(index, name+"_") {
			return true
		}
		if name == "fact_records_pkey" && strings.HasPrefix(index, "fact_records_") && strings.HasSuffix(index, "_pkey") {
			return true
		}
	}
	return false
}

func sortedPlanIndexes(indexes map[string]bool) []string {
	out := make([]string, 0, len(indexes))
	for index := range indexes {
		out = append(out, index)
	}
	slices.Sort(out)
	return out
}

// explainSecurityAlertPartitionPlan runs EXPLAIN (ANALYZE, BUFFERS) on one
// pinned connection; force_generic_plan goes through PREPARE/EXECUTE so the
// generic plan the services reuse is the one measured.
func explainSecurityAlertPartitionPlan(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	mode string,
	query string,
	args []any,
) securityAlertPartitionProofPlan {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("pin explain connection: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("set plan_cache_mode: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
	literals := make([]string, len(args))
	for i, arg := range args {
		switch value := arg.(type) {
		case nil:
			literals[i] = "NULL"
		case int:
			literals[i] = fmt.Sprint(value)
		case []string:
			literals[i] = `'{"` + strings.Join(value, `","`) + `"}'`
		default:
			literals[i] = "'" + strings.ReplaceAll(fmt.Sprint(value), "'", "''") + "'"
		}
	}
	statement := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) " + query
	if mode == "force_generic_plan" {
		if _, err := conn.ExecContext(ctx, "PREPARE partition_proof AS "+query); err != nil {
			t.Fatalf("prepare partition proof: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE partition_proof") }()
		statement = "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE partition_proof(" + strings.Join(literals, ", ") + ")"
		args = nil
	}
	var raw []byte
	if err := conn.QueryRowContext(ctx, statement, args...).Scan(&raw); err != nil {
		t.Fatalf("explain (%s): %v", mode, err)
	}
	var docs []struct {
		Plan            map[string]any `json:"Plan"`
		ExecutionTimeMS float64        `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("decode explain JSON: %v\n%s", err, raw)
	}
	plan := securityAlertPartitionProofPlan{indexes: map[string]bool{}, execMS: docs[0].ExecutionTimeMS}
	if hit, ok := docs[0].Plan["Shared Hit Blocks"].(float64); ok {
		plan.buffers += int64(hit)
	}
	if read, ok := docs[0].Plan["Shared Read Blocks"].(float64); ok {
		plan.buffers += int64(read)
	}
	if rows, ok := docs[0].Plan["Actual Rows"].(float64); ok {
		plan.actualOut = int64(rows)
	}
	var walk func(node map[string]any, depth int)
	walk = func(node map[string]any, depth int) {
		plan.tree = append(plan.tree, fmt.Sprintf("%s%v %v rows=%v loops=%v hit=%v",
			strings.Repeat("  ", depth), node["Node Type"], node["Index Name"], node["Actual Rows"], node["Actual Loops"], node["Shared Hit Blocks"]))
		if index, ok := node["Index Name"].(string); ok {
			plan.indexes[index] = true
		}
		if nodeType, _ := node["Node Type"].(string); nodeType == "Seq Scan" {
			relation, _ := node["Relation Name"].(string)
			plan.seqScans = append(plan.seqScans, relation)
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				walk(childNode, depth+1)
			}
		}
	}
	walk(docs[0].Plan, 0)
	t.Logf("plan_cache_mode=%s plan:\n%s", mode, strings.Join(plan.tree, "\n"))
	return plan
}
