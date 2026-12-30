// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8801 disposable PostgreSQL 18 proof of full->delta-active changed-since overlay, path normalization, base-refusal diagnostics, and EXPLAIN no-regression timings; enrolled in the live-postgres-readiness runner
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	searchdocs "github.com/eshu-hq/eshu/go/internal/search/docs"
	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/search"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// TestChangedSinceFullToDeltaActiveOverlayLive proves that a full -> delta-active
// changed-since window with a resolvable, non-pruned base full generation (#8801)
// computes exact counts and bounded samples by overlaying the delta's facts over
// its base full generation in SQL, while windows whose delta has no usable base
// (missing baseline, missing base commit, retention-pruned base, or scope
// mismatch) fail closed as baseline_not_comparable and name the delta/base cause.
func TestChangedSinceFullToDeltaActiveOverlayLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()

	sqlDB, _ := openServiceLineageSchemaLive(ctx, t, "eshu_8801_changed_since_delta")
	if err := ApplyBootstrap(ctx, SQLDB{DB: sqlDB}); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}
	store := statusstore.NewStatusStore(SQLDB{DB: sqlDB})

	t.Run("full to linked active delta computes exact overlay diff and pagination", func(t *testing.T) {
		scopeID := "cs-delta-comparable"
		for _, stmt := range []string{
			`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active')`,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES
  ('cs-full-base', $1, 'snapshot', false, 'commit-base', now() - interval '2 hours', now() - interval '2 hours', 'superseded', now() - interval '2 hours', now() - interval '1 hour')`,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, status, activated_at)
VALUES
  ('cs-delta-active', $1, 'snapshot', true, 'commit-base', 'commit-base', now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour')`,
			`UPDATE ingestion_scopes SET active_generation_id = 'cs-delta-active' WHERE scope_id = $1`,
		} {
			if _, err := sqlDB.ExecContext(ctx, stmt, scopeID); err != nil {
				t.Fatalf("seed comparable scope: %v", err)
			}
		}

		// Base full: repo fact, files f0..f4, entities on f0, f1 (old_fn + unclean paths), f4 (del_fn).
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "repository", "repo:"+scopeID, false, map[string]any{"path": "/repo", "commit": "commit-base"})
		for _, f := range []string{"f0", "f1", "f2", "f3", "f4"} {
			insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "file", "file:"+f, false, map[string]any{"relative_path": f, "version": "v1"})
		}
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "content_entity", "entity:f0:keep", false, map[string]any{"relative_path": "f0", "name": "keep"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "content_entity", "entity:f1:old", false, map[string]any{"relative_path": "f1", "name": "old"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "content_entity", "entity:src-a:unclean1", false, map[string]any{"relative_path": "././src/a.go", "name": "old1"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "content_entity", "entity:src-a:unclean2", false, map[string]any{"relative_path": "src//a.go", "name": "old2"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "content_entity", "entity:src-a:unclean3", false, map[string]any{"relative_path": "src/./a.go", "name": "old3"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-full-base", "content_entity", "entity:f4:del", false, map[string]any{"relative_path": "f4", "name": "del"})

		// Delta active: updates f1 & src/a.go (removes old entities including unclean base paths, adds new entity), adds f5, tombstones f4 + f4:del.
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-delta-active", "repository", "repo:"+scopeID, false, map[string]any{
			"path":                         "/repo",
			"commit":                       "commit-head",
			"delta_generation":             true,
			"delta_relative_paths":         []string{"f1", "f5", "src/a.go"},
			"delta_deleted_relative_paths": []string{"f4"},
		})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-delta-active", "file", "file:f1", false, map[string]any{"relative_path": "f1", "version": "v2"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-delta-active", "file", "file:f5", false, map[string]any{"relative_path": "f5", "version": "v1"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-delta-active", "file", "file:f4", true, map[string]any{"relative_path": "f4", "version": "v1"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-delta-active", "content_entity", "entity:f1:new", false, map[string]any{"relative_path": "f1", "name": "new"})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-delta-active", "content_entity", "entity:f4:del", true, map[string]any{"relative_path": "f4", "name": "del"})

		summary, err := store.ComputeChangedSinceDelta(ctx, changedsince.Filter{
			ScopeID:           scopeID,
			SinceGenerationID: "cs-full-base",
			SampleLimit:       10,
		})
		if err != nil {
			t.Fatalf("ComputeChangedSinceDelta() error = %v", err)
		}
		if summary.Unavailable || summary.UnavailableReason != "" {
			t.Fatalf("summary = %+v; want comparable served diff", summary)
		}

		byCategory := map[changedsince.Category]changedsince.CategoryDelta{}
		for _, cat := range summary.Categories {
			byCategory[cat.Category] = cat
		}
		wantFiles := changedsince.Counts{Added: 1, Updated: 1, Unchanged: 3, Retired: 1, Superseded: 0}
		if got := byCategory[changedsince.CategoryFiles].Counts; got != wantFiles {
			t.Fatalf("files counts = %+v, want %+v", got, wantFiles)
		}
		// Superseded includes entity:f1:old plus all 3 unclean base paths under src/a.go (4 total).
		wantEntities := changedsince.Counts{Added: 1, Updated: 0, Unchanged: 1, Retired: 1, Superseded: 4}
		if got := byCategory[changedsince.CategoryContentEntities].Counts; got != wantEntities {
			t.Fatalf("content_entities counts = %+v, want %+v", got, wantEntities)
		}
		wantFacts := changedsince.Counts{Updated: 1}
		if got := byCategory[changedsince.CategoryFacts].Counts; got != wantFacts {
			t.Fatalf("facts counts = %+v, want %+v", got, wantFacts)
		}

		// Offset pagination on the unchanged files bucket (3 items: file:f0, file:f2, file:f3).
		page1, err := store.ComputeChangedSinceDelta(ctx, changedsince.Filter{
			ScopeID: scopeID, SinceGenerationID: "cs-full-base", SampleLimit: 2, Offset: 0,
		})
		if err != nil {
			t.Fatalf("page1 error = %v", err)
		}
		page2, err := store.ComputeChangedSinceDelta(ctx, changedsince.Filter{
			ScopeID: scopeID, SinceGenerationID: "cs-full-base", SampleLimit: 2, Offset: 2,
		})
		if err != nil {
			t.Fatalf("page2 error = %v", err)
		}
		p1Files := page1.Categories[0]
		p2Files := page2.Categories[0]
		if !p1Files.Truncated[changedsince.Unchanged] || len(p1Files.Samples[changedsince.Unchanged]) != 2 {
			t.Fatalf("page1 unchanged = %+v (truncated=%v), want 2 truncated", p1Files.Samples[changedsince.Unchanged], p1Files.Truncated)
		}
		if p2Files.Truncated[changedsince.Unchanged] || len(p2Files.Samples[changedsince.Unchanged]) != 1 || p2Files.Samples[changedsince.Unchanged][0].StableFactKey != "file:f3" {
			t.Fatalf("page2 unchanged = %+v (truncated=%v), want [file:f3] non-truncated", p2Files.Samples[changedsince.Unchanged], p2Files.Truncated)
		}
	})

	t.Run("pruned base full refuses cleanly and names base generation and commit", func(t *testing.T) {
		scopeID := "cs-delta-pruned"
		for _, stmt := range []string{
			`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active')`,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES
  ('cs-p-base', $1, 'snapshot', false, 'commit-pruned', now() - interval '2 hours', now() - interval '2 hours', 'superseded', now() - interval '2 hours', now() - interval '1 hour')`,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, status, activated_at)
VALUES
  ('cs-p-delta', $1, 'snapshot', true, 'commit-pruned', 'commit-pruned', now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour')`,
			`UPDATE ingestion_scopes SET active_generation_id = 'cs-p-delta' WHERE scope_id = $1`,
		} {
			if _, err := sqlDB.ExecContext(ctx, stmt, scopeID); err != nil {
				t.Fatalf("seed pruned scope: %v", err)
			}
		}
		if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO generation_retention_events
  (event_id, scope_id_hash, generation_id_hash, scope_class, policy_scope, policy_revision, reason, pruned_at)
VALUES ('event-cs-p-base', $1, $2, 'repository', 'fleet', 'rev-1', 'superseded_window_expired', now())`,
			generation.RetentionHashID("scope", scopeID), generation.RetentionHashID("generation", "cs-p-base"),
		); err != nil {
			t.Fatalf("seed retention event: %v", err)
		}

		summary, err := store.ComputeChangedSinceDelta(ctx, changedsince.Filter{
			ScopeID: scopeID, SinceGenerationID: "cs-p-base", SampleLimit: 10,
		})
		if err != nil {
			t.Fatalf("ComputeChangedSinceDelta(pruned) error = %v", err)
		}
		if !summary.Unavailable || summary.UnavailableReason != changedsince.UnavailableBaselineNotComparable {
			t.Fatalf("summary = %+v, want baseline_not_comparable refusal", summary)
		}
		if !summary.CurrentIsDelta || summary.CurrentActiveGenerationID != "cs-p-delta" {
			t.Fatalf("summary = %+v, want CurrentIsDelta=true for cs-p-delta", summary)
		}
		if summary.CurrentDeltaBaseGenerationID != "cs-p-base" || summary.CurrentDeltaBaseCommit != "commit-pruned" || summary.CurrentDeltaBaseReason != "base_pruned" {
			t.Fatalf("delta base detail = gen:%q commit:%q reason:%q, want cs-p-base / commit-pruned / base_pruned",
				summary.CurrentDeltaBaseGenerationID, summary.CurrentDeltaBaseCommit, summary.CurrentDeltaBaseReason)
		}
	})

	t.Run("chained delta and earlier full baseline compute exact overlay diff", func(t *testing.T) {
		scopeID := "cs-delta-chained"
		for _, stmt := range []string{
			`INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active')`,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES
  ('cs-c-full-1', $1, 'snapshot', false, 'c1', now() - interval '3 hours', now() - interval '3 hours', 'superseded', now() - interval '3 hours', now() - interval '2 hours')`,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES
  ('cs-c-full-2', $1, 'snapshot', false, 'c2', now() - interval '2 hours', now() - interval '2 hours', 'superseded', now() - interval '2 hours', now() - interval '1 hour')`,
			`INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, status, activated_at)
VALUES
  ('cs-c-delta-2', $1, 'snapshot', true, 'c-mid', 'c2', now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour')`,
			`UPDATE ingestion_scopes SET active_generation_id = 'cs-c-delta-2' WHERE scope_id = $1`,
		} {
			if _, err := sqlDB.ExecContext(ctx, stmt, scopeID); err != nil {
				t.Fatalf("seed chained scope: %v", err)
			}
		}
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-c-full-1", "file", "file:a", false, map[string]any{"relative_path": "a", "v": 1})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-c-full-1", "file", "file:b", false, map[string]any{"relative_path": "b", "v": 1})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-c-full-2", "file", "file:a", false, map[string]any{"relative_path": "a", "v": 1})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-c-full-2", "file", "file:b", false, map[string]any{"relative_path": "b", "v": 2})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-c-delta-2", "repository", "repo:"+scopeID, false, map[string]any{
			"path": "/repo", "delta_generation": true, "delta_relative_paths": []string{"c"},
		})
		insertCSFactLive(ctx, t, sqlDB, scopeID, "cs-c-delta-2", "file", "file:c", false, map[string]any{"relative_path": "c", "v": 1})

		summary, err := store.ComputeChangedSinceDelta(ctx, changedsince.Filter{
			ScopeID: scopeID, SinceGenerationID: "cs-c-full-1", SampleLimit: 10,
		})
		if err != nil {
			t.Fatalf("ComputeChangedSinceDelta(chained) error = %v", err)
		}
		if summary.Unavailable {
			t.Fatalf("chained summary unavailable: %+v", summary)
		}
		wantFiles := changedsince.Counts{Added: 1, Updated: 1, Unchanged: 1}
		if got := summary.Categories[0].Counts; got != wantFiles {
			t.Fatalf("chained files counts = %+v, want %+v", got, wantFiles)
		}
	})

	t.Run("missing base commit and scope mismatch refuse cleanly", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			scopeID    string
			withBase   bool
			wantBaseID string
			wantCommit string
			wantReason string
		}{
			{name: "missing base commit", scopeID: "cs-delta-missing", withBase: false, wantBaseID: "", wantCommit: "commit-missing", wantReason: deltaReadReasonBaseMissing},
			{name: "scope mismatch", scopeID: "cs-delta-mismatch", withBase: true, wantBaseID: "cs-m-base", wantCommit: "commit-m", wantReason: deltaReadReasonScopeMismatch},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO ingestion_scopes
  (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status)
VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active')`, tc.scopeID); err != nil {
					t.Fatalf("insert scope: %v", err)
				}
				if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES ($1, $2, 'snapshot', false, $3, now() - interval '2 hours', now() - interval '2 hours', 'superseded', now() - interval '2 hours', now() - interval '1 hour')`,
					tc.scopeID+"-prior", tc.scopeID, "commit-prior"); err != nil {
					t.Fatalf("insert prior: %v", err)
				}
				if tc.withBase {
					if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at)
VALUES ($1, $2, 'snapshot', false, $3, now() - interval '90 minutes', now() - interval '90 minutes', 'superseded', now() - interval '90 minutes', now() - interval '1 hour')`,
						tc.wantBaseID, tc.scopeID, tc.wantCommit); err != nil {
						t.Fatalf("insert base: %v", err)
					}
				}
				deltaGen := tc.scopeID + "-delta"
				if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO scope_generations
  (generation_id, scope_id, trigger_kind, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, status, activated_at)
VALUES ($1, $2, 'snapshot', true, $3, $3, now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour')`,
					deltaGen, tc.scopeID, tc.wantCommit); err != nil {
					t.Fatalf("insert delta: %v", err)
				}
				if _, err := sqlDB.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, deltaGen, tc.scopeID); err != nil {
					t.Fatalf("activate delta: %v", err)
				}
				summary, err := store.ComputeChangedSinceDelta(ctx, changedsince.Filter{
					ScopeID: tc.scopeID, SinceGenerationID: tc.scopeID + "-prior", SampleLimit: 10,
				})
				if err != nil {
					t.Fatalf("ComputeChangedSinceDelta() error = %v", err)
				}
				if !summary.Unavailable || summary.UnavailableReason != changedsince.UnavailableBaselineNotComparable {
					t.Fatalf("summary = %+v, want baseline_not_comparable", summary)
				}
				if summary.CurrentDeltaBaseGenerationID != tc.wantBaseID || summary.CurrentDeltaBaseCommit != tc.wantCommit || summary.CurrentDeltaBaseReason != tc.wantReason {
					t.Fatalf("base detail = (%q, %q, %q), want (%q, %q, %q)",
						summary.CurrentDeltaBaseGenerationID, summary.CurrentDeltaBaseCommit, summary.CurrentDeltaBaseReason,
						tc.wantBaseID, tc.wantCommit, tc.wantReason)
				}
			})
		}
	})
}

// TestDeltaActiveNoRegressionExplainLive measures live Postgres EXPLAIN
// (ANALYZE, BUFFERS) plans and warm latencies for full-generation fast paths
// versus delta-active overlay paths (#8801 AC #3).
func TestDeltaActiveNoRegressionExplainLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()

	sqlDB, _ := openServiceLineageSchemaLive(ctx, t, "eshu_8801_noreg_explain")
	if err := ApplyBootstrap(ctx, SQLDB{DB: sqlDB}); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}

	const (
		fullScope  = "scope-bench-full"
		deltaScope = "scope-bench-delta"
		fileCount  = 300
	)
	baseTime := time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)

	// Seed full-active scope (prior full + current full) and delta-active scope (base full + active delta).
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status) VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active')`, []any{fullScope}},
		{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at) VALUES ('bf-prior', $1, 'snapshot', false, 'c1', now() - interval '2 hours', now() - interval '2 hours', 'superseded', now() - interval '2 hours', now() - interval '1 hour')`, []any{fullScope}},
		{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at) VALUES ('bf-active', $1, 'snapshot', false, 'c2', now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour')`, []any{fullScope}},
		{`UPDATE ingestion_scopes SET active_generation_id = 'bf-active' WHERE scope_id = $1`, []any{fullScope}},
		{`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status) VALUES ($1, 'repository', 'git', $1, 'git', 'p', now(), now(), 'active')`, []any{deltaScope}},
		{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha, observed_at, ingested_at, status, activated_at, superseded_at) VALUES ('bd-base', $1, 'snapshot', false, 'c1', now() - interval '2 hours', now() - interval '2 hours', 'superseded', now() - interval '2 hours', now() - interval '1 hour')`, []any{deltaScope}},
		{`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, is_delta, delta_baseline_commit_sha, delta_union_base_commit_sha, observed_at, ingested_at, status, activated_at) VALUES ('bd-delta', $1, 'snapshot', true, 'c1', 'c1', now() - interval '1 hour', now() - interval '1 hour', 'active', now() - interval '1 hour')`, []any{deltaScope}},
		{`UPDATE ingestion_scopes SET active_generation_id = 'bd-delta' WHERE scope_id = $1`, []any{deltaScope}},
	} {
		if _, err := sqlDB.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed bench scope: %v", err)
		}
	}

	for i := range fileCount {
		rel := fmt.Sprintf("pkg/f%03d.go", i)
		obs := baseTime.Add(time.Duration(i) * time.Second)
		v2 := "v1"
		if i < 5 {
			v2 = "v2"
		}
		insertCSFactLive(ctx, t, sqlDB, fullScope, "bf-prior", "file", "file:"+rel, false, map[string]any{"relative_path": rel, "v": "v1"})
		insertCSFactLive(ctx, t, sqlDB, fullScope, "bf-active", "file", "file:"+rel, false, map[string]any{"relative_path": rel, "v": v2})
		insertCSFactLive(ctx, t, sqlDB, deltaScope, "bd-base", "file", "file:"+rel, false, map[string]any{"relative_path": rel, "v": "v1"})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: fmt.Sprintf("bf-doc-%03d", i), scopeID: fullScope, generationID: "bf-active",
			stableKey: fmt.Sprintf("sd:%s:%03d", fullScope, i), docID: fmt.Sprintf("doc:%03d", i),
			repoID: fullScope, sourceKind: searchdocs.SourceKindRepositoryFile, path: rel, title: rel,
			labels: []string{"language:go"}, observedAt: obs,
		})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: fmt.Sprintf("bd-base-doc-%03d", i), scopeID: deltaScope, generationID: "bd-base",
			stableKey: fmt.Sprintf("sd:%s:base:%03d", deltaScope, i), docID: fmt.Sprintf("doc:%03d", i),
			repoID: deltaScope, sourceKind: searchdocs.SourceKindRepositoryFile, path: rel, title: rel,
			labels: []string{"language:go"}, observedAt: obs,
		})
	}
	changedPaths := []string{"pkg/f000.go", "pkg/f001.go", "pkg/f002.go", "pkg/f003.go", "pkg/f004.go"}
	insertCSFactLive(ctx, t, sqlDB, deltaScope, "bd-delta", "repository", "repo:"+deltaScope, false, map[string]any{
		"path": "/repo", "delta_generation": true, "delta_relative_paths": changedPaths,
	})
	for i, rel := range changedPaths {
		insertCSFactLive(ctx, t, sqlDB, deltaScope, "bd-delta", "file", "file:"+rel, false, map[string]any{"relative_path": rel, "v": "v2"})
		insertSearchDocFactLive(ctx, t, sqlDB, searchDocSeed{
			factID: fmt.Sprintf("bd-delta-doc-%03d", i), scopeID: deltaScope, generationID: "bd-delta",
			stableKey: fmt.Sprintf("sd:%s:delta:%03d", deltaScope, i), docID: fmt.Sprintf("doc:%03d", i),
			repoID: deltaScope, sourceKind: searchdocs.SourceKindRepositoryFile, path: rel, title: rel + " v2",
			labels: []string{"language:go"}, observedAt: baseTime.Add(time.Hour + time.Duration(i)*time.Second),
		})
	}
	if _, err := sqlDB.ExecContext(ctx, "ANALYZE ingestion_scopes, scope_generations, fact_records"); err != nil {
		t.Fatalf("ANALYZE: %v", err)
	}

	explain := func(label, q string, args ...any) string {
		rows, err := sqlDB.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, args...)
		if err != nil {
			t.Fatalf("EXPLAIN %s: %v", label, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan EXPLAIN %s: %v", label, err)
			}
			lines = append(lines, line)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("=== EXPLAIN %s ===\n%s", label, plan)
		return plan
	}

	fullDocQ, fullDocArgs := search.BuildEshuSearchDocumentQuery(search.NormalizeEshuSearchDocumentFilter(search.EshuSearchDocumentFilter{ScopeID: fullScope, Limit: 50}))
	fullDocPlan := explain("full ListActiveDocuments", fullDocQ, fullDocArgs...)
	if !strings.Contains(fullDocPlan, "Limit") || !strings.Contains(fullDocPlan, "Sort Key: fact.observed_at DESC, fact.fact_id") {
		t.Errorf("full ListActiveDocuments missing bounded ordered Limit plan")
	}

	deltaDocQ, deltaDocArgs := search.BuildEshuSearchDocumentDeltaOverlayQuery(
		search.NormalizeEshuSearchDocumentFilter(search.EshuSearchDocumentFilter{ScopeID: deltaScope, Limit: 50}),
		"bd-delta", "bd-base", changedPaths,
	)
	deltaDocPlan := explain("delta-active ListActiveDocuments", deltaDocQ, deltaDocArgs...)
	if !strings.Contains(deltaDocPlan, "Limit") || !strings.Contains(deltaDocPlan, "top-N heapsort") {
		t.Errorf("delta-active ListActiveDocuments missing SQL-bounded top-N Limit plan")
	}

	fullCSPlan := explain("full ComputeChangedSinceDelta", changedSinceDeltaQuery, fullScope, "bf-prior", "bf-active", 26)
	if !strings.Contains(fullCSPlan, "fact_records_changed_since_live_keys_idx") || !strings.Contains(fullCSPlan, "fact_records_changed_since_tombstone_keys_idx") {
		t.Errorf("full ComputeChangedSinceDelta missing changed-since partial indexes")
	}

	deltaCSPlan := explain("delta-active ComputeChangedSinceDelta", changedSinceDeltaActiveQuery, deltaScope, "bd-base", "bd-delta", "bd-base", changedPaths, 26)
	if !strings.Contains(deltaCSPlan, "fact_records_changed_since_live_keys_idx") || !strings.Contains(deltaCSPlan, "fact_records_changed_since_tombstone_keys_idx") {
		t.Errorf("delta-active ComputeChangedSinceDelta missing changed-since partial indexes")
	}

	measure := func(label string, iters int, fn func() error) {
		for range 3 {
			if err := fn(); err != nil {
				t.Fatalf("warmup %s: %v", label, err)
			}
		}
		samples := make([]time.Duration, 0, iters)
		for range iters {
			start := time.Now()
			if err := fn(); err != nil {
				t.Fatalf("measure %s: %v", label, err)
			}
			samples = append(samples, time.Since(start))
		}
		slices.Sort(samples)
		t.Logf("TIMING %s (n=%d): p50=%s p95=%s max=%s", label, iters, samples[len(samples)/2], samples[(len(samples)*95)/100], samples[len(samples)-1])
	}

	docStore := search.NewEshuSearchDocumentStore(SQLDB{DB: sqlDB})
	statusStore := statusstore.NewStatusStore(SQLDB{DB: sqlDB})
	measure("ListActiveDocuments(full)", 30, func() error {
		rows, err := docStore.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{ScopeID: fullScope, Limit: 50})
		if err != nil || len(rows) != 50 {
			return fmt.Errorf("got %d rows, err=%v", len(rows), err)
		}
		return nil
	})
	measure("ListActiveDocuments(delta-active)", 30, func() error {
		rows, err := docStore.ListActiveDocuments(ctx, search.EshuSearchDocumentFilter{ScopeID: deltaScope, Limit: 50})
		if err != nil || len(rows) != 50 {
			return fmt.Errorf("got %d rows, err=%v", len(rows), err)
		}
		return nil
	})
	measure("ComputeChangedSinceDelta(full->full)", 20, func() error {
		s, err := statusStore.ComputeChangedSinceDelta(ctx, changedsince.Filter{ScopeID: fullScope, SinceGenerationID: "bf-prior", SampleLimit: 25})
		if err != nil || s.Unavailable || s.Categories[0].Counts.Updated != 5 {
			return fmt.Errorf("summary=%+v err=%v", s, err)
		}
		return nil
	})
	measure("ComputeChangedSinceDelta(full->delta-active)", 20, func() error {
		s, err := statusStore.ComputeChangedSinceDelta(ctx, changedsince.Filter{ScopeID: deltaScope, SinceGenerationID: "bd-base", SampleLimit: 25})
		if err != nil || s.Unavailable || s.Categories[0].Counts.Updated != 5 {
			return fmt.Errorf("summary=%+v err=%v", s, err)
		}
		return nil
	})
}

func insertCSFactLive(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	scopeID, generationID, factKind, stableKey string,
	tombstone bool,
	payload map[string]any,
) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records
  (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key,
   observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $5, 'git', $5, now(), now(), $6, $7::jsonb)`,
		generationID+"/"+stableKey, scopeID, generationID, factKind, stableKey, tombstone, string(raw),
	); err != nil {
		t.Fatalf("insert fact %s/%s: %v", generationID, stableKey, err)
	}
}
