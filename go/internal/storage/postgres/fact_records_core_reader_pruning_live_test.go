// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

var allEightFactRecordPartitions = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

// TestFactRecordsCoreReaderPruningAndRetentionProbeLive proves on live
// PostgreSQL 18 (#11944 / #12923):
//   - generationRetentionKeyIndexesQuery accepts leaf-local fact_records key
//     indexes on the fact_records_code child partition via pg_inherits and
//     fails closed when either index is missing, invalid, unrelated, or on
//     a sibling partition only (fact_records_operations must not satisfy it);
//   - on post-524 LIST-partitioned fact_records (domain_family NOT NULL),
//     advisory/rollup (RecomputeKeysQuery and FullSweepStreamQuery, whose
//     shared GHSANewestCopyCTE prunes to domain_family = 'supply_chain')
//     returns active supply_chain advisory rows with KEV enrichment intact;
//   - facts_filtered now prunes to real partitioned families (#13040);
//     the remaining unpruned core readers (generation_retention and
//     supply_chain_impact_winners_keyed) continue to read rows whose
//     domain_family IS NULL identically and never prune content retained by
//     such a row.
func TestFactRecordsCoreReaderPruningAndRetentionProbeLive(t *testing.T) {
	assertAllEightFactRecordPartitionsMatchesCanonical(t)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11944/#12923 core-reader and retention probe live proof")
	}

	t.Run("retention_key_index_probe_partitioned", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "core_reader_probe", setupCoreReaderPruningPartitionedSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		seedCoreReaderPartitionedCorpus(t, ctx, db)
		verifyRetentionProbeOnPartitionedFactRecords(t, ctx, db)
		verifyPartitionedAdvisoryRollupReads(t, ctx, db)
		verify13040PartitionedPruningAndParityLive(t, ctx, db)
	})

	t.Run("core_readers_preserve_null_domain_family_rows", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "core_reader_null_df", setupCoreReaderUnpartitionedNullableSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		verifyCoreReadersPreserveNullDomainFamilyRows(t, ctx, db)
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
		`CREATE INDEX fact_records_content_entity_key_idx ON fact_records_code ((payload->>'repo_id'), (payload->>'entity_id')) WHERE fact_kind = 'content_entity' AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_file_key_idx ON fact_records_code ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`,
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
			return fmt.Errorf("apply partitioned probe DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func seedCoreReaderPartitionedCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status) VALUES ('scope:code', 'repository', 'git', 'scope:code', 'git', 'scope:code', NULL, '%s', '%s', 'active')`, now.Format(time.RFC3339), now.Format(time.RFC3339)),
		fmt.Sprintf(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ('gen:code:old', 'scope:code', 'synthetic', '%s', '%s', 'superseded', '%s'), ('gen:code:active', 'scope:code', 'synthetic', '%s', '%s', 'active', '%s')`, now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339)),
		fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES ('fact:code:file:old', 'scope:code', 'gen:code:old', 'file', 'code', 'f1', 'test', 'f1', '%s', '%s', FALSE, '{"repo_id":"repo-1","relative_path":"main.go"}'::jsonb), ('fact:code:file:active', 'scope:code', 'gen:code:active', 'file', 'code', 'f2', 'test', 'f2', '%s', '%s', FALSE, '{"repo_id":"repo-1","relative_path":"main.go"}'::jsonb)`, now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339)),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed partitioned probe row: %v", err)
		}
	}
}

func setupCoreReaderUnpartitionedNullableSchema(ctx context.Context, db *sql.DB) error {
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
			fact_id TEXT PRIMARY KEY,
			scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
			generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
			fact_kind TEXT NOT NULL, domain_family TEXT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
		`CREATE INDEX fact_records_scope_generation_keyset_idx ON fact_records (scope_id, generation_id, observed_at ASC, fact_id ASC)`,
		`CREATE INDEX fact_records_content_entity_key_idx ON fact_records ((payload->>'repo_id'), (payload->>'entity_id')) WHERE fact_kind = 'content_entity' AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_file_key_idx ON fact_records ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`,
		`CREATE TABLE content_file_references (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, PRIMARY KEY (repo_id, relative_path))`,
		`CREATE TABLE content_entities (repo_id TEXT NOT NULL, entity_id TEXT NOT NULL, PRIMARY KEY (repo_id, entity_id))`,
		`CREATE TABLE content_files (repo_id TEXT NOT NULL, relative_path TEXT NOT NULL, PRIMARY KEY (repo_id, relative_path))`,
		`CREATE TABLE repository_content_coverage_summaries (repo_id TEXT PRIMARY KEY)`,
	}
	for _, stmt := range ddl {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply unpartitioned nullable proof DDL %q: %w", stmt, err)
		}
	}
	return nil
}

func verifyCoreReadersPreserveNullDomainFamilyRows(t *testing.T, ctx context.Context, db *sql.DB) {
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
	insertFact := func(factID, scopeID, genID, kind string, family sql.NullString, payload string, offsetSec int) {
		obs := now.Add(time.Duration(offsetSec) * time.Second)
		if _, err := db.ExecContext(ctx, `
			INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
			VALUES ($1, $2, $3, $4, $5, $1, 'test', $1, $6, $6, FALSE, $7::jsonb)`,
			factID, scopeID, genID, kind, family, obs, payload); err != nil {
			t.Fatalf("insert fact %s: %v", factID, err)
		}
	}
	nullFamily := sql.NullString{}
	codeFamily := sql.NullString{String: string(facts.DomainFamilyCode), Valid: true}

	// Superseded gen:code:old has domain_family='code', superseded gen:code:old-null has NULL,
	// and active gen:code:active retains domain_family IS NULL so section 2 still proves
	// generation_retention never prunes content retained by an active NULL-family row.
	// Section 1 seeds a dedicated partitioned scope (scope:code:partitioned) with real
	// domain_family='code' rows because facts_filtered now prunes on domain_family (#13040).
	seedScopeGen("scope:code", "gen:code:old", "superseded", false)
	seedScopeGen("scope:code", "gen:code:old-null", "superseded", false)
	seedScopeGen("scope:code", "gen:code:active", "active", true)
	seedScopeGen("scope:code:partitioned", "gen:code:partitioned:active", "active", true)
	insertFact("fact:code:file:old", "scope:code", "gen:code:old", "file", codeFamily, `{"repo_id":"repo-1","relative_path":"main.go"}`, 1)
	insertFact("fact:code:file:old-only", "scope:code", "gen:code:old", "file", codeFamily, `{"repo_id":"repo-1","relative_path":"obsolete.go"}`, 2)
	insertFact("fact:code:file:old-null-only", "scope:code", "gen:code:old-null", "file", nullFamily, `{"repo_id":"repo-1","relative_path":"obsolete-null.go"}`, 2)
	insertFact("fact:code:entity:old", "scope:code", "gen:code:old", "content_entity", codeFamily, `{"repo_id":"repo-1","entity_id":"ent-active"}`, 3)
	insertFact("fact:code:entity:old-only", "scope:code", "gen:code:old", "content_entity", codeFamily, `{"repo_id":"repo-1","entity_id":"ent-obsolete"}`, 4)
	insertFact("fact:code:entity:old-null-only", "scope:code", "gen:code:old-null", "content_entity", nullFamily, `{"repo_id":"repo-1","entity_id":"ent-obsolete-null"}`, 4)
	insertFact("fact:code:file:active-null", "scope:code", "gen:code:active", "file", nullFamily, `{"repo_id":"repo-1","relative_path":"main.go"}`, 5)
	insertFact("fact:code:entity:active-null", "scope:code", "gen:code:active", "content_entity", nullFamily, `{"repo_id":"repo-1","entity_id":"ent-active"}`, 6)
	insertFact("fact:code:file:active", "scope:code:partitioned", "gen:code:partitioned:active", "file", codeFamily, `{"repo_id":"repo-2","relative_path":"main.go"}`, 5)
	insertFact("fact:code:entity:active", "scope:code:partitioned", "gen:code:partitioned:active", "content_entity", codeFamily, `{"repo_id":"repo-2","entity_id":"ent-active"}`, 6)

	for _, stmt := range []string{
		`INSERT INTO content_file_references (repo_id, relative_path) VALUES ('repo-1', 'obsolete.go'), ('repo-1', 'obsolete-null.go'), ('repo-1', 'main.go')`,
		`INSERT INTO content_files (repo_id, relative_path) VALUES ('repo-1', 'obsolete.go'), ('repo-1', 'obsolete-null.go'), ('repo-1', 'main.go')`,
		`INSERT INTO content_entities (repo_id, entity_id) VALUES ('repo-1', 'ent-obsolete'), ('repo-1', 'ent-obsolete-null'), ('repo-1', 'ent-active')`,
		`INSERT INTO repository_content_coverage_summaries (repo_id) VALUES ('repo-1')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed content row %q: %v", stmt, err)
		}
	}

	// 1. facts_filtered two-phase (ordered keys + PK hydration), payload-value, and protected-snapshot readers must return real partitioned-family rows.
	for _, protected := range []bool{false, true} {
		store := NewFactStore(SQLDB{DB: db})
		store.impactStaticSnapshot = protected
		gotKind, err := store.ListFactsByKind(ctx, "scope:code:partitioned", "gen:code:partitioned:active", []string{"file", "content_entity"})
		if err != nil || len(gotKind) != 2 || gotKind[0].FactID != "fact:code:file:active" || gotKind[1].FactID != "fact:code:entity:active" {
			t.Fatalf("ListFactsByKind(protected=%v) = %+v err=%v, want [fact:code:file:active, fact:code:entity:active]", protected, gotKind, err)
		}
		families := domainFamiliesForFactKinds([]string{"file", "content_entity"})
		gotHydrated, err := store.hydrateFactsByIDs(ctx, []string{gotKind[1].FactID}, "scope:code:partitioned", "gen:code:partitioned:active", families)
		if err != nil || len(gotHydrated) != 1 || gotHydrated[0].FactID != "fact:code:entity:active" {
			t.Fatalf("hydrateFactsByIDs(protected=%v) = %+v err=%v, want [fact:code:entity:active]", protected, gotHydrated, err)
		}
		gotPayload, err := store.ListFactsByKindAndPayloadValue(ctx, "scope:code:partitioned", "gen:code:partitioned:active", "content_entity", "repo_id", []string{"repo-2"})
		if err != nil || len(gotPayload) != 1 || gotPayload[0].FactID != "fact:code:entity:active" {
			t.Fatalf("ListFactsByKindAndPayloadValue(protected=%v) = %+v err=%v, want [fact:code:entity:active]", protected, gotPayload, err)
		}
		beforeObs := now
		gotPayloadCursor, err := store.listFactsByKindAndPayloadValuePage(ctx, "scope:code:partitioned", "gen:code:partitioned:active", "content_entity", "repo_id", []string{"repo-2"}, &beforeObs, "", domainFamiliesForFactKinds([]string{"content_entity"}))
		if err != nil || len(gotPayloadCursor) != 1 || gotPayloadCursor[0].FactID != "fact:code:entity:active" {
			t.Fatalf("listFactsByKindAndPayloadValuePage cursor(protected=%v) = %+v err=%v, want [fact:code:entity:active]", protected, gotPayloadCursor, err)
		}
	}

	// 2. generation_retention must prune both superseded code and superseded NULL generations while preserving active NULL retained content.
	for _, tc := range []struct {
		name, pruneSQL, checkSQL, wantSurviving string
	}{
		{"content_file_references", pruneContentFileReferencesForGenerationsQuery, `SELECT relative_path FROM content_file_references ORDER BY relative_path`, "main.go"},
		{"content_files", pruneContentFilesForGenerationsQuery, `SELECT relative_path FROM content_files ORDER BY relative_path`, "main.go"},
		{"content_entities", pruneContentEntitiesForGenerationsQuery, `SELECT entity_id FROM content_entities ORDER BY entity_id`, "ent-active"},
	} {
		if _, err := db.ExecContext(ctx, tc.pruneSQL, []string{"gen:code:old", "gen:code:old-null"}); err != nil {
			t.Fatalf("exec %s prune: %v", tc.name, err)
		}
		rows, err := db.QueryContext(ctx, tc.checkSQL)
		if err != nil {
			t.Fatalf("query surviving %s: %v", tc.name, err)
		}
		var surviving []string
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatalf("scan surviving %s: %v", tc.name, err)
			}
			surviving = append(surviving, v)
		}
		_ = rows.Close()
		if !slices.Equal(surviving, []string{tc.wantSurviving}) {
			t.Fatalf("%s surviving after pruning gen:code:old = %v, want [%s] (NULL domain_family retained row must not be deleted)", tc.name, surviving, tc.wantSurviving)
		}
	}

	// 3. advisory/rollup migrated to post-524 domain_family = 'supply_chain'
	// pruning in GHSANewestCopyCTE (byte-pinned to advisoryGHSANewestCopyCTE;
	// post-524 ApplyBootstrap and /readyz fail closed on pre-cutover schemas,
	// matching TestNoPrematureDomainFamilyReaderFiltersWhileDeferred) and is
	// verified against partitioned fact_records in verifyPartitionedAdvisoryRollupReads.

	// 4. supply_chain_impact_winners_keyed legacy statements must read NULL domain_family findings.
	seedScopeGen("scope:reducer", "gen:red:active", "active", true)
	seedScopeGen("operator:vulnerability_suppressions", "gen:op:active", "active", true)
	insertFact("fact:red:impact:null", "scope:reducer", "gen:red:active", "reducer_supply_chain_impact_finding", nullFamily,
		`{"package_id":"pkg:golang/example.com/mod","repository_id":"repo-1","subject_digest":"","cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc"}`, 20)
	insertFact("fact:red:op:null", "operator:vulnerability_suppressions", "gen:op:active", "reducer_supply_chain_impact_finding", nullFamily,
		`{"package_id":"","repository_id":"repo-1","subject_digest":"","cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","suppression_state":"suppressed"}`, 21)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin winners tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		createWinnersKeyedConsumedSQL,
		`INSERT INTO winners_keyed_consumed (seq, kind, source, scope_id, generation_id, captured_at, dirty_version) VALUES (1, 'scope', 'test', 'scope:reducer', 'gen:red:active', now(), 1)`,
		buildWinnersKeyedScopeIdentsSQL,
		`CREATE TEMP TABLE winners_keyed_idents (package_id text, repository_id text, subject_digest text, c0 text, advisory_id text) ON COMMIT DROP`,
		`INSERT INTO winners_keyed_idents SELECT package_id, repository_id, subject_digest, c0, advisory_id FROM winners_keyed_scope_idents`,
		buildWinnersKeyedNarrowSQL,
		buildWinnersKeyedActiveFactsSQL,
		addWinnersKeyedOperatorFactsSQL,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("winners keyed stmt failed: %v", err)
		}
	}
	var activeCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM winners_keyed_active_facts`).Scan(&activeCount); err != nil {
		t.Fatalf("count winners_keyed_active_facts: %v", err)
	}
	if activeCount != 2 {
		t.Fatalf("winners_keyed_active_facts count = %d, want 2 (both finding + operator suppression have NULL domain_family)", activeCount)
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

	if got := queryUnavailableRetentionIndexes(t, ctx, db); len(got) != 0 {
		t.Fatalf("partitioned leaf-local indexes unavailable = %v, want empty", got)
	}

	mustExec(`DROP INDEX fact_records_file_key_idx`)
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_file_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("dropped leaf index unavailable = %v, want %v", got, want)
	}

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

	mustExec(`DROP INDEX fact_records_file_key_idx`)
	mustExec(`CREATE TABLE unrelated_fact_records (fact_kind TEXT, is_tombstone BOOLEAN, payload JSONB)`)
	mustExec(`CREATE INDEX fact_records_file_key_idx ON unrelated_fact_records ((payload->>'repo_id'), (payload->>'relative_path')) WHERE fact_kind = 'file' AND is_tombstone = FALSE`)
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_file_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("unrelated-table index unavailable = %v, want %v", got, want)
	}

	mustExec(`DROP INDEX fact_records_file_key_idx`)
	mustExec(recreateFileLeafIdx)
	mustExec(`DROP INDEX fact_records_content_entity_key_idx`)
	if got, want := queryUnavailableRetentionIndexes(t, ctx, db), []string{"fact_records_content_entity_key_idx"}; !slices.Equal(got, want) {
		t.Fatalf("dropped content_entity leaf index unavailable = %v, want %v", got, want)
	}

	mustExec(recreateEntityLeafIdx)
	if got := queryUnavailableRetentionIndexes(t, ctx, db); len(got) != 0 {
		t.Fatalf("restored partitioned leaf-local indexes unavailable = %v, want empty", got)
	}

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

	mustExec(`DROP INDEX fact_records_file_key_idx`)
	mustExec(recreateFileLeafIdx)
	if got := queryUnavailableRetentionIndexes(t, ctx, db); len(got) != 0 {
		t.Fatalf("restored code-partition file index unavailable = %v, want empty", got)
	}
}

func verifyPartitionedAdvisoryRollupReads(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	now := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	ts := now.Format(time.RFC3339)
	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, active_generation_id, observed_at, ingested_at, status) VALUES ('scope:supply_chain', 'repository', 'git', 'scope:supply_chain', 'git', 'scope:supply_chain', NULL, '%s', '%s', 'active')`, ts, ts),
		fmt.Sprintf(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at) VALUES ('gen:sc:active', 'scope:supply_chain', 'synthetic', '%s', '%s', 'active', '%s')`, ts, ts, ts),
		`UPDATE ingestion_scopes SET active_generation_id = 'gen:sc:active' WHERE scope_id = 'scope:supply_chain'`,
		fmt.Sprintf(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload) VALUES
			('fact:sc:cve', 'scope:supply_chain', 'gen:sc:active', 'vulnerability.cve', 'supply_chain', 'fact:sc:cve', 'test', 'fact:sc:cve', '%s', '%s', FALSE, '{"cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","ghsa_id":"GHSA-aaaa-bbbb-cccc","source":"ghsa","severity_label":"HIGH","cvss_score":"7.5","published_at":"2026-01-01T00:00:00Z","modified_at":"2026-01-02T00:00:00Z"}'::jsonb),
			('fact:sc:pkg', 'scope:supply_chain', 'gen:sc:active', 'vulnerability.affected_package', 'supply_chain', 'fact:sc:pkg', 'test', 'fact:sc:pkg', '%s', '%s', FALSE, '{"cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","ghsa_id":"GHSA-aaaa-bbbb-cccc","source":"ghsa","ecosystem":"go","package_id":"pkg:golang/example.com/mod","purl":"pkg:golang/example.com/mod"}'::jsonb),
			('fact:sc:kev', 'scope:supply_chain', 'gen:sc:active', 'vulnerability.known_exploited', 'supply_chain', 'fact:sc:kev', 'test', 'fact:sc:kev', '%s', '%s', FALSE, '{"cve_id":"CVE-2026-0001","source":"cisa_kev"}'::jsonb)`,
			ts, ts, ts, ts, ts, ts),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed partitioned advisory rollup row: %v", err)
		}
	}

	for _, tc := range []struct {
		name, query string
		arg         any
	}{
		{"advisory_rollup/RecomputeKeysQuery", rollup.RecomputeKeysQuery, []string{"CVE-2026-0001"}},
		{"advisory_rollup/FullSweepStreamQuery", rollup.FullSweepStreamQuery, ""},
	} {
		rows, err := db.QueryContext(ctx, tc.query, tc.arg)
		if err != nil {
			t.Fatalf("%s error = %v", tc.name, err)
		}
		count := 0
		var gotKEV bool
		for rows.Next() {
			var (
				advKey, sev, cve, ghsa               string
				cvss, pubAt                          sql.NullString
				sources, ecos, pkgs, pkgToks, scopes array.StringArray
			)
			if err := rows.Scan(&advKey, &cvss, &sev, &cve, &ghsa, &pubAt, &sources, &ecos, &pkgs, &gotKEV, &pkgToks, &scopes); err != nil {
				t.Fatalf("%s scan error = %v", tc.name, err)
			}
			count++
		}
		_ = rows.Close()
		if count != 1 || !gotKEV {
			t.Fatalf("%s returned count=%d kev=%v on partitioned fact_records, want count=1 kev=true", tc.name, count, gotKEV)
		}
	}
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
