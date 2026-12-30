// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// retentionPlanAllowedFactIndexes are the only fact_records access paths the
// retention statements may use (#7279): the (scope_id, generation_id) prefix
// indexes that enumerate candidate facts, and the two key indexes that probe
// for retained holders. Anything else (a Seq Scan, or a skip scan over an
// unrelated index) is a pass over the table whose cost grows with it. Since the
// domain_family partition cutover a plan names partition leaves, so the guard
// matches each plan index by its root parent (retentionPlanRoots), never by a
// leaf-name pattern.
var retentionPlanAllowedFactIndexes = []string{
	"fact_records_scope_generation_idx",
	"fact_records_scope_generation_keyset_idx",
	"fact_records_collector_status_active_idx",
	"fact_records_content_entity_key_idx",
	"fact_records_file_key_idx",
}

// retentionPlanStatements are the statements the scope lock is held across,
// with the key index each must probe.
var retentionPlanStatements = []retentionStatement{
	{"row_counts", generationRetentionRowCountsQuery, []string{"fact_records_content_entity_key_idx", "fact_records_file_key_idx"}},
	{"prune_refs", pruneContentFileReferencesForGenerationsQuery, []string{"fact_records_file_key_idx"}},
	{"prune_entities", pruneContentEntitiesForGenerationsQuery, []string{"fact_records_content_entity_key_idx"}},
	{"prune_files", pruneContentFilesForGenerationsQuery, []string{"fact_records_file_key_idx"}},
}

// TestGenerationRetentionProbePlansStayOnKeyIndexesLive fails when a retention
// statement's plan reads fact_records by any path whose cost grows with the
// table, under the two conditions that broke earlier shapes: no planner
// statistics at all (a freshly bulk-loaded database) and a forced generic plan
// (what a prepared statement settles on). Then it drops a key index inside a
// rolled-back transaction and requires the same check to fail, so the guard is
// proven able to see a plan that lost its probe.
func TestGenerationRetentionProbePlansStayOnKeyIndexesLive(t *testing.T) {
	database, ctx := openGenerationRetentionMigratedSchema(t)
	disableRetentionProbeAutovacuum(t, ctx, database)
	corpus := retentionProbeCorpus{prefix: "p", scopes: 8, superseded: 5, entities: 400, files: 80, filler: 100, old: true}
	seedRetentionProbeCorpus(t, ctx, database, corpus)
	seedRetentionProbeNonCodePartitions(t, ctx, database, corpus)
	candidates := retentionProbeCandidates(corpus, 3)
	roots := retentionPlanRoots(t, ctx, database)

	check := func(t *testing.T, condition string, explain func(string) []byte) {
		t.Helper()
		for _, statement := range retentionPlanStatements {
			plan := explain(statement.sql)
			if violations := retentionPlanViolations(t, plan, statement.required, roots); len(violations) > 0 {
				t.Errorf("%s %s plan leaves the key probe: %s\n%s", condition, statement.name, strings.Join(violations, "; "), plan)
			}
		}
	}
	t.Run("cold-custom", func(t *testing.T) {
		check(t, "cold custom", func(statement string) []byte {
			return explainRetentionCustom(t, ctx, database, statement, candidates)
		})
	})
	t.Run("cold-generic", func(t *testing.T) {
		check(t, "cold generic", func(statement string) []byte {
			return explainRetentionGeneric(t, ctx, database, statement, candidates)
		})
	})
	analyzeRetentionProbeTables(t, ctx, database)
	t.Run("analyzed-generic", func(t *testing.T) {
		check(t, "analyzed generic", func(statement string) []byte {
			return explainRetentionGeneric(t, ctx, database, statement, candidates)
		})
	})
	t.Run("seeded-red-missing-key-index", func(t *testing.T) {
		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("open connection: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, "BEGIN; DROP INDEX fact_records_content_entity_key_idx"); err != nil {
			t.Fatalf("drop key index: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()
		var plan []byte
		if err := conn.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) "+pruneContentEntitiesForGenerationsQuery, candidates).Scan(&plan); err != nil {
			t.Fatalf("explain without key index: %v", err)
		}
		if violations := retentionPlanViolations(t, plan, []string{"fact_records_content_entity_key_idx"}, roots); len(violations) == 0 {
			t.Fatalf("plan guard accepted an entity prune with no key index:\n%s", plan)
		}
	})
	t.Run("seeded-red-partition-seq-scan", func(t *testing.T) {
		// Plans name partition leaves, never fact_records itself, so a Seq Scan
		// check keyed on the parent name alone could not fire.
		conn, err := database.Conn(ctx)
		if err != nil {
			t.Fatalf("open connection: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, "BEGIN; SET LOCAL enable_indexscan = off; SET LOCAL enable_bitmapscan = off; SET LOCAL enable_indexonlyscan = off"); err != nil {
			t.Fatalf("disable index paths: %v", err)
		}
		defer func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK") }()
		var plan []byte
		if err := conn.QueryRowContext(ctx, "EXPLAIN (FORMAT JSON) "+pruneContentFilesForGenerationsQuery, candidates).Scan(&plan); err != nil {
			t.Fatalf("explain with index paths off: %v", err)
		}
		violations := retentionPlanViolations(t, plan, []string{"fact_records_file_key_idx"}, roots)
		if !slices.ContainsFunc(violations, func(v string) bool { return strings.HasPrefix(v, "Seq Scan on fact_records_") }) {
			t.Fatalf("plan guard missed a Seq Scan on a fact_records partition: %v\n%s", violations, plan)
		}
	})
	t.Run("seeded-red-leaf-of-non-allowed-parent", func(t *testing.T) {
		// The same leaf-shaped read is accepted under an allowed parent and
		// refused under a parent the allowlist does not name, so the root
		// mapping cannot admit every fact_records leaf.
		allowedLeaf := retentionPlanLeafOf(t, ctx, database, "fact_records_scope_generation_idx")
		refusedLeaf := retentionPlanLeafOf(t, ctx, database, "fact_records_pkey")
		synthetic := func(index string) []byte {
			return []byte(`[{"Plan": {"Node Type": "Index Only Scan", "Relation Name": "fact_records_code", "Index Name": "` + index +
				`", "Index Cond": "((scope_id = 'p-scope') AND (generation_id = 'p-gen'))"}}]`)
		}
		if violations := retentionPlanViolations(t, synthetic(allowedLeaf), nil, roots); len(violations) > 0 {
			t.Fatalf("plan guard refused leaf %s of an allowed parent: %v", allowedLeaf, violations)
		}
		violations := retentionPlanViolations(t, synthetic(refusedLeaf), nil, roots)
		if !slices.ContainsFunc(violations, func(v string) bool { return strings.Contains(v, "fact_records_pkey") }) {
			t.Fatalf("plan guard accepted leaf %s of the non-allowed pkey parent: %v", refusedLeaf, violations)
		}
	})
}

// seedRetentionProbeNonCodePartitions populates each non-code fact_records
// partition with padded rows across the corpus generations so ANALYZE does not
// see zero-page empty partitions and trivially choose a zero-cost Seq Scan on
// them in the cross-family fact_records arm of row_counts.
func seedRetentionProbeNonCodePartitions(t *testing.T, ctx context.Context, database *sql.DB, c retentionProbeCorpus) {
	t.Helper()
	nonCodeKinds := []string{
		"aws_resource",
		"documentation_document",
		"aws_iam_principal",
		"kubernetes_live.namespace",
		"change.record",
		"reducer_cloud_resource_identity",
		"sbom.component",
	}
	for _, kind := range nonCodeKinds {
		execRetentionSeed(t, ctx, database, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT gen.generation_id || '/' || $4 || '/' || k, gen.scope_id, gen.generation_id, $4,
    gen.generation_id || '/' || $4 || '/' || k, 'probe', gen.generation_id || '/' || $4 || '/' || k, now(), now(),
    jsonb_build_object('pad', repeat('x', $5::int)),
    fact_domain_family($4)
FROM (
    SELECT $1 || s || CASE WHEN i = $3::int THEN '-act' ELSE '-g' || i END AS generation_id,
           $1 || s AS scope_id
    FROM generate_series(1, $2::int) s, generate_series(0, $3::int) i
) AS gen,
LATERAL generate_series(1, 30) k`,
			c.prefix, c.scopes, c.superseded, kind, retentionProbePadding)
	}
}

// retentionPlanRoots maps every table and index name in the current schema to
// its root partition parent, walking pg_inherits recursively so a
// sub-partitioned leaf still reaches its root. A name with no parent maps to
// itself, which is how the two key indexes built directly on fact_records_code
// keep their own names.
func retentionPlanRoots(t *testing.T, ctx context.Context, database *sql.DB) map[string]string {
	t.Helper()
	rows, err := database.QueryContext(ctx, `
WITH RECURSIVE up AS (
    SELECT c.oid AS start, c.oid AS cur
    FROM pg_class AS c
    JOIN pg_namespace AS n ON n.oid = c.relnamespace
    WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p', 'i', 'I')
    UNION ALL
    SELECT up.start, inh.inhparent
    FROM up
    JOIN pg_inherits AS inh ON inh.inhrelid = up.cur
)
SELECT leaf.relname, root.relname
FROM up
JOIN pg_class AS leaf ON leaf.oid = up.start
JOIN pg_class AS root ON root.oid = up.cur
WHERE NOT EXISTS (SELECT 1 FROM pg_inherits AS inh WHERE inh.inhrelid = up.cur)`)
	if err != nil {
		t.Fatalf("resolve partition roots: %v", err)
	}
	defer func() { _ = rows.Close() }()
	roots := map[string]string{}
	for rows.Next() {
		var leaf, root string
		if err := rows.Scan(&leaf, &root); err != nil {
			t.Fatalf("scan partition root: %v", err)
		}
		roots[leaf] = root
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read partition roots: %v", err)
	}
	if roots["fact_records_code"] != "fact_records" {
		t.Fatalf("partition root of fact_records_code = %q, want fact_records", roots["fact_records_code"])
	}
	return roots
}

// retentionPlanLeafOf returns the name of one partition-leaf index attached to
// the named parent index in the current schema.
func retentionPlanLeafOf(t *testing.T, ctx context.Context, database *sql.DB, parent string) string {
	t.Helper()
	var leaf string
	if err := database.QueryRowContext(ctx, `
SELECT child.relname
FROM pg_inherits AS inh
JOIN pg_class AS child ON child.oid = inh.inhrelid
JOIN pg_class AS par ON par.oid = inh.inhparent
JOIN pg_namespace AS n ON n.oid = par.relnamespace
WHERE n.nspname = current_schema() AND par.relname = $1
ORDER BY child.relname
LIMIT 1`, parent).Scan(&leaf); err != nil {
		t.Fatalf("find a leaf of %s: %v", parent, err)
	}
	return leaf
}

// retentionPlanRoot returns the root parent recorded for name, or name itself
// when the catalog map has no entry for it.
func retentionPlanRoot(roots map[string]string, name string) string {
	if root, ok := roots[name]; ok {
		return root
	}
	return name
}

// retentionPlanViolations walks an EXPLAIN (FORMAT JSON) plan and reports each
// fact_records access whose cost grows with the table: a Seq Scan on any
// fact_records partition, an index whose root parent is outside
// retentionPlanAllowedFactIndexes, a key index read without the key, or a
// (scope_id, generation_id) index read without both columns. Relations and
// indexes are classified by their root parent in roots; only the Index Cond on
// the node that reads the index counts. It also reports each required key
// index the plan never uses.
func retentionPlanViolations(t *testing.T, plan []byte, required []string, roots map[string]string) []string {
	t.Helper()
	var root []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal(plan, &root); err != nil || len(root) != 1 {
		t.Fatalf("decode plan: %v", err)
	}
	var violations []string
	used := map[string]bool{}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		relation, _ := node["Relation Name"].(string)
		index, _ := node["Index Name"].(string)
		parent := retentionPlanRoot(roots, index)
		if index != "" {
			used[parent] = true
		}
		condition, _ := node["Index Cond"].(string)
		factRelation := relation != "" && retentionPlanRoot(roots, relation) == "fact_records"
		factIndex := index != "" && (factRelation || strings.HasPrefix(parent, "fact_records"))
		switch {
		case factRelation && nodeType == "Seq Scan":
			violations = append(violations, fmt.Sprintf("Seq Scan on %s", relation))
		case factIndex && !slices.Contains(retentionPlanAllowedFactIndexes, parent):
			violations = append(violations, fmt.Sprintf("%s on %s (parent %s)", nodeType, index, parent))
		case factIndex && strings.HasSuffix(parent, "_key_idx") && !strings.Contains(condition, "'repo_id'"):
			// A key index read without the key is a full index pass.
			violations = append(violations, fmt.Sprintf("%s on %s without a key condition", nodeType, index))
		case factIndex && !strings.HasSuffix(parent, "_key_idx") &&
			(!strings.Contains(condition, "scope_id =") || !strings.Contains(condition, "generation_id =")):
			// A (scope_id, generation_id) index read without both columns is a
			// skip scan over every scope: its cost grows with the table.
			violations = append(violations, fmt.Sprintf("%s on %s (parent %s) without scope and generation (%s)", nodeType, index, parent, condition))
		}
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				walk(childNode)
			}
		}
	}
	walk(root[0].Plan)
	for _, index := range required {
		if !used[index] {
			violations = append(violations, "never probes "+index)
		}
	}
	return violations
}
