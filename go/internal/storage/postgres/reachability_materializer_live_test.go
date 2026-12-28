// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13460 disposable PostgreSQL proof that the streaming MaterializeIaCReachability (path-only Pass 1, Compose-first content Pass 2) and listActiveRepositoryMetadataSQL resolve a cross-repo ArgoCD ApplicationSet overlay end to end on real Postgres, with tombstoned repository facts (is_tombstone IS FALSE) excluded from the metadata winner; skipped unless ESHU_TEST_PG_DSN names a disposable test database server
//eshu:readiness:env ESHU_TEST_PG_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// TestMaterializeIaCReachabilityLivePostgres exercises the streaming
// materializer against a real Postgres (ESHU_TEST_PG_DSN): a control repo's
// ArgoCD ApplicationSet reaches a Kustomize overlay in a target repo only
// when listActiveRepositoryMetadataSQL returns the target's live (non-
// tombstone) repository metadata.
func TestMaterializeIaCReachabilityLivePostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_TEST_PG_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_TEST_PG_DSN to run the live IaC reachability materializer proof")
	}
	// ESHU_TEST_PG_DSN is a dedicated disposable test server DSN, so the
	// disposable-database opt-in is explicit in setting it.
	database := openIsolatedBootstrapSchema(t, disposableAdminDSN(t, dsn), "1", "iac_reach_live")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	now := time.Now().UTC()
	seedIaCLiveRepo(t, ctx, database, "scope-live-control", "live-control", "gen-live-control",
		"gitops-control", "example-org/gitops-control", "https://github.com/example-org/gitops-control.git", now)
	seedIaCLiveRepo(t, ctx, database, "scope-live-target", "live-target", "gen-live-target",
		"cluster-addons", "example-org/cluster-addons", "https://github.com/example-org/cluster-addons.git", now)

	// A later tombstoned repository fact for the target carries a wrong
	// remote URL. listActiveRepositoryMetadataSQL must ignore it
	// (is_tombstone IS FALSE) even though it is the newest observed row.
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ('fact-live-target-tombstone', 'scope-live-target', 'gen-live-target', 'repository', fact_domain_family('repository'),
        'repository:live-target', 'git', 'repository:live-target', $1, $1, TRUE, $2::jsonb)`,
		now.Add(time.Hour),
		`{"repo_id":"live-target","name":"retired-addons","repo_slug":"example-org/retired-addons","remote_url":"https://github.com/example-org/retired-addons.git"}`,
	); err != nil {
		t.Fatalf("seed tombstoned repository fact: %v", err)
	}

	seedIaCLiveContent(t, ctx, database, "live-control", "appsets/addons.yaml", `apiVersion: argoproj.io/v1alpha1
kind: ApplicationSet
metadata:
  name: cluster-addons
spec:
  generators:
    - git:
        repoURL: https://github.com/example-org/cluster-addons.git
        directories:
          - path: addons/prod/*
  template:
    spec:
      source:
        repoURL: https://github.com/example-org/cluster-addons.git
        path: '{{path}}'
`, now)
	seedIaCLiveContent(t, ctx, database, "live-target", "addons/prod/ingress/kustomization.yaml", "resources:\n  - deployment.yaml\n", now)
	seedIaCLiveContent(t, ctx, database, "live-target", "addons/staging/orphan/kustomization.yaml", "resources:\n  - deployment.yaml\n", now)

	activeGenerations, err := backfill.LoadActiveRepositoryGenerations(ctx, SQLDB{DB: database})
	if err != nil {
		t.Fatalf("LoadActiveRepositoryGenerations() error = %v", err)
	}
	metadata, err := loadActiveRepositoryMetadata(ctx, SQLDB{DB: database}, activeGenerations)
	if err != nil {
		t.Fatalf("loadActiveRepositoryMetadata() error = %v", err)
	}
	if got, want := metadata["live-target"].RemoteURL, "https://github.com/example-org/cluster-addons.git"; got != want {
		t.Fatalf("live-target remote_url = %q, want %q (tombstoned fact must not win)", got, want)
	}

	store := NewIngestionStore(SQLDB{DB: database})
	if err := store.MaterializeIaCReachability(ctx, nil, nil); err != nil {
		t.Fatalf("MaterializeIaCReachability() error = %v", err)
	}

	rows, err := database.QueryContext(ctx, `
SELECT artifact_path, reachability FROM iac_reachability_rows WHERE repo_id = 'live-target' ORDER BY artifact_path`)
	if err != nil {
		t.Fatalf("query iac_reachability_rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	got := map[string]string{}
	for rows.Next() {
		var path, reachability string
		if err := rows.Scan(&path, &reachability); err != nil {
			t.Fatalf("scan iac_reachability_rows: %v", err)
		}
		got[path] = reachability
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iac_reachability_rows rows: %v", err)
	}
	if got["addons/prod/ingress"] != "used" || got["addons/staging/orphan"] != "unused" {
		t.Fatalf("materialized rows = %#v, want prod ingress used and staging orphan unused", got)
	}
}

func seedIaCLiveRepo(t *testing.T, ctx context.Context, database *sql.DB, scopeID, repoID, genID, name, slug, remoteURL string, now time.Time) {
	t.Helper()
	exec := func(what, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	exec("seed scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', $4, '{}'::jsonb)`, scopeID, repoID, now, genID)
	exec("seed generation", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', 'deadbeef', $3, $3, $3, 'active', '{}'::jsonb)`, genID, scopeID, now)
	exec("seed repository fact", `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'repository', fact_domain_family('repository'), $4, 'git', $4, $5, $5, FALSE, $6::jsonb)`,
		"fact-"+genID, scopeID, genID, "repository:"+repoID, now,
		fmt.Sprintf(`{"repo_id":%q,"name":%q,"repo_slug":%q,"remote_url":%q}`, repoID, name, slug, remoteURL))
}

func seedIaCLiveContent(t *testing.T, ctx context.Context, database *sql.DB, repoID, relativePath, content string, now time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at, iac_relevant)
VALUES ($1, $2, $3, $4, $5, $6, TRUE)`,
		repoID, relativePath, content, "hash-"+relativePath, strings.Count(content, "\n")+1, now,
	); err != nil {
		t.Fatalf("seed content file %s: %v", relativePath, err)
	}
}
