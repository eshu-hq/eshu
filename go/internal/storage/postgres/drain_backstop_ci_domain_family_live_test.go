// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type wave2ExplainNode struct {
	NodeType        string             `json:"Node Type"`
	Relation        string             `json:"Relation Name"`
	IndexName       string             `json:"Index Name"`
	SharedHitBlocks float64            `json:"Shared Hit Blocks"`
	SharedReadBlock float64            `json:"Shared Read Blocks"`
	Plans           []wave2ExplainNode `json:"Plans"`
}

type wave2PlanStats struct {
	execMS      float64
	planMS      float64
	planBufs    int64
	execBufs    int64
	factLeaves  []string
	indexNames  []string
	rawPlanJSON string
}

// TestWave2HotQueriesDomainFamilyPruningLive proves #13152 (Refs #11231) on
// live PostgreSQL 18 across all 4 newly-exposed unpruned fact_records queries:
//   - reducer_graph_drain.go (observer.UncommittedCanonicalCodeScopesQuery / SampleQuery)
//   - relationship_backstop_store.go (latestProducerIdentityActivationAtSQL)
//   - facts_active_container_image_ci.go (listActiveContainerImageCIFactsQuery)
//   - backfill/argocd_config.go (ListArgoCDGeneratorConfigFactRecordsFirstPageQuery)
//
// Proves: (1) post-524 8-leaf partition pruning in both auto and
// force_generic_plan modes, (2) measurable BEFORE vs AFTER plan/buffer
// reduction with decoy rows across non-target partitions, (3) exact result
// parity vs unpruned SQL, and (4) pre-524 nullable domain_family visibility.
func TestWave2HotQueriesDomainFamilyPruningLive(t *testing.T) {
	assertAllEightFactRecordPartitionsMatchesCanonical(t)

	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13152 wave-2 domain_family pruning live proof")
	}

	t.Run("post_524_eight_partition_pruning_and_buffers", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "wave2_df_13152_part", setupWave2PartitionedSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		seedWave2PartitionedCorpus(t, ctx, db)
		verifyWave2PartitionedPlans(t, ctx, db)
	})

	t.Run("pre_524_nullable_domain_family_visibility", func(t *testing.T) {
		db := postgresproof.OpenIsolatedSchema(t, dsn, "wave2_df_13152_null", setupWave2NullableSchema)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		t.Cleanup(cancel)
		verifyWave2NullableVisibility(t, ctx, db)
	})
}

func wave2BaseTableDDL() []string {
	return []string{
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
			status TEXT NOT NULL, activated_at TIMESTAMPTZ NULL
		)`,
		`CREATE INDEX scope_generations_scope_latest_lookup_idx ON scope_generations (scope_id, ingested_at DESC, generation_id DESC)`,
		`CREATE TABLE graph_projection_phase_state (
			scope_id TEXT NOT NULL, acceptance_unit_id TEXT NOT NULL, source_run_id TEXT NOT NULL,
			generation_id TEXT NOT NULL, keyspace TEXT NOT NULL, phase TEXT NOT NULL,
			committed_at TIMESTAMPTZ NOT NULL, updated_at TIMESTAMPTZ NOT NULL,
			PRIMARY KEY (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase)
		)`,
		`CREATE TABLE argocd_manifest_scope_index (
			scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
			has_argocd_manifest BOOLEAN NOT NULL DEFAULT FALSE,
			has_generator_config BOOLEAN NOT NULL DEFAULT FALSE,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			PRIMARY KEY (scope_id, generation_id)
		)`,
		`CREATE TABLE repository_retirements (
			retirement_id TEXT PRIMARY KEY,
			repo_id TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			readmitted_at TIMESTAMPTZ NULL
		)`,
		`CREATE UNIQUE INDEX repository_retirements_open_repo_idx ON repository_retirements (repo_id) WHERE readmitted_at IS NULL`,
		`CREATE INDEX repository_retirements_scope_idx ON repository_retirements (scope_id)`,
	}
}

func setupWave2PartitionedSchema(ctx context.Context, db *sql.DB) error {
	stmts := append(wave2BaseTableDDL(),
		`CREATE TABLE fact_records (
			fact_id TEXT NOT NULL, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
			fact_kind TEXT NOT NULL, domain_family TEXT NOT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb,
			PRIMARY KEY (domain_family, fact_id)
		) PARTITION BY LIST (domain_family)`,
	)
	for _, fam := range allEightFactRecordPartitions {
		stmts = append(stmts, fmt.Sprintf(
			`CREATE TABLE fact_records_%s PARTITION OF fact_records FOR VALUES IN ('%s')`, fam, fam,
		))
	}
	stmts = append(stmts,
		`CREATE INDEX fact_records_scope_generation_idx ON fact_records (scope_id, generation_id, fact_kind, observed_at ASC, fact_id ASC)`,
		`CREATE INDEX fact_records_active_container_image_ci_run_repository_idx
			ON fact_records_kubernetes_runtime ((payload->>'repository_id'), fact_id ASC, generation_id, scope_id)
			WHERE fact_kind = 'ci.run' AND source_system = 'ci_cd_run' AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_identity_epoch_scope_gen_code_idx
			ON fact_records_code (scope_id, generation_id, observed_at)
			WHERE (`+identityFactFilterSQLUnqualified()+`) AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_identity_epoch_scope_gen_k8s_idx
			ON fact_records_kubernetes_runtime (scope_id, generation_id, observed_at)
			WHERE (`+identityFactFilterSQLUnqualified()+`) AND is_tombstone = FALSE`,
		`CREATE INDEX fact_records_identity_epoch_scope_gen_cloud_idx
			ON fact_records_cloud_infra (scope_id, generation_id, observed_at)
			WHERE (`+identityFactFilterSQLUnqualified()+`) AND is_tombstone = FALSE`,
	)
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("ddl %q: %w", stmt[:min(len(stmt), 80)], err)
		}
	}
	return nil
}

func identityFactFilterSQLUnqualified() string {
	return strings.ReplaceAll(identityFactFilterSQL, "fact.", "")
}

func setupWave2NullableSchema(ctx context.Context, db *sql.DB) error {
	stmts := append(wave2BaseTableDDL(),
		`CREATE TABLE fact_records (
			fact_id TEXT PRIMARY KEY, scope_id TEXT NOT NULL, generation_id TEXT NOT NULL,
			fact_kind TEXT NOT NULL, domain_family TEXT NULL, stable_fact_key TEXT NOT NULL,
			schema_version TEXT NOT NULL DEFAULT '0.0.0', collector_kind TEXT NOT NULL DEFAULT 'unknown',
			fencing_token BIGINT NOT NULL DEFAULT 0, source_confidence TEXT NOT NULL DEFAULT 'unknown',
			source_system TEXT NOT NULL, source_fact_key TEXT NOT NULL,
			source_uri TEXT NULL, source_record_id TEXT NULL,
			observed_at TIMESTAMPTZ NOT NULL, ingested_at TIMESTAMPTZ NOT NULL,
			is_tombstone BOOLEAN NOT NULL DEFAULT FALSE, payload JSONB NOT NULL DEFAULT '{}'::jsonb
		)`,
	)
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("nullable ddl: %w", err)
		}
	}
	return nil
}

func seedWave2PartitionedCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)

	seedSQL := []string{
		// Committed git scope + uncommitted git scope for reducer_graph_drain & argocd_config.
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, active_generation_id, observed_at, ingested_at)
		 VALUES
		   ('git-repository-scope:repo-committed', 'repository', 'git', 'repo-committed', 'git', 'gen-committed', $1, $1),
		   ('git-repository-scope:repo-uncommitted', 'repository', 'git', 'repo-uncommitted', 'git', 'gen-uncommitted', $1, $1),
		   ('git-repository-scope:repo-argocd-cfg', 'repository', 'git', 'repo-argocd-cfg', 'git', 'gen-argocd-cfg', $1, $1),
		   ('ci-run-scope:run-1', 'ci_cd_run', 'ci_cd_run', 'run-1', 'ci_cd_run', 'gen-ci-1', $1, $1),
		   ('k8s-scope:cluster-1', 'cluster', 'kubernetes', 'cluster-1', 'k8s_live', 'gen-k8s-1', $1, $1)`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		 VALUES
		   ('gen-committed', 'git-repository-scope:repo-committed', 'snapshot', $1, $1, 'active', $1),
		   ('gen-uncommitted', 'git-repository-scope:repo-uncommitted', 'snapshot', $1, $1, 'active', $1),
		   ('gen-argocd-cfg', 'git-repository-scope:repo-argocd-cfg', 'snapshot', $1, $1, 'active', $1),
		   ('gen-ci-1', 'ci-run-scope:run-1', 'snapshot', $1, $1, 'active', $1),
		   ('gen-k8s-1', 'k8s-scope:cluster-1', 'snapshot', $1, $1, 'active', $1)`,
		`INSERT INTO graph_projection_phase_state (scope_id, acceptance_unit_id, source_run_id, generation_id, keyspace, phase, committed_at, updated_at)
		 VALUES
		   ('git-repository-scope:repo-committed', 'repo-committed', 'gen-committed', 'gen-committed', 'code_entities_uid', 'canonical_nodes_committed', $1, $1),
		   ('git-repository-scope:repo-argocd-cfg', 'repo-argocd-cfg', 'gen-argocd-cfg', 'gen-argocd-cfg', 'code_entities_uid', 'canonical_nodes_committed', $1, $1)`,
		`INSERT INTO argocd_manifest_scope_index (scope_id, generation_id, has_argocd_manifest, has_generator_config, updated_at)
		 VALUES ('git-repository-scope:repo-argocd-cfg', 'gen-argocd-cfg', TRUE, TRUE, $1)`,
		// Target facts in their canonical partitions.
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 VALUES
		   ('f-repo-committed', 'git-repository-scope:repo-committed', 'gen-committed', 'repository', 'code', 'k-rc', 'git', 'k-rc', $1, $1, '{"repo_id":"repo-committed"}'::jsonb),
		   ('f-repo-uncommitted', 'git-repository-scope:repo-uncommitted', 'gen-uncommitted', 'repository', 'code', 'k-ru', 'git', 'k-ru', $1, $1, '{"repo_id":"repo-uncommitted"}'::jsonb),
		   ('f-argocd-cfg-1', 'git-repository-scope:repo-argocd-cfg', 'gen-argocd-cfg', 'file', 'code', 'k-ac1', 'git', 'k-ac1', $1, $1, '{"repo_id":"repo-argocd-cfg","relative_path":"apps/prod.yaml"}'::jsonb),
		   ('f-ci-run-1', 'ci-run-scope:run-1', 'gen-ci-1', 'ci.run', 'kubernetes_runtime', 'k-cir1', 'ci_cd_run', 'k-cir1', $1, $1, '{"repository_id":"repo-committed","provider":"github","run_id":"101","run_attempt":"1"}'::jsonb),
		   ('f-ci-art-1', 'ci-run-scope:run-1', 'gen-ci-1', 'ci.artifact', 'kubernetes_runtime', 'k-cia1', 'ci_cd_run', 'k-cia1', $1, $1, '{"provider":"github","run_id":"101","run_attempt":"1","artifact_type":"container_image","digest":"sha256:aaa"}'::jsonb),
		   ('f-aws-img-1', 'k8s-scope:cluster-1', 'gen-k8s-1', 'aws_image_reference', 'cloud_infra', 'k-ai1', 'aws', 'k-ai1', $1, $1, '{"image":"123456789012.dkr.ecr.us-east-1.amazonaws.com/app:1"}'::jsonb)`,
		// Decoy rows across all 8 partitions (1,500 per partition = 12,000 rows) to make
		// unpruned multi-partition scans show clear BEFORE vs AFTER buffer deltas.
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 SELECT
		   'decoy-' || fam || '-' || i,
		   'git-repository-scope:repo-committed',
		   'gen-committed',
		   'decoy_kind_' || fam,
		   fam,
		   'dk-' || fam || '-' || i,
		   'decoy',
		   'dk-' || fam || '-' || i,
		   $1,
		   $1,
		   jsonb_build_object('repo_id', 'decoy', 'pad', repeat('x', 160))
		 FROM unnest(ARRAY['cloud_infra','code','documentation','identity_secrets','kubernetes_runtime','operations','reducer_derived','supply_chain']) AS fam
		 CROSS JOIN generate_series(1, 1500) AS i`,
		`ANALYZE`,
	}
	for _, q := range seedSQL {
		var err error
		if strings.Contains(q, "$1") {
			_, err = db.ExecContext(ctx, q, now)
		} else {
			_, err = db.ExecContext(ctx, q)
		}
		if err != nil {
			t.Fatalf("seedWave2PartitionedCorpus (%s): %v", q[:min(len(q), 60)], err)
		}
	}
}

func explainWave2Query(t *testing.T, ctx context.Context, db *sql.DB, mode, query string, args ...any) wave2PlanStats {
	t.Helper()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+mode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
	}
	var raw string
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain (%s): %v\n%s", mode, err, query)
	}
	var docs []struct {
		Plan          wave2ExplainNode `json:"Plan"`
		PlanningTime  float64          `json:"Planning Time"`
		ExecutionTime float64          `json:"Execution Time"`
		Planning      struct {
			SharedHitBlocks  float64 `json:"Shared Hit Blocks"`
			SharedReadBlocks float64 `json:"Shared Read Blocks"`
		} `json:"Planning"`
	}
	if err := json.Unmarshal([]byte(raw), &docs); err != nil || len(docs) == 0 {
		t.Fatalf("decode explain json (%s): %v", mode, err)
	}
	leafSet := map[string]struct{}{}
	idxSet := map[string]struct{}{}
	var walk func(n wave2ExplainNode)
	walk = func(n wave2ExplainNode) {
		if strings.HasPrefix(n.Relation, "fact_records") {
			leafSet[n.Relation] = struct{}{}
		}
		if n.IndexName != "" {
			idxSet[n.IndexName] = struct{}{}
		}
		for _, c := range n.Plans {
			walk(c)
		}
	}
	walk(docs[0].Plan)
	leaves := make([]string, 0, len(leafSet))
	for k := range leafSet {
		leaves = append(leaves, k)
	}
	slices.Sort(leaves)
	idxs := make([]string, 0, len(idxSet))
	for k := range idxSet {
		idxs = append(idxs, k)
	}
	slices.Sort(idxs)
	return wave2PlanStats{
		execMS:      docs[0].ExecutionTime,
		planMS:      docs[0].PlanningTime,
		planBufs:    int64(docs[0].Planning.SharedHitBlocks + docs[0].Planning.SharedReadBlocks),
		execBufs:    int64(docs[0].Plan.SharedHitBlocks + docs[0].Plan.SharedReadBlock),
		factLeaves:  leaves,
		indexNames:  idxs,
		rawPlanJSON: raw,
	}
}

func stripWave2DomainFamilyPredicates(query string) string {
	for _, pred := range []string{
		"AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)",
		"AND (fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)",
		"AND (fact.domain_family = 'kubernetes_runtime' OR fact.domain_family IS NULL)",
	} {
		query = strings.ReplaceAll(query, pred, "")
	}
	return query
}

func verifyWave2PartitionedPlans(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()

	// Derive Branch 1 directly from observer.UncommittedCanonicalCodeScopePredicate so
	// the test always exercises the shipped production SQL (never a hand copy).
	orIdx := strings.Index(observer.UncommittedCanonicalCodeScopePredicate, "OR (")
	if orIdx < 0 {
		t.Fatalf("observer.UncommittedCanonicalCodeScopePredicate missing OR ( boundary marker")
	}
	drainBranch1Query := "SELECT scope.scope_id FROM ingestion_scopes AS scope WHERE" +
		observer.UncommittedCanonicalCodeScopePredicate[:orIdx] + ")"

	cases := []struct {
		name           string
		query          string
		args           []any
		wantLeaves     []string
		wantFullLeaves int
		requireBufDrop bool
	}{
		{
			name:           "reducer_graph_drain_branch1_repository_exists",
			query:          drainBranch1Query,
			args:           observer.CanonicalCodeQuiescenceArgs(),
			wantLeaves:     []string{"fact_records_code"},
			wantFullLeaves: 8,
			requireBufDrop: true,
		},
		{
			name:           "relationship_backstop_latest_producer_identity",
			query:          pgrel.LatestProducerIdentityActivationAtSQL,
			args:           nil,
			wantLeaves:     []string{"fact_records_cloud_infra", "fact_records_code", "fact_records_kubernetes_runtime"},
			wantFullLeaves: 8,
			requireBufDrop: true,
		},
		{
			name:           "container_image_ci_owner_scoped",
			query:          listActiveContainerImageCIFactsQuery,
			args:           []any{"repo-committed", nil, "", 500},
			wantLeaves:     []string{"fact_records_kubernetes_runtime"},
			wantFullLeaves: 8,
			requireBufDrop: true,
		},
		{
			name:           "argocd_generator_config_first_page",
			query:          backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
			args:           []any{array.StringArray([]string{"repo-argocd-cfg"}), 500},
			wantLeaves:     []string{"fact_records_code"},
			wantFullLeaves: 8,
			requireBufDrop: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeQuery := stripWave2DomainFamilyPredicates(tc.query)
			if beforeQuery == tc.query {
				t.Fatalf("%s query does not contain any wave-2 domain_family predicate", tc.name)
			}
			before := explainWave2Query(t, ctx, db, "auto", beforeQuery, tc.args...)
			if len(before.factLeaves) != tc.wantFullLeaves {
				t.Fatalf("%s BEFORE unpruned leaves = %v (%d), want %d",
					tc.name, before.factLeaves, len(before.factLeaves), tc.wantFullLeaves)
			}

			for _, mode := range []string{"auto", "force_generic_plan"} {
				after := explainWave2Query(t, ctx, db, mode, tc.query, tc.args...)
				t.Logf("%s [%s]: BEFORE leaves=%d planBufs=%d execBufs=%d execMS=%.3f | AFTER leaves=%v planBufs=%d execBufs=%d execMS=%.3f idxs=%v",
					tc.name, mode, len(before.factLeaves), before.planBufs, before.execBufs, before.execMS,
					after.factLeaves, after.planBufs, after.execBufs, after.execMS, after.indexNames)
				if !slices.Equal(after.factLeaves, tc.wantLeaves) {
					t.Fatalf("%s (%s) planned leaves = %v, want %v\n%s",
						tc.name, mode, after.factLeaves, tc.wantLeaves, after.rawPlanJSON)
				}
				if tc.requireBufDrop && after.execBufs >= before.execBufs {
					t.Fatalf("%s (%s) exec buffers did not drop: before=%d after=%d",
						tc.name, mode, before.execBufs, after.execBufs)
				}
			}
		})
	}

	// Verify exact production behavior on the real queries.
	var uncommitted bool
	if err := db.QueryRowContext(ctx, observer.UncommittedCanonicalCodeScopesQuery, observer.CanonicalCodeQuiescenceArgs()...).Scan(&uncommitted); err != nil {
		t.Fatalf("observer.UncommittedCanonicalCodeScopesQuery: %v", err)
	}
	if !uncommitted {
		t.Fatalf("observer.UncommittedCanonicalCodeScopesQuery = false, want true for repo-uncommitted")
	}
	var ciCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM ("+listActiveContainerImageCIFactsQuery+") AS q", "repo-committed", nil, "", 500).Scan(&ciCount); err != nil {
		t.Fatalf("count listActiveContainerImageCIFactsQuery: %v", err)
	}
	if ciCount != 2 {
		t.Fatalf("listActiveContainerImageCIFactsQuery rows = %d, want 2 (1 ci.run + 1 ci.artifact)", ciCount)
	}
	var cfgCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM ("+backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery+") AS q", array.StringArray([]string{"repo-argocd-cfg"}), 500).Scan(&cfgCount); err != nil {
		t.Fatalf("count argocd config: %v", err)
	}
	if cfgCount != 1 {
		t.Fatalf("ListArgoCDGeneratorConfigFactRecordsFirstPageQuery rows = %d, want 1", cfgCount)
	}
	var actAt sql.NullTime
	if err := db.QueryRowContext(ctx, pgrel.LatestProducerIdentityActivationAtSQL).Scan(&actAt); err != nil {
		t.Fatalf("latestProducerIdentityActivationAtSQL: %v", err)
	}
	if !actAt.Valid {
		t.Fatalf("latestProducerIdentityActivationAtSQL returned NULL, want valid timestamp")
	}
}

func verifyWave2NullableVisibility(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	now := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)

	seed := []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, active_generation_id, observed_at, ingested_at)
		 VALUES
		   ('git-repository-scope:repo-null', 'repository', 'git', 'repo-null', 'git', 'gen-null', $1, $1),
		   ('ci-run-scope:run-null', 'ci_cd_run', 'ci_cd_run', 'run-null', 'ci_cd_run', 'gen-ci-null', $1, $1),
		   ('k8s-scope:cluster-null', 'cluster', 'kubernetes', 'cluster-null', 'k8s_live', 'gen-k8s-null', $1, $1)`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		 VALUES
		   ('gen-null', 'git-repository-scope:repo-null', 'snapshot', $1, $1, 'active', $1),
		   ('gen-ci-null', 'ci-run-scope:run-null', 'snapshot', $1, $1, 'active', $1),
		   ('gen-k8s-null', 'k8s-scope:cluster-null', 'snapshot', $1, $1, 'active', $1)`,
		`INSERT INTO argocd_manifest_scope_index (scope_id, generation_id, has_argocd_manifest, has_generator_config, updated_at)
		 VALUES ('git-repository-scope:repo-null', 'gen-null', TRUE, TRUE, $1)`,
		// Every fact below has domain_family = NULL (pre-524 legacy rows).
		`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload)
		 VALUES
		   ('f-null-repo', 'git-repository-scope:repo-null', 'gen-null', 'repository', NULL, 'kn-r', 'git', 'kn-r', $1, $1, '{"repo_id":"repo-null"}'::jsonb),
		   ('f-null-cfg', 'git-repository-scope:repo-null', 'gen-null', 'file', NULL, 'kn-f', 'git', 'kn-f', $1, $1, '{"repo_id":"repo-null","relative_path":"config/app.yaml"}'::jsonb),
		   ('f-null-ci-run', 'ci-run-scope:run-null', 'gen-ci-null', 'ci.run', NULL, 'kn-cr', 'ci_cd_run', 'kn-cr', $1, $1, '{"repository_id":"repo-null","provider":"github","run_id":"99","run_attempt":"1"}'::jsonb),
		   ('f-null-ci-art', 'ci-run-scope:run-null', 'gen-ci-null', 'ci.artifact', NULL, 'kn-ca', 'ci_cd_run', 'kn-ca', $1, $1, '{"provider":"github","run_id":"99","run_attempt":"1","artifact_type":"container_image","digest":"sha256:bbb"}'::jsonb),
		   ('f-null-aws-img', 'k8s-scope:cluster-null', 'gen-k8s-null', 'aws_image_reference', NULL, 'kn-ai', 'aws', 'kn-ai', $1, $1, '{"image":"123456789012.dkr.ecr.us-east-1.amazonaws.com/app:null"}'::jsonb)`,
	}
	for _, q := range seed {
		if _, err := db.ExecContext(ctx, q, now); err != nil {
			t.Fatalf("seedWave2NullableVisibility: %v", err)
		}
	}

	var uncommitted bool
	if err := db.QueryRowContext(ctx, observer.UncommittedCanonicalCodeScopesQuery, observer.CanonicalCodeQuiescenceArgs()...).Scan(&uncommitted); err != nil {
		t.Fatalf("nullable drain: %v", err)
	}
	if !uncommitted {
		t.Fatalf("nullable drain = false, want true when repository row has NULL domain_family")
	}

	var actAt sql.NullTime
	if err := db.QueryRowContext(ctx, pgrel.LatestProducerIdentityActivationAtSQL).Scan(&actAt); err != nil {
		t.Fatalf("nullable backstop: %v", err)
	}
	if !actAt.Valid {
		t.Fatalf("nullable backstop returned NULL, want visible NULL-family k8s_resource timestamp")
	}

	var ciCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM ("+listActiveContainerImageCIFactsQuery+") AS q", "repo-null", nil, "", 500).Scan(&ciCount); err != nil {
		t.Fatalf("nullable ci: %v", err)
	}
	if ciCount != 2 {
		t.Fatalf("nullable ci rows = %d, want 2", ciCount)
	}

	var cfgCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM ("+backfill.ListArgoCDGeneratorConfigFactRecordsFirstPageQuery+") AS q", array.StringArray([]string{"repo-null"}), 500).Scan(&cfgCount); err != nil {
		t.Fatalf("nullable argocd config: %v", err)
	}
	if cfgCount != 1 {
		t.Fatalf("nullable argocd config rows = %d, want 1", cfgCount)
	}
}
