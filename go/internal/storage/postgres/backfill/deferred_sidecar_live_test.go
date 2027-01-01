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

	"github.com/eshu-hq/eshu/go/internal/facts"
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

// TestDeferredScopedQueryLoadsStructuredArgoCDViaSidecarUnion is the live
// proof that a root-level Application or ApplicationSet file fact — no
// content_body, no artifact_type, v2 family predicate not true — still
// loads through the sidecar UNION ALL arm and DiscoverEvidence emits
// ARGOCD_APPLICATION_SOURCE.
func TestDeferredScopedQueryLoadsStructuredArgoCDViaSidecarUnion(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the structured ArgoCD sidecar load proof")
	}

	ctx := context.Background()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	schemaName := fmt.Sprintf("argocd_sidecar_proof_%d", time.Now().UnixNano())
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
	if err := installDeferredSidecarProofIndexes(ctx, db); err != nil {
		t.Fatalf("create proof partial indexes: %v", err)
	}

	const (
		scopeID      = "git-repository-scope:helm_argocd_platform"
		generationID = "gen-helm-argocd"
		sourceRepo   = "helm_argocd_platform"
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

	cases := []struct {
		name         string
		factID       string
		relativePath string
		payload      map[string]any
		wantKind     relationships.EvidenceKind
	}{
		{
			name:         "root application.yaml",
			factID:       "fact-argocd-application",
			relativePath: "application.yaml",
			payload: map[string]any{
				"repo_id":       sourceRepo,
				"relative_path": "application.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{
						map[string]any{
							"name":            "fixture-service",
							"source_repo":     "https://github.com/acme/deployable-source.git",
							"source_repos":    "https://github.com/acme/deployable-source.git",
							"source_path":     "chart",
							"source_revision": "v1.4.0",
							"dest_server":     "https://kubernetes.default.svc",
							"dest_namespace":  "fixture-service",
						},
					},
					"argocd_applicationsets": []any{},
				},
			},
			wantKind: relationships.EvidenceKindArgoCDAppSource,
		},
		{
			name:         "root applicationset.yaml",
			factID:       "fact-argocd-applicationset",
			relativePath: "applicationset.yaml",
			payload: map[string]any{
				"repo_id":       sourceRepo,
				"relative_path": "applicationset.yaml",
				"parsed_file_data": map[string]any{
					"argocd_applications": []any{},
					"argocd_applicationsets": []any{
						map[string]any{
							"name":                      "fixture-envs",
							"generator_source_repos":    "https://github.com/acme/deployable-config.git",
							"generator_source_paths":    "envs/*",
							"template_source_repos":     "https://github.com/acme/deployable-source.git",
							"template_source_paths":     "chart",
							"template_source_revisions": "v1.4.0",
						},
					},
				},
			},
			wantKind: relationships.EvidenceKindArgoCDApplicationSetDeploySource,
		},
	}

	for _, tc := range cases {
		payloadJSON, err := json.Marshal(tc.payload)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, $5::jsonb)`,
			tc.factID, scopeID, generationID, observedAt, payloadJSON); err != nil {
			t.Fatalf("seed %s file fact: %v", tc.name, err)
		}

		var familyMatch sql.NullBool
		predicateSQL := `SELECT (` + backfill.DeferredRelationshipFamilyCandidatePredicateSQL + `) FROM fact_records AS fact WHERE fact.fact_id = $1`
		if err := db.QueryRowContext(ctx, predicateSQL, tc.factID).Scan(&familyMatch); err != nil {
			t.Fatalf("evaluate family predicate for %s: %v", tc.name, err)
		}
		if familyMatch.Valid && familyMatch.Bool {
			t.Fatalf("%s unexpectedly matched the v2 family predicate; sidecar arm would not be isolated", tc.name)
		}

		referenceKey := relationships.CatalogReferenceTokenStream(string(payloadJSON))
		umApps := tc.relativePath == "application.yaml"
		umAppSets := tc.relativePath == "applicationset.yaml"
		if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_reference_candidate_keys
  (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, fact_kind, path_norm, um_argocd_applications, um_argocd_applicationsets)
VALUES ($1, $2, $3, $4, $5, 3, 'file', $6, $7, $8)`,
			tc.factID, scopeID, generationID, sourceRepo, referenceKey, tc.relativePath, umApps, umAppSets); err != nil {
			t.Fatalf("seed %s sidecar row: %v", tc.name, err)
		}
	}

	for i := 0; i < 2000; i++ {
		otherScope := fmt.Sprintf("git-repository-scope:other-%04d", i)
		otherGen := fmt.Sprintf("gen-other-%04d", i)
		otherFact := fmt.Sprintf("fact-other-%04d", i)
		if _, err := db.ExecContext(ctx,
			"INSERT INTO ingestion_scopes (scope_id, partition_key, active_generation_id) VALUES ($1, $2, $3)",
			otherScope, fmt.Sprintf("other-%04d", i), otherGen); err != nil {
			t.Fatalf("seed distractor scope: %v", err)
		}
		if _, err := db.ExecContext(ctx,
			"INSERT INTO scope_generations (generation_id, scope_id, ingested_at) VALUES ($1, $2, $3)",
			otherGen, otherScope, observedAt); err != nil {
			t.Fatalf("seed distractor generation: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
VALUES ($1, $2, $3, 'file', $1, 'git', $1, $4, $4, '{"repo_id":"other","relative_path":"README.md"}'::jsonb)`,
			otherFact, otherScope, otherGen, observedAt); err != nil {
			t.Fatalf("seed distractor fact: %v", err)
		}
		if _, err := db.ExecContext(ctx, `
INSERT INTO relationship_reference_candidate_keys
  (fact_id, scope_id, generation_id, source_repo_id, reference_key, keys_version, fact_kind, um_argocd_applications)
VALUES ($1, $2, $3, $4, '|distractor|', 3, 'file', TRUE)`,
			otherFact, otherScope, otherGen, fmt.Sprintf("other-%04d", i)); err != nil {
			t.Fatalf("seed distractor sidecar: %v", err)
		}
	}
	if _, err := db.ExecContext(ctx, "ANALYZE fact_records; ANALYZE relationship_reference_candidate_keys"); err != nil {
		t.Fatalf("analyze proof tables: %v", err)
	}

	catalog := []relationships.CatalogEntry{
		{RepoID: sourceRepo, Aliases: []string{sourceRepo}},
		{RepoID: targetRepo, Aliases: []string{targetRepo, "acme/deployable-source"}},
		{RepoID: "deployable-config", Aliases: []string{"deployable-config", "acme/deployable-config"}},
	}
	loaded := loadDeferredSidecarFacts(t, ctx, db, catalog, scopeID, generationID)
	if len(loaded) != 2 {
		t.Fatalf("deferred load = %d facts, want application.yaml and applicationset.yaml file facts", len(loaded))
	}
	evidence := relationships.DiscoverEvidence(loaded, catalog)
	var sawAppSource, sawAppSetDeploy bool
	for _, item := range evidence {
		if item.EvidenceKind == relationships.EvidenceKindArgoCDAppSource &&
			item.RelationshipType == relationships.RelDeploysFrom &&
			item.TargetRepoID == targetRepo {
			sawAppSource = true
		}
		if item.EvidenceKind == relationships.EvidenceKindArgoCDApplicationSetDeploySource &&
			item.RelationshipType == relationships.RelDeploysFrom {
			sawAppSetDeploy = true
		}
	}
	if !sawAppSource {
		t.Fatalf("DiscoverEvidence after deferred load = %#v, want ARGOCD_APPLICATION_SOURCE", evidence)
	}
	if !sawAppSetDeploy {
		t.Fatalf("DiscoverEvidence after deferred load = %#v, want ARGOCD_APPLICATIONSET_DEPLOY_SOURCE", evidence)
	}

	assertDeferredSidecarExplain(t, ctx, db, catalog, scopeID, generationID)
}

func installDeferredSidecarProofIndexes(ctx context.Context, db *sql.DB) error {
	familyPredicate := strings.ReplaceAll(backfill.DeferredRelationshipFamilyCandidatePredicateSQL, "fact.", "")
	stmts := []string{
		`CREATE INDEX relationship_reference_candidate_keys_unconditional_markers_idx
    ON relationship_reference_candidate_keys USING btree (scope_id, generation_id, fact_id)
    WHERE ((keys_version >= 2) AND (um_kind_application OR um_artifact_argocd OR um_argocd_applications OR um_argocd_applicationsets OR um_flux_git_repositories))`,
		`CREATE INDEX fact_records_relationship_family_scope_generation_idx_v2
    ON fact_records USING btree (scope_id, generation_id, observed_at, fact_id)
    WHERE ((fact_kind IN ('content', 'file', 'gcp_cloud_relationship')) AND ` + familyPredicate + `)`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func loadDeferredSidecarFacts(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	catalog []relationships.CatalogEntry,
	scopeID, generationID string,
) []facts.Envelope {
	t.Helper()
	args := deferredSidecarQueryArgs(t, catalog, scopeID, generationID)
	rows, err := db.QueryContext(ctx, backfill.ListDeferredScopedRelationshipFactRecordsQuery, args...)
	if err != nil {
		t.Fatalf("load deferred facts: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			t.Fatalf("scan deferred fact: %v", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate deferred facts: %v", err)
	}
	return loaded
}

func deferredSidecarQueryArgs(
	t *testing.T,
	catalog []relationships.CatalogEntry,
	scopeID, generationID string,
) []any {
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
	return []any{
		params.NonRepoIDLike,
		params.RepoIDValues,
		scopeID,
		generationID,
		regexParam,
		ownRepoID,
		backfill.DeferredRepoIDReferenceKeys(params.RepoIDValues, params.RepoIDReferenceKey),
		params.NonRepoIDRawAnchors,
	}
}

func assertDeferredSidecarExplain(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	catalog []relationships.CatalogEntry,
	scopeID, generationID string,
) {
	t.Helper()
	args := deferredSidecarQueryArgs(t, catalog, scopeID, generationID)
	planText := explainDeferredSidecarQuery(t, ctx, db, args)
	t.Logf("structured ArgoCD sidecar EXPLAIN:\n%s", planText)
	if err := assertNoUnfencedCandidateKeySeqScan(planText); err != nil {
		t.Fatalf("%v\n%s", err, planText)
	}
	if strings.Contains(planText, "Seq Scan on fact_records") || strings.Contains(planText, "Seq Scan on relationship_reference_candidate_keys") {
		t.Fatalf("default planner seq-scanned a hot table:\n%s", planText)
	}
	if !strings.Contains(planText, "fact_records_relationship_family_scope_generation_idx_v2") &&
		!strings.Contains(planText, "fact_records_scope_generation_idx") &&
		!strings.Contains(planText, "fact_records_pkey") {
		t.Fatalf("default plan did not use a fact_records index:\n%s", planText)
	}
	if !strings.Contains(planText, "relationship_reference_candidate_keys_unconditional_markers_idx") &&
		!strings.Contains(planText, "relationship_reference_candidate_keys_partition_idx") &&
		!strings.Contains(planText, "relationship_reference_candidate_keys_pkey") {
		t.Fatalf("default plan did not use a relationship_reference_candidate_keys index:\n%s", planText)
	}
}

func explainDeferredSidecarQuery(t *testing.T, ctx context.Context, db *sql.DB, args []any) string {
	t.Helper()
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
	return plan.String()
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
