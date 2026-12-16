// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

const retirementsRoute = "/api/v0/admin/repository-retirements"

// retirementSeed names one planted repository: its git default-branch scope,
// its derived go-reachability scope, and the selector the catalog matches.
type retirementSeed struct {
	repo, name, scope, derived string
}

func (s retirementSeed) scopes() []string { return []string{s.derived, s.scope} }

// seededTables are the tables the fixture plants rows in, each with the
// predicate (over $1 repository id, $2 scope ids) that finds them.
var seededTables = map[string]string{
	"ingestion_scopes":                              "scope_id = ANY($2)",
	"scope_generations":                             "scope_id = ANY($2)",
	"fact_records":                                  "scope_id = ANY($2)",
	"fact_work_items":                               "scope_id = ANY($2)",
	"fact_work_item_leases":                         "scope_id = ANY($2)",
	"package_registry_identity_keys":                "scope_id = ANY($2)",
	"package_manifest_consumption_key_dirty_scopes": "scope_id = ANY($2)",
	"supply_chain_impact_scope_pass_state":          "scope_id = ANY($2)",
	"supply_chain_impact_asset_dirty_triggers":      "asset_scope_id = ANY($2)",
	"repository_reindex_requests":                   "scope_id = ANY($2)",
	"relationship_generations":                      "scope = ANY($2)",
	"shared_projection_intents":                     "repository_id = $1",
	"content_files":                                 "repo_id = $1",
	"content_entities":                              "repo_id = $1",
	"repository_content_coverage_summaries":         "repo_id = $1",
	"infra_resource_entity_dirty_repos":             "repo_id = $1",
}

// seedRetirement plants, under prefix p, one repository that fires every
// trigger the route can reach: a default-branch git scope and its derived
// go-reachability scope, each with an active generation, a
// package_registry.package fact and its identity key, projector and reducer
// work; on the git scope an expired claimed container_image_identity reducer
// row with its lease mirror, a content file, a TerraformResource content
// entity (whose insert marks the repository infra-dirty), a reindex request,
// a shared intent, a relationship generation and an impact pass-state row. It
// plants no consumption dirty mark: the cascade's fact_records trigger writes
// one per scope, as the table owner, and the purge deletes them.
func (db *liveDatabase) seedRetirement(t *testing.T, p string) retirementSeed {
	t.Helper()
	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	s := retirementSeed{repo: p + "-repo", name: p + "-name"}
	s.scope = scope.GitRepositoryScopePrefix + s.repo
	s.derived = "go-reachability://" + s.repo
	for _, sc := range []struct{ id, kind, part string }{{s.scope, "repository", s.repo}, {s.derived, "derived", p + "-fairness"}} {
		payload := `{}`
		if sc.kind == "repository" {
			raw, _ := json.Marshal(map[string]string{"repo_id": s.repo, "name": s.name})
			payload = string(raw)
		}
		gen := sc.id + "-gen"
		db.exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'git', $1, 'git', $3, $4, $4, 'active', $5::jsonb)`, sc.id, sc.kind, sc.part, now, payload)
		db.exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'test', $3, $3, 'active', '{}'::jsonb)`, gen, sc.id, now)
		db.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, sc.id, gen)
		db.exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
    source_fact_key, observed_at, ingested_at, domain_family)
VALUES ($1, $2, $3, 'package_registry.package', $1, 'git', $1, $4, $4, fact_domain_family('package_registry.package'))`, sc.id+"-fact", sc.id, gen, now)
		db.exec(`INSERT INTO package_registry_identity_keys (fact_id, scope_id, generation_id, ecosystem, package_name, package_id)
VALUES ($1, $2, $3, 'npm', 'pkg', 'npm://pkg')`, sc.id+"-fact", sc.id, gen)
		for _, stage := range []string{"projector", "reducer"} {
			db.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, failure_message,
    created_at, updated_at)
VALUES ($1, $2, $3, $4, 'source_local', 'pending', 'prior', $5, $5)`, sc.id+"-"+stage, sc.id, gen, stage, past)
		}
	}
	gen := s.scope + "-gen"
	claimed := s.scope + "-claimed"
	db.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_key, status,
    attempt_count, lease_owner, claim_until, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', 'container_image_identity', $1, 'claimed', 1, 'w', $4, $4, $4)`, claimed, s.scope, gen, past)
	db.exec(`INSERT INTO fact_work_item_leases (work_item_id, stage, scope_id, lease_owner, claim_until, last_attempt_at)
VALUES ($1, 'reducer', $2, 'w', $3, $3)`, claimed, s.scope, past)
	db.exec(`INSERT INTO content_files (repo_id, relative_path, content, content_hash, line_count, indexed_at)
VALUES ($1, 'main.tf', 'x', 'h', 1, $2)`, s.repo, now)
	db.exec(`INSERT INTO content_entities (entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line,
    source_cache, indexed_at)
VALUES ($1, $2, 'main.tf', 'TerraformResource', 'r', 1, 1, '', $3)`, p+"-entity", s.repo, now)
	db.exec(`INSERT INTO repository_content_coverage_summaries (repo_id, file_count, entity_count, file_indexed_at, entity_indexed_at,
    languages, entity_types, updated_at)
VALUES ($1, 1, 1, $2, $2, '[{"language":"hcl","file_count":1}]'::jsonb, '[{"entity_type":"TerraformResource","count":1}]'::jsonb, $2)`, s.repo, now)
	db.exec(`INSERT INTO repository_reindex_requests (scope_id, requested_at) VALUES ($1, $2)`, s.scope, now)
	db.exec(`INSERT INTO shared_projection_intents (intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
    repository_id, source_run_id, generation_id, payload, created_at)
VALUES ($1, 'repo_dependency', 'p0', $2, $1, $3, $1, $4, '{}'::jsonb, $5)`, p+"-intent", s.scope, s.repo, gen, now)
	db.exec(`INSERT INTO relationship_generations (generation_id, scope, status, created_at) VALUES ($1, $2, 'active', $3)`,
		p+"-rel-gen", s.scope, now)
	db.exec(`INSERT INTO supply_chain_impact_scope_pass_state (scope_id, fencing_token, partial_evidence, last_pass_at, updated_at)
VALUES ($1, 1, FALSE, $2, $2)`, s.scope, now)
	db.exec(`INSERT INTO supply_chain_impact_asset_dirty_triggers (asset_scope_id, dirty_version, trigger_reason, source_scope_id, enqueued_at, updated_at, coalesced_count)
VALUES ($1, 1, 'catalog_change', 'vuln://feed', $2, $2, 1)`, s.scope, now)
	return s
}

// seededCounts counts the fixture's rows per seeded table.
func (db *liveDatabase) seededCounts(t *testing.T, s retirementSeed) map[string]int {
	t.Helper()
	parts := make([]string, 0, len(seededTables))
	for table, where := range seededTables {
		parts = append(parts, `SELECT '`+table+`', count(*) FROM `+table+` WHERE `+where)
	}
	rows, err := db.admin.QueryContext(db.ctx, strings.Join(parts, " UNION ALL "),
		s.repo, s.scopes())
	if err != nil {
		t.Fatalf("count seeded rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var table string
		var n int
		if err := rows.Scan(&table, &n); err != nil {
			t.Fatalf("scan seeded count: %v", err)
		}
		out[table] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("count seeded rows: %v", err)
	}
	return out
}

// tombstone reads the repository's tombstone as "state/phase", or "" when
// none exists, and fails when more than one does.
func (db *liveDatabase) tombstone(t *testing.T, s retirementSeed) string {
	t.Helper()
	var n int
	var state string
	if err := db.admin.QueryRowContext(db.ctx, `SELECT count(*), coalesce(max(state || '/' || phase), '')
FROM repository_retirements WHERE repo_id = $1`, s.repo).Scan(&n, &state); err != nil {
		t.Fatalf("read tombstone: %v", err)
	}
	if n > 1 {
		t.Fatalf("repository %s has %d tombstones, want at most 1", s.repo, n)
	}
	return state
}

// ledger reads the completed tombstone's rows_deleted ledger.
func (db *liveDatabase) ledger(t *testing.T, s retirementSeed) map[string]int {
	t.Helper()
	var raw []byte
	err := db.admin.QueryRowContext(db.ctx, `SELECT rows_deleted FROM repository_retirements WHERE repo_id = $1`, s.repo).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	out := map[string]int{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode ledger %s: %v", raw, err)
	}
	return out
}

// supersededGenerations counts the seed's superseded generations.
func (db *liveDatabase) supersededGenerations(t *testing.T, s retirementSeed) int {
	t.Helper()
	var n int
	if err := db.admin.QueryRowContext(db.ctx, `SELECT count(*) FROM scope_generations WHERE scope_id = ANY($1) AND status = 'superseded'`,
		s.scopes()).Scan(&n); err != nil {
		t.Fatalf("count superseded generations: %v", err)
	}
	return n
}

// retirementStage names how far a failed request got, from durable state
// alone: "catalog or mark" (no tombstone), "fence" (an open tombstone and no
// superseded generation) or "purge" (a fenced repository whose rows remain).
func (db *liveDatabase) retirementStage(t *testing.T, s retirementSeed) string {
	t.Helper()
	switch tomb := db.tombstone(t, s); {
	case tomb == "":
		return "catalog or mark"
	case tomb != "pending/fenced":
		t.Fatalf("tombstone %s after a denied request, want pending/fenced", tomb)
	case db.supersededGenerations(t, s) == 0:
		return "fence"
	}
	return "purge"
}

// requireRetired fails unless every seeded row is gone and the tombstone is
// complete/done.
func requireRetired(t *testing.T, db *liveDatabase, s retirementSeed) {
	t.Helper()
	if tomb := db.tombstone(t, s); tomb != "complete/done" {
		t.Fatalf("tombstone of %s = %q, want complete/done", s.repo, tomb)
	}
	for table, n := range db.seededCounts(t, s) {
		if n != 0 {
			t.Fatalf("%s still holds %d rows of %s after the retirement", table, n, s.repo)
		}
	}
}

// requireNothingPurged fails unless every seeded row is still present and no
// tombstone is complete.
func requireNothingPurged(t *testing.T, db *liveDatabase, s retirementSeed, before map[string]int) {
	t.Helper()
	if tomb := db.tombstone(t, s); tomb == "complete/done" {
		t.Fatalf("tombstone of %s completed after a denied request", s.repo)
	}
	after := db.seededCounts(t, s)
	for _, table := range []string{"ingestion_scopes", "scope_generations", "fact_records", "content_files", "content_entities", "repository_content_coverage_summaries"} {
		if after[table] != before[table] {
			t.Fatalf("%s rows of %s went from %d to %d after a denied request", table, s.repo, before[table], after[table])
		}
	}
}

// retireBody is the request body for the selectors under key.
func retireBody(key string, selectors ...string) map[string]any {
	return map[string]any{"repositories": selectors, "reason": "least-privilege proof", "idempotency_key": key}
}

// retirementOutcomes returns repository_id -> outcome from a reply.
func retirementOutcomes(r adminReply) map[string]string {
	out := map[string]string{}
	entries, _ := r.body["retirements"].([]any)
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		id, _ := entry["repository_id"].(string)
		outcome, _ := entry["outcome"].(string)
		out[id] = outcome
	}
	return out
}

// retirementBlockedReason returns the blocked_reason of the entry for repo,
// empty when the entry has none.
func retirementBlockedReason(r adminReply, repo string) string {
	entries, _ := r.body["retirements"].([]any)
	for _, raw := range entries {
		entry, _ := raw.(map[string]any)
		if id, _ := entry["repository_id"].(string); id == repo {
			reason, _ := entry["blocked_reason"].(string)
			return reason
		}
	}
	return ""
}

// requireCompleted fails unless r is a 202 whose duplicate flag is dup and
// that names every seed completed.
func requireCompleted(t *testing.T, what string, r adminReply, dup bool, seeds ...retirementSeed) {
	t.Helper()
	requireReply(t, what, r, 202)
	want := map[string]string{}
	for _, s := range seeds {
		want[s.repo] = "completed"
	}
	if got := retirementOutcomes(r); !maps.Equal(got, want) || r.duplicate() != dup {
		t.Fatalf("%s: %s, want %v with duplicate=%t", what, r.raw, want, dup)
	}
}
