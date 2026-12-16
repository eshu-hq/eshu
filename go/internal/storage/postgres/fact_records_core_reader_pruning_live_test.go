// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var allEightFactRecordPartitions = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// TestFactRecordsCoreReaderPruningAndRetentionProbeLive proves #11944 Stage 2B
// PR4a part 1 on live PostgreSQL 18:
//   - generationRetentionKeyIndexesQuery accepts leaf-local fact_records key
//     indexes on the fact_records_code child partition via pg_inherits and
//     fails closed when either index is missing, invalid, unrelated, or on
//     a sibling partition only (fact_records_operations must not satisfy it);
//   - every updated core-only reader in facts_filtered.go,
//     generation_retention_sql.go, supply_chain_impact_winners_keyed_sql.go, and
//     advisory/rollup/sql_recompute.go achieves plan-time 1-of-8 (or exact
//     k-of-8 for multi-family ListFactsByKind) partition pruning on an
//     8-partition LIST (domain_family) fact_records table.
func TestFactRecordsCoreReaderPruningAndRetentionProbeLive(t *testing.T) {
	assertAllEightFactRecordPartitionsMatchesCanonical(t)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944 PR4a core-reader pruning and retention probe live proof")
	}

	db := postgresproof.OpenIsolatedSchema(t, dsn, "core_reader_pruning", setupCoreReaderPruningPartitionedSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)

	seedCoreReaderPruningCorpus(t, ctx, db)

	t.Run("retention_key_index_probe_partitioned", func(t *testing.T) {
		verifyRetentionProbeOnPartitionedFactRecords(t, ctx, db)
	})

	t.Run("facts_filtered_end_to_end_on_partitioned", func(t *testing.T) {
		store := NewFactStore(SQLDB{DB: db})
		codeFacts, err := store.ListFactsByKind(ctx, "scope:code", "gen:code:active", []string{"file", "content_entity"})
		if err != nil {
			t.Fatalf("ListFactsByKind(code) error = %v", err)
		}
		if len(codeFacts) != 2 {
			t.Fatalf("ListFactsByKind(code) len = %d, want 2", len(codeFacts))
		}
		entityFacts, err := store.ListFactsByKindAndPayloadValue(
			ctx, "scope:code", "gen:code:active", "content_entity", "repo_id", []string{"repo-1"},
		)
		if err != nil {
			t.Fatalf("ListFactsByKindAndPayloadValue(code) error = %v", err)
		}
		if len(entityFacts) != 1 || entityFacts[0].FactKind != "content_entity" {
			t.Fatalf("ListFactsByKindAndPayloadValue(code) = %+v, want 1 content_entity row", entityFacts)
		}
	})

	t.Run("explain_plan_time_partition_pruning", func(t *testing.T) {
		verifyCoreReaderPartitionPruningPlans(t, ctx, db)
	})
}

func setupCoreReaderPruningPartitionedSchema(ctx context.Context, db *sql.DB) error {
	ddl := []string{
		`CREATE TABLE ingestion_scopes (
			scope_id TEXT PRIMARY KEY, scope_kind TEXT NOT NULL, source_system TEXT NOT NULL,
			source_key TEXT NOT NULL, collector_kind TEXT NOT NULL DEFAULT 'unknown',
			partition_key TEXT NOT NULL DEFAULT '', active_generation_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL DEFAULT 'active', payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE scope_generations (
			generation_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			trigger_kind TEXT NOT NULL, observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL, activated_at TIMESTAMPTZ NULL, superseded_at TIMESTAMPTZ NULL,
			payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE TABLE fact_records (
			fact_id TEXT NOT NULL,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NOT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
	}
	for _, family := range allEightFactRecordPartitions {
		ddl = append(ddl, fmt.Sprintf(`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, family, family))
	}
	ddl = append(ddl,
		`CREATE INDEX fact_records_keyset_idx ON fact_records (scope_id, generation_id, observed_at ASC, fact_id ASC)`,
		`CREATE INDEX fact_records_content_entity_key_idx ON fact_records_code ((payload->>'repo_id'), (payload->>'entity_id')) WHERE fact_kind = 'content_entity' AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_file_key_idx ON fact_records_code ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_supply_chain_impact_winners_keyed_idx ON fact_records_reducer_derived ((payload->>'package_id'), (payload->>'repository_id'), (payload->>'subject_digest'), (COALESCE(NULLIF(payload->>'cve_id', ''), NULLIF(payload->>'advisory_id', ''), '')), (COALESCE(payload->>'advisory_id', '')), fact_id ASC) WHERE fact_kind = 'reducer_supply_chain_impact_finding' AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_vuln_advisory_key_active_idx ON fact_records_supply_chain ((UPPER(TRIM(COALESCE(NULLIF(TRIM(payload->>'cve_id'), ''), NULLIF(TRIM(payload->>'advisory_id'), ''), NULLIF(TRIM(payload->>'ghsa_id'), '')))))) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited') AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_vuln_ghsa_norm_active_idx ON fact_records_supply_chain ((UPPER(TRIM(COALESCE(NULLIF(TRIM(payload->>'advisory_id'), ''), NULLIF(TRIM(payload->>'ghsa_id'), ''), NULLIF(TRIM(payload->>'cve_id'), '')))))) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package') AND is_tombstone = FALSE AND LOWER(TRIM(payload->>'source')) = 'ghsa'`,
		`CREATE TABLE content_file_references (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, PRIMARY KEY (repo_id, relative_path))`,
		`CREATE TABLE content_entities (repo_id TEXT NOT NULL, entity_id TEXT NOT NULL, PRIMARY KEY (repo_id, entity_id))`,
		`CREATE TABLE content_files (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, PRIMARY KEY (repo_id, relative_path))`,
		`CREATE TABLE repository_content_coverage_summaries (repo_id TEXT PRIMARY KEY)`,
		`CREATE TABLE shared_projection_intents (generation_id TEXT NOT NULL)`,
		`CREATE INDEX shared_projection_intents_generation_idx ON shared_projection_intents (generation_id)`,
		`CREATE TABLE fact_work_items (work_item_id TEXT PRIMARY KEY, generation_id TEXT NOT NULL)`,
		`CREATE INDEX fact_work_items_generation_idx ON fact_work_items (generation_id)`,
		`CREATE TABLE supply_chain_impact_finding_supports (fact_id TEXT PRIMARY KEY, generation_id TEXT NOT NULL)`,
		`CREATE INDEX supply_chain_impact_finding_supports_generation_idx ON supply_chain_impact_finding_supports (generation_id)`,
		`CREATE TABLE relationship_reference_candidate_keys (scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, fact_id TEXT NOT NULL)`,
		`CREATE INDEX relationship_reference_candidate_keys_partition_idx ON relationship_reference_candidate_keys (scope_id, generation_id, fact_id)`,
		`CREATE TABLE package_manifest_consumption_keys (scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, fact_id TEXT NOT NULL)`,
		`CREATE INDEX package_manifest_consumption_keys_partition_idx ON package_manifest_consumption_keys (scope_id, generation_id, fact_id)`,
		`CREATE TABLE package_registry_identity_keys (scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, fact_id TEXT NOT NULL)`,
		`CREATE INDEX package_registry_identity_keys_partition_idx ON package_registry_identity_keys (scope_id, generation_id, fact_id)`,
		`CREATE TABLE security_alert_reconciliation_keys (scope_id TEXT NOT NULL, generation_id TEXT NOT NULL, fact_id TEXT NOT NULL)`,
		`CREATE INDEX security_alert_reconciliation_keys_partition_idx ON security_alert_reconciliation_keys (scope_id, generation_id, fact_id)`,
	)
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply partitioned pruning proof DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func seedCoreReaderPruningCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	now := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	seedScopeGen := func(scopeID, genID, status string, setActive bool) {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status)
			VALUES ($1, 'repository', 'git', $1, 'git', $1, NULL, $2, $2, 'active') ON CONFLICT (scope_id) DO NOTHING`,
			scopeID, now); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
			VALUES ($1, $2, 'synthetic', $3, $3, $4, $3)`,
			genID, scopeID, now, status); err != nil {
			t.Fatalf("seed generation %s: %v", genID, err)
		}
		if setActive {
			if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
				t.Fatalf("activate generation %s: %v", genID, err)
			}
		}
	}
	insertFact := func(factID, scopeID, genID, kind, family, payload string, offsetSec int) {
		obs := now.Add(time.Duration(offsetSec) * time.Second)
		if _, err := db.ExecContext(ctx, `
			INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, $2, $3, $4, $5, $1, 'test', $1, $6, $6, FALSE, $7::jsonb)`,
			factID, scopeID, genID, kind, family, obs, payload); err != nil {
			t.Fatalf("insert fact %s (%s/%s): %v", factID, family, kind, err)
		}
	}

	seedScopeGen("scope:code", "gen:code:old", "superseded", false)
	seedScopeGen("scope:code", "gen:code:active", "active", true)
	insertFact("fact:code:file:old", "scope:code", "gen:code:old", "file", string(facts.DomainFamilyCode), `{"repo_id":"repo-1","relative_path":"main.go"}`, 1)
	insertFact("fact:code:file:old-only", "scope:code", "gen:code:old", "file", string(facts.DomainFamilyCode), `{"repo_id":"repo-1","relative_path":"obsolete.go"}`, 2)
	insertFact("fact:code:entity:old-only", "scope:code", "gen:code:old", "content_entity", string(facts.DomainFamilyCode), `{"repo_id":"repo-1","entity_id":"ent-obsolete"}`, 3)
	insertFact("fact:code:file:active", "scope:code", "gen:code:active", "file", string(facts.DomainFamilyCode), `{"repo_id":"repo-1","relative_path":"main.go"}`, 4)
	insertFact("fact:code:entity:active", "scope:code", "gen:code:active", "content_entity", string(facts.DomainFamilyCode), `{"repo_id":"repo-1","entity_id":"ent-active"}`, 5)

	for _, stmt := range []string{
		`INSERT INTO content_file_references (repo_id, relative_path) VALUES ('repo-1', 'obsolete.go'), ('repo-1', 'main.go')`,
		`INSERT INTO content_files (repo_id, relative_path) VALUES ('repo-1', 'obsolete.go'), ('repo-1', 'main.go')`,
		`INSERT INTO content_entities (repo_id, entity_id) VALUES ('repo-1', 'ent-obsolete'), ('repo-1', 'ent-active')`,
		`INSERT INTO repository_content_coverage_summaries (repo_id) VALUES ('repo-1')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed content row %q: %v", stmt, err)
		}
	}

	seedScopeGen("scope:supply_chain", "gen:sc:active", "active", true)
	insertFact("fact:sc:cve:1", "scope:supply_chain", "gen:sc:active", "vulnerability.cve", string(facts.DomainFamilySupplyChain),
		`{"cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","ghsa_id":"GHSA-aaaa-bbbb-cccc","source":"ghsa","severity_label":"HIGH","cvss_score":"7.5","published_at":"2026-01-01T00:00:00Z","modified_at":"2026-01-02T00:00:00Z"}`, 10)
	insertFact("fact:sc:pkg:1", "scope:supply_chain", "gen:sc:active", "vulnerability.affected_package", string(facts.DomainFamilySupplyChain),
		`{"cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","ghsa_id":"GHSA-aaaa-bbbb-cccc","source":"ghsa","ecosystem":"go","package_id":"pkg:golang/example.com/mod","purl":"pkg:golang/example.com/mod"}`, 11)
	insertFact("fact:sc:kev:1", "scope:supply_chain", "gen:sc:active", "vulnerability.known_exploited", string(facts.DomainFamilySupplyChain),
		`{"cve_id":"CVE-2026-0001","source":"cisa_kev"}`, 12)

	seedScopeGen("scope:reducer", "gen:red:active", "active", true)
	seedScopeGen("operator:vulnerability_suppressions", "gen:op:active", "active", true)
	insertFact("fact:red:impact:1", "scope:reducer", "gen:red:active", "reducer_supply_chain_impact_finding", string(facts.DomainFamilyReducerDerived),
		`{"package_id":"pkg:golang/example.com/mod","repository_id":"repo-1","subject_digest":"","cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc"}`, 20)
	insertFact("fact:red:op:1", "operator:vulnerability_suppressions", "gen:op:active", "reducer_supply_chain_impact_finding", string(facts.DomainFamilyReducerDerived),
		`{"package_id":"","repository_id":"repo-1","subject_digest":"","cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","suppression_state":"suppressed"}`, 21)

	for i, s := range []struct {
		scopeID, genID, kind string
		family               facts.DomainFamily
	}{
		{"scope:code", "gen:code:active", "documentation_document", facts.DomainFamilyDocumentation},
		{"scope:cloud", "gen:cloud:active", "aws_resource", facts.DomainFamilyCloudInfra},
		{"scope:iam", "gen:iam:active", "aws_iam_principal", facts.DomainFamilyIdentitySecrets},
		{"scope:k8s", "gen:k8s:active", "kubernetes_live.service", facts.DomainFamilyKubernetesRuntime},
		{"scope:ops", "gen:ops:active", "incident.record", facts.DomainFamilyOperations},
	} {
		if s.scopeID != "scope:code" {
			seedScopeGen(s.scopeID, s.genID, "active", true)
		}
		insertFact(fmt.Sprintf("fact:%s:1", s.family), s.scopeID, s.genID, s.kind, string(s.family), `{"sample":true}`, 30+i)
	}

	if _, err := db.ExecContext(ctx, `ANALYZE fact_records, ingestion_scopes, scope_generations, content_file_references, content_entities, content_files`); err != nil {
		t.Fatalf("ANALYZE proof tables: %v", err)
	}
}

func queryUnavailableRetentionIndexes(t *testing.T, ctx context.Context, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, generationRetentionKeyIndexesQuery)
	if err != nil {
		t.Fatalf("generationRetentionKeyIndexesQuery: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var unavailable []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan unavailable index name: %v", err)
		}
		unavailable = append(unavailable, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate unavailable index names: %v", err)
	}
	slices.Sort(unavailable)
	return unavailable
}

func verifyRetentionProbeOnPartitionedFactRecords(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	const (
		recreateFileLeafIdx   = `CREATE INDEX fact_records_file_key_idx ON fact_records_code ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`
		recreateEntityLeafIdx = `CREATE INDEX fact_records_content_entity_key_idx ON fact_records_code ((payload->>'repo_id'), (payload->>'entity_id')) WHERE fact_kind = 'content_entity' AND is_tombstone = FALSE`
	)
	mustExec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}

	// 1. Happy path: leaf-local indexes on direct child partition fact_records_code pass.
	if got := queryUnavailableRetentionIndexes(t, ctx, db); len(got) != 0 {
		t.Fatalf("partitioned leaf-local indexes unavailable = %v, want empty", got)
	}

	// 2. Missing leaf-local file index fails closed.
	mustExec(`DROP INDEX fact_records_file_key_idx`)
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_file_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("dropped leaf index unavailable = %v, want %v", got, want)
	}

	// 3. Invalid leaf-local index (indisvalid = false from failed UNIQUE CONCURRENTLY build) fails closed.
	if _, err := db.ExecContext(ctx, `CREATE UNIQUE INDEX CONCURRENTLY fact_records_file_key_idx ON fact_records_code ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`); err == nil {
		t.Fatal("expected duplicate-key UNIQUE CONCURRENTLY build on fact_records_code to fail and leave indisvalid=false")
	}
	var isValid bool
	if err := db.QueryRowContext(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = to_regclass('fact_records_file_key_idx')`).Scan(&isValid); err != nil {
		t.Fatalf("check invalid index catalog entry: %v", err)
	}
	if isValid {
		t.Fatal("expected fact_records_file_key_idx to have indisvalid = false")
	}
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_file_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("invalid leaf index unavailable = %v, want %v", got, want)
	}

	// 4. Valid index with the expected name on an unrelated non-child table fails closed.
	mustExec(`DROP INDEX fact_records_file_key_idx`)
	mustExec(`CREATE TABLE unrelated_fact_records (fact_kind TEXT, is_tombstone BOOLEAN, payload JSONB)`)
	mustExec(`CREATE INDEX fact_records_file_key_idx ON unrelated_fact_records ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`)
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_file_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("unrelated-table index unavailable = %v, want %v", got, want)
	}

	// 5. Missing leaf-local content_entity index fails closed.
	mustExec(`DROP INDEX fact_records_file_key_idx`)
	mustExec(recreateFileLeafIdx)
	mustExec(`DROP INDEX fact_records_content_entity_key_idx`)
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_content_entity_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("dropped content_entity leaf index unavailable = %v, want %v", got, want)
	}

	// 6. Restoring leaf-local content_entity index passes cleanly again.
	mustExec(recreateEntityLeafIdx)
	if got := queryUnavailableRetentionIndexes(t, ctx, db); len(got) != 0 {
		t.Fatalf("restored partitioned leaf-local indexes unavailable = %v, want empty", got)
	}

	// 7. A valid same-named index on sibling fact_records_operations does not
	// satisfy the code-only probe: it must still report unavailable, or the
	// code-partition retention probes would seq-scan while the probe passes
	// (#12899 P2).
	mustExec(`DROP INDEX fact_records_file_key_idx`)
	mustExec(`CREATE INDEX fact_records_file_key_idx ON fact_records_operations ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`)
	var siblingValid bool
	var siblingTable string
	if err := db.QueryRowContext(ctx, `SELECT indisvalid, indrelid::regclass::text FROM pg_index WHERE indexrelid = to_regclass('fact_records_file_key_idx')`).Scan(&siblingValid, &siblingTable); err != nil {
		t.Fatalf("check sibling index catalog entry: %v", err)
	}
	if !siblingValid || !strings.HasSuffix(siblingTable, "fact_records_operations") {
		t.Fatalf("sibling index valid=%v on %s, want valid on fact_records_operations", siblingValid, siblingTable)
	}
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_file_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("sibling-partition index unavailable = %v, want %v", got, want)
	}

	// 8. Restoring the code-partition file index passes cleanly again.
	mustExec(`DROP INDEX fact_records_file_key_idx`)
	mustExec(recreateFileLeafIdx)
	if got := queryUnavailableRetentionIndexes(t, ctx, db); len(got) != 0 {
		t.Fatalf("restored code-partition file index unavailable = %v, want empty", got)
	}
}

func verifyCoreReaderPartitionPruningPlans(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	cursorTime := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	// forbidSeqScan proves an index path is eligible for every fact_records
	// access: with enable_seqscan off the planner still seq scans when none
	// exists, so a Seq Scan here is a missing-index bug, not a small-corpus
	// plan choice. It covers the facts_filtered and retention readers only.
	runExplain := func(name string, wantPartitions []string, forbidSeqScan bool, setup []string, query string, args ...any) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin tx: %v", err)
			}
			defer func() { _ = tx.Rollback() }()
			if forbidSeqScan {
				if _, err := tx.ExecContext(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
					t.Fatalf("disable seqscan for %s: %v", name, err)
				}
			}
			for _, stmt := range setup {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					t.Fatalf("setup %q: %v", stmt, err)
				}
			}
			var rawJSON []byte
			if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&rawJSON); err != nil {
				t.Fatalf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) %s: %v", name, err)
			}
			gotPartitions, execMS, sharedHits, seqScans, err := parseCoreReaderPruningPlan(rawJSON)
			if err != nil {
				t.Fatalf("parse EXPLAIN JSON for %s: %v\n%s", name, err, string(rawJSON))
			}
			wantSorted := slices.Clone(wantPartitions)
			slices.Sort(wantSorted)
			t.Logf("%s: partitions=%v (want %v) exec_ms=%.3f shared_hit_blocks=%d seq_scans=%v", name, gotPartitions, wantSorted, execMS, sharedHits, seqScans)
			if !slices.Equal(gotPartitions, wantSorted) {
				t.Fatalf("%s scanned fact_records partitions = %v, want exact plan-time pruned %v\nplan:\n%s", name, gotPartitions, wantSorted, string(rawJSON))
			}
			if forbidSeqScan && len(seqScans) != 0 {
				t.Fatalf("%s seq-scans fact_records relations %v with enable_seqscan=off: no index path is eligible\nplan:\n%s", name, seqScans, string(rawJSON))
			}
		})
	}

	// 1. facts_filtered.go readers
	runExplain("facts_filtered/listFactsByKind_single_family", []string{"fact_records_code"}, true, nil,
		listFactsByKindQuery, "scope:code", "gen:code:active", []string{"code"}, []string{"file", "content_entity"}, 500)
	runExplain("facts_filtered/listFactsByKindCursor_single_family", []string{"fact_records_code"}, true, nil,
		listFactsByKindCursorQuery, "scope:code", "gen:code:active", []string{"code"}, []string{"file"}, cursorTime, "fact:0", 500)
	runExplain("facts_filtered/listFactsByKind_multi_family_2_of_8", []string{"fact_records_code", "fact_records_documentation"}, true, nil,
		listFactsByKindQuery, "scope:code", "gen:code:active", []string{"code", "documentation"}, []string{"file", "documentation_document"}, 500)
	runExplain("facts_filtered/listFactsByKindAndPayloadValue", []string{"fact_records_code"}, true, nil,
		listFactsByKindAndPayloadValueQuery, "scope:code", "gen:code:active", "code", "content_entity", "repo_id", []string{"repo-1"}, 500)
	runExplain("facts_filtered/listFactsByKindAndPayloadValueCursor", []string{"fact_records_code"}, true, nil,
		listFactsByKindAndPayloadValueCursorQuery, "scope:code", "gen:code:active", "code", "content_entity", "repo_id", []string{"repo-1"}, cursorTime, "fact:0", 500)

	// 2. generation_retention_sql.go prune statements
	runExplain("generation_retention/pruneContentFileReferences", []string{"fact_records_code"}, true, nil,
		pruneContentFileReferencesForGenerationsQuery, []string{"gen:code:old"})
	runExplain("generation_retention/pruneContentEntities", []string{"fact_records_code"}, true, nil,
		pruneContentEntitiesForGenerationsQuery, []string{"gen:code:old"})
	runExplain("generation_retention/pruneContentFiles", []string{"fact_records_code"}, true, nil,
		pruneContentFilesForGenerationsQuery, []string{"gen:code:old"})

	// 3. supply_chain_impact_winners_keyed_sql.go statements
	winnersScopeSetup := []string{
		createWinnersKeyedConsumedSQL,
		`INSERT INTO winners_keyed_consumed (seq, kind, source, scope_id, generation_id, captured_at, dirty_version) VALUES (1, 'scope', 'test', 'scope:reducer', 'gen:red:active', now(), 1)`,
	}
	runExplain("winners_keyed/winnersScopeExpansionSelect", []string{"fact_records_reducer_derived"}, false, winnersScopeSetup, winnersScopeExpansionSelect(winnersKeyedConsumedTable))
	runExplain("winners_keyed/buildWinnersKeyedScopeIdents", []string{"fact_records_reducer_derived"}, false, winnersScopeSetup, buildWinnersKeyedScopeIdentsSQL)
	winnersIdentsSetup := []string{
		`CREATE TEMP TABLE winners_keyed_idents (package_id text, repository_id text, subject_digest text, c0 text, advisory_id text) ON COMMIT DROP`,
		`INSERT INTO winners_keyed_idents VALUES ('pkg:golang/example.com/mod', 'repo-1', '', 'CVE-2026-0001', 'GHSA-aaaa-bbbb-cccc')`,
	}
	runExplain("winners_keyed/buildWinnersKeyedNarrow", []string{"fact_records_reducer_derived"}, false, winnersIdentsSetup, buildWinnersKeyedNarrowSQL)
	winnersNarrowSetup := []string{
		createWinnersKeyedNarrowSQL,
		`INSERT INTO winners_keyed_narrow VALUES ('fact:red:impact:1', 'scope:reducer', 'gen:red:active')`,
	}
	runExplain("winners_keyed/buildWinnersKeyedActiveFacts", []string{"fact_records_reducer_derived"}, false, winnersNarrowSetup, buildWinnersKeyedActiveFactsSQL)
	winnersActiveSetup := append(slices.Clone(winnersNarrowSetup), buildWinnersKeyedActiveFactsSQL)
	runExplain("winners_keyed/addWinnersKeyedOperatorFacts", []string{"fact_records_reducer_derived"}, false, winnersActiveSetup, addWinnersKeyedOperatorFactsSQL)

	// 4. advisory/rollup/sql_recompute.go statements
	runExplain("advisory_rollup/RecomputeKeysQuery", []string{"fact_records_supply_chain"}, false, nil, rollup.RecomputeKeysQuery, []string{"CVE-2026-0001"})
	runExplain("advisory_rollup/FullSweepStreamQuery", []string{"fact_records_supply_chain"}, false, nil, rollup.FullSweepStreamQuery, "")
}

func parseCoreReaderPruningPlan(rawJSON []byte) (partitions []string, execMS float64, sharedHits int64, seqScans []string, err error) {
	var docs []map[string]any
	if err := json.Unmarshal(rawJSON, &docs); err != nil {
		return nil, 0, 0, nil, fmt.Errorf("unmarshal EXPLAIN JSON: %w", err)
	}
	if len(docs) == 0 {
		return nil, 0, 0, nil, fmt.Errorf("empty EXPLAIN JSON array")
	}
	if v, ok := docs[0]["Execution Time"].(float64); ok {
		execMS = v
	}
	seen := map[string]struct{}{}
	seqSeen := map[string]struct{}{}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if rel, ok := node["Relation Name"].(string); ok && strings.HasPrefix(rel, "fact_records") {
			seen[rel] = struct{}{}
			if nodeType, _ := node["Node Type"].(string); nodeType == "Seq Scan" {
				seqSeen[rel] = struct{}{}
			}
		}
		if hits, ok := node["Shared Hit Blocks"].(float64); ok && int64(hits) > sharedHits {
			sharedHits = int64(hits)
		}
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if m, ok := child.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	if root, ok := docs[0]["Plan"].(map[string]any); ok {
		if hits, ok := root["Shared Hit Blocks"].(float64); ok {
			sharedHits = int64(hits)
		}
		walk(root)
	}
	partitions = slices.Sorted(maps.Keys(seen))
	seqScans = slices.Sorted(maps.Keys(seqSeen))
	return partitions, execMS, sharedHits, seqScans, nil
}

func assertAllEightFactRecordPartitionsMatchesCanonical(t *testing.T) {
	t.Helper()
	distinct := make(map[string]struct{}, len(allEightFactRecordPartitions))
	for _, family := range facts.AllFactKindDomainFamilies() {
		distinct[string(family)] = struct{}{}
	}
	got := make([]string, 0, len(distinct))
	for family := range distinct {
		got = append(got, family)
	}
	slices.Sort(got)

	want := slices.Clone(allEightFactRecordPartitions)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("allEightFactRecordPartitions = %v does not match distinct facts.AllFactKindDomainFamilies() = %v", want, got)
	}
}
