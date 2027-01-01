// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13762 disposable PostgreSQL 18 proof that a YAML file fact whose v2 family predicate is not true still loads through the sidecar UNION ALL arm, matches a catalog repository, and returns from ListDeferredScopedRelationshipFactRecordsQuery; a repo-id-only catalog forces the match through relationship_family_payload_facts so dropping OR fact.admitted_by_sidecar fails the load; enrolled in the live-postgres-readiness runner; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/testfixtures"
)

// TestDeferredScopedQueryLoadsStructuredSaltViaSidecarUnion is the behavioral
// proof that a YAML file fact whose family predicate is not true still loads
// through the sidecar UNION ALL arm, matches a catalog repository, and
// returns from ListDeferredScopedRelationshipFactRecordsQuery.
func TestDeferredScopedQueryLoadsStructuredSaltViaSidecarUnion(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the structured Salt sidecar load proof")
	}

	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	schemaName := fmt.Sprintf("salt_sidecar_proof_%d", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	defer func() { _, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE") }()
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if _, err := db.ExecContext(ctx, testfixtures.DeferredPartitionProofSchemaSQL); err != nil {
		t.Fatalf("create proof tables: %v", err)
	}

	const (
		scopeID      = "git-repository-scope:salt-formulas"
		generationID = "gen-salt-formulas"
		factID       = "fact-salt-master"
		sourceRepo   = "salt-formulas"
		targetRepo   = "deployable-source"
	)
	observedAt := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx,
		"INSERT INTO ingestion_scopes (scope_id, partition_key, active_generation_id) VALUES ($1, $2, $3)",
		scopeID, sourceRepo, generationID); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		"INSERT INTO scope_generations (generation_id, scope_id, ingested_at) VALUES ($1, $2, $3)",
		generationID, scopeID, observedAt); err != nil {
		t.Fatalf("seed generation: %v", err)
	}

	payload := map[string]any{
		"repo_id":       sourceRepo,
		"relative_path": "salt/master.yaml",
		"parsed_file_data": map[string]any{
			"salt_gitfs_remotes": []any{
				map[string]any{
					"git_source": "https://github.com/acme/deployable-source.git",
					"name":       "https://github.com/acme/deployable-source.git",
				},
			},
		},
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb)`,
		factID, scopeID, generationID, observedAt, payloadJSON); err != nil {
		t.Fatalf("seed salt file fact: %v", err)
	}

	var familyMatch sql.NullBool
	predicateSQL := `SELECT (` + backfill.DeferredRelationshipFamilyCandidatePredicateSQL + `) FROM fact_records AS fact WHERE fact.fact_id = $1`
	if err := db.QueryRowContext(ctx, predicateSQL, factID).Scan(&familyMatch); err != nil {
		t.Fatalf("evaluate family predicate: %v", err)
	}
	if familyMatch.Valid && familyMatch.Bool {
		t.Fatal("structured Salt fixture unexpectedly matched the v2 family predicate; sidecar arm would not be isolated")
	}

	referenceKey := relationships.CatalogReferenceTokenStream(string(payloadJSON))
	if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_reference_candidate_keys
  (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, fact_kind, path_norm, salt_gitfs_nonempty)
VALUES ($1, $2, $3, $4, $5, 3, 'file', 'salt/master.yaml', TRUE)`,
		factID, scopeID, generationID, sourceRepo, referenceKey); err != nil {
		t.Fatalf("seed salt sidecar row: %v", err)
	}

	// Extra sidecar rows in other partitions make an unfenced seq scan
	// visible if the payload filter still probed the whole table.
	for i := 0; i < 200; i++ {
		otherScope := fmt.Sprintf("git-repository-scope:other-%03d", i)
		otherGen := fmt.Sprintf("gen-other-%03d", i)
		otherFact := fmt.Sprintf("fact-other-%03d", i)
		if _, err := db.ExecContext(ctx,
			"INSERT INTO ingestion_scopes (scope_id, partition_key, active_generation_id) VALUES ($1, $2, $3)",
			otherScope, fmt.Sprintf("other-%03d", i), otherGen); err != nil {
			t.Fatalf("seed distractor scope: %v", err)
		}
		if _, err := db.ExecContext(ctx,
			"INSERT INTO scope_generations (generation_id, scope_id, ingested_at) VALUES ($1, $2, $3)",
			otherGen, otherScope, observedAt); err != nil {
			t.Fatalf("seed distractor generation: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_reference_candidate_keys
  (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, fact_kind, salt_gitfs_nonempty)
VALUES ($1, $2, $3, $4, '|distractor|', 3, 'file', TRUE)`,
			otherFact, otherScope, otherGen, fmt.Sprintf("other-%03d", i)); err != nil {
			t.Fatalf("seed distractor sidecar: %v", err)
		}
	}
	if _, err := db.ExecContext(ctx, "ANALYZE fact_records; ANALYZE relationship_reference_candidate_keys"); err != nil {
		t.Fatalf("analyze proof tables: %v", err)
	}

	cases := []struct {
		name    string
		catalog []relationships.CatalogEntry
	}{
		{
			name: "alias catalog",
			catalog: []relationships.CatalogEntry{
				{RepoID: sourceRepo, Aliases: []string{sourceRepo}},
				{RepoID: targetRepo, Aliases: []string{targetRepo, "acme/deployable-source"}},
			},
		},
		{
			name: "repo-id-only catalog",
			catalog: []relationships.CatalogEntry{
				{RepoID: sourceRepo, Aliases: []string{sourceRepo}},
				{RepoID: targetRepo, Aliases: []string{targetRepo}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertDeferredSidecarLoad(t, ctx, db, tc.catalog, scopeID, generationID, factID)
		})
	}
}

func assertDeferredSidecarLoad(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	catalog []relationships.CatalogEntry,
	scopeID, generationID, factID string,
) {
	t.Helper()

	params, ok := backfill.BuildDeferredScopedFactQueryParams(catalog)
	if !ok {
		t.Fatal("catalog produced no deferred-query parameters")
	}
	ownRepoID := scopestore.RepoIDFromScopeID(scopeID)
	regex, regexOK := backfill.BuildDeferredRepoIDRegex([]string(params.RepoIDValues), ownRepoID)
	var regexParam sql.NullString
	if regexOK {
		regexParam = sql.NullString{String: regex, Valid: true}
	}
	args := []any{
		params.NonRepoIDLike,
		params.RepoIDValues,
		scopeID,
		generationID,
		regexParam,
		ownRepoID,
		backfill.DeferredRepoIDReferenceKeys(params.RepoIDValues, params.RepoIDReferenceKey),
		params.NonRepoIDRawAnchors,
	}

	rows, err := db.QueryContext(ctx, backfill.ListDeferredScopedRelationshipFactRecordsQuery, args...)
	if err != nil {
		t.Fatalf("load deferred facts: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var loaded []string
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			t.Fatalf("scan deferred fact: %v", scanErr)
		}
		loaded = append(loaded, envelope.FactID)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate deferred facts: %v", err)
	}
	if len(loaded) != 1 || loaded[0] != factID {
		t.Fatalf("deferred load = %v, want [%s] via sidecar UNION ALL", loaded, factID)
	}

	explainRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+backfill.ListDeferredScopedRelationshipFactRecordsQuery, args...)
	if err != nil {
		t.Fatalf("EXPLAIN deferred query: %v", err)
	}
	defer func() { _ = explainRows.Close() }()
	var plan strings.Builder
	for explainRows.Next() {
		var line string
		if err := explainRows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN: %v", err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := explainRows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN: %v", err)
	}
	planText := plan.String()
	t.Logf("structured Salt sidecar EXPLAIN:\n%s", planText)
	if err := assertNoUnfencedCandidateKeySeqScan(planText); err != nil {
		t.Fatalf("%v\n%s", err, planText)
	}
}

// assertNoUnfencedCandidateKeySeqScan fails when EXPLAIN shows a Seq Scan of
// relationship_reference_candidate_keys whose filter is missing the
// (scope_id, generation_id) partition fence. A small-table Seq Scan that still
// applies that fence is acceptable; an unfenced hashed SubPlan is not.
func assertNoUnfencedCandidateKeySeqScan(planText string) error {
	lines := strings.Split(planText, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "Seq Scan on relationship_reference_candidate_keys") {
			continue
		}
		filter := ""
		for j := i + 1; j < len(lines) && j <= i+4; j++ {
			if strings.Contains(lines[j], "Filter:") {
				filter = lines[j]
				break
			}
			if strings.Contains(lines[j], "Seq Scan") || strings.Contains(lines[j], "Index Scan") || strings.Contains(lines[j], "CTE ") {
				break
			}
		}
		if !strings.Contains(filter, "scope_id") || !strings.Contains(filter, "generation_id") {
			return fmt.Errorf("unfenced Seq Scan on relationship_reference_candidate_keys: %s / %s", strings.TrimSpace(line), strings.TrimSpace(filter))
		}
	}
	return nil
}
