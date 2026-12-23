// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

const (
	envPruneScopeA = "scope:8989:a"
	envPruneGenA   = "generation:8989:a:active"
	envPruneScopeB = "scope:8989:b"
	envPruneGenB   = "generation:8989:b:active"
	envPruneScopeX = "scope:8989:x"
	envPruneGenX   = "generation:8989:x:active"
	envPruneTarget = "repository:8989:target"
	envPruneDecoy  = "repository:8989:decoy"
)

func envPruneRepo(slug string) string { return "repository:8989:" + slug }

// oldRuntimeEnvironmentMatchesSQL is the pre-#8989 environment-only CTE:
// exact-environment and padded-environment arms with no grant pruning.
// The differential derives every other CTE from the shipped template and
// splices only this block in, so drift outside the environment dimension
// cannot hide in a hand-copied oracle.
const oldRuntimeEnvironmentMatchesSQL = `runtime_environment_matches AS MATERIALIZED (
  SELECT scope_id, generation_id, payload
  FROM fact_records
  WHERE $3 <> ''
    AND fact_kind = 'reducer_ci_cd_run_correlation'
    AND domain_family = 'reducer_derived'
    AND is_tombstone = FALSE
    AND BTRIM(COALESCE(payload->>'outcome', '')) IN ('', 'exact', 'derived')
    AND LOWER(BTRIM(COALESCE(payload->>'provenance_only', ''))) <> 'true'
    AND jsonb_typeof(payload->'environment') = 'string'
    AND payload->>'environment' = $3

  UNION ALL

  SELECT scope_id, generation_id, payload
  FROM fact_records
  WHERE $3 <> ''
    AND fact_kind = 'reducer_ci_cd_run_correlation'
    AND domain_family = 'reducer_derived'
    AND is_tombstone = FALSE
    AND BTRIM(COALESCE(payload->>'outcome', '')) IN ('', 'exact', 'derived')
    AND LOWER(BTRIM(COALESCE(payload->>'provenance_only', ''))) <> 'true'
    AND jsonb_typeof(payload->'environment') = 'string'
    AND payload->>'environment' IS DISTINCT FROM $3
    AND payload->>'environment' IS DISTINCT FROM BTRIM(payload->>'environment')
    AND BTRIM(payload->>'environment') = $3
),
`

// oldRuntimeFilterCTE renders the shipped filter template with the
// pre-#8989 environment block spliced over the shipped one.
func oldRuntimeFilterCTE(t *testing.T) string {
	t.Helper()
	full := sprintfRuntimeFilterCTE("$1", "$2", "$3", "$4", "$5")
	startMarker := "runtime_environment_matches AS MATERIALIZED ("
	nextMarker := "runtime_kubernetes_environment_matches AS "
	start := strings.Index(full, startMarker)
	if start < 0 {
		t.Fatal("shipped filter text lost the environment CTE marker")
	}
	rest := strings.Index(full[start:], nextMarker)
	if rest < 0 {
		t.Fatal("shipped filter text lost the kubernetes CTE marker")
	}
	return full[:start] + oldRuntimeEnvironmentMatchesSQL + full[start+rest:]
}

func envPruneAllRepos() []string {
	slugs := []string{
		"u-exact", "u-padded-repo", "u-padded-env", "u-repoid", "u-repoid-padded",
		"u-payload-scope", "u-payload-git", "u-payload-git-padded",
		"u-related", "u-related-git", "u-related-padded",
		"u-conflict-high", "u-conflict-repoid", "u-both-padded",
		"u-scope-a", "u-scope-b",
		"u-envelope", "u-envelope-git", "u-envelope-gitpad", "u-envelope-padded",
	}
	out := make([]string, 0, len(slugs)+2)
	for _, slug := range slugs {
		out = append(out, envPruneRepo(slug))
	}
	return append(out, envPruneTarget, envPruneDecoy)
}

func envPruneWant(repos ...string) []string {
	out := make([]string, 0, len(repos))
	for _, repo := range repos {
		out = append(out, "environment|"+repo)
	}
	sort.Strings(out)
	return out
}

type envPruneCase struct {
	name      string
	env       string
	repos     []string
	scopes    []string
	want      []string
	checkWant bool
}

func envPruneCases() []envPruneCase {
	all := envPruneAllRepos()
	unrestricted := envPruneWant(append(append([]string{}, all...), envPruneScopeA)...)
	return []envPruneCase{
		{name: "unrestricted", env: "prod", want: unrestricted, checkWant: true},
		{name: "repos_all", env: "prod", repos: all, want: envPruneWant(all...), checkWant: true},
		{name: "repo_only_target", env: "prod", repos: []string{envPruneTarget}, want: envPruneWant(envPruneTarget), checkWant: true},
		{name: "repo_only_decoy", env: "prod", repos: []string{envPruneDecoy}, want: envPruneWant(envPruneDecoy), checkWant: true},
		{name: "scope_only_a", env: "prod", scopes: []string{envPruneScopeA}, want: envPruneWant(envPruneRepo("u-scope-a"), envPruneScopeA, envPruneTarget, envPruneDecoy), checkWant: true},
		{name: "scope_only_b", env: "prod", scopes: []string{envPruneScopeB}, want: envPruneWant(envPruneRepo("u-scope-b"), envPruneTarget), checkWant: true},
		{name: "mixed_decoy_scope_a", env: "prod", repos: []string{envPruneDecoy}, scopes: []string{envPruneScopeA}, want: envPruneWant(envPruneDecoy, envPruneRepo("u-scope-a"), envPruneScopeA, envPruneTarget), checkWant: true},
		{name: "mixed_target_scope_b", env: "prod", repos: []string{envPruneTarget}, scopes: []string{envPruneScopeB}, want: envPruneWant(envPruneTarget, envPruneRepo("u-scope-b")), checkWant: true},
		{name: "mixed_target_scope_a", env: "prod", repos: []string{envPruneTarget}, scopes: []string{envPruneScopeA}, want: envPruneWant(envPruneTarget, envPruneDecoy, envPruneRepo("u-scope-a"), envPruneScopeA), checkWant: true},
		{name: "mixed_decoy_scope_b", env: "prod", repos: []string{envPruneDecoy}, scopes: []string{envPruneScopeB}, want: envPruneWant(envPruneDecoy, envPruneRepo("u-scope-b"), envPruneTarget), checkWant: true},
		{name: "conflict_low_only", env: "prod", repos: []string{envPruneRepo("u-conflict-low"), envPruneRepo("u-conflict-low2"), envPruneRepo("u-conflict-scope")}, want: envPruneWant(), checkWant: true},
		{name: "conflict_high_only", env: "prod", repos: []string{envPruneRepo("u-conflict-high")}, want: envPruneWant(envPruneRepo("u-conflict-high")), checkWant: true},
		{name: "padded_repo_only", env: "prod", repos: []string{envPruneRepo("u-padded-repo"), envPruneRepo("u-both-padded")}, want: envPruneWant(envPruneRepo("u-padded-repo"), envPruneRepo("u-both-padded")), checkWant: true},
		{name: "related_only", env: "prod", repos: []string{envPruneRepo("u-related"), envPruneRepo("u-related-git"), envPruneRepo("u-related-padded")}, want: envPruneWant(envPruneRepo("u-related"), envPruneRepo("u-related-git"), envPruneRepo("u-related-padded")), checkWant: true},
		{name: "envelope_only", env: "prod", repos: []string{envPruneRepo("u-envelope"), envPruneRepo("u-envelope-git"), envPruneRepo("u-envelope-gitpad"), envPruneRepo("u-envelope-padded")}, want: envPruneWant(envPruneRepo("u-envelope"), envPruneRepo("u-envelope-git"), envPruneRepo("u-envelope-gitpad"), envPruneRepo("u-envelope-padded")), checkWant: true},
		{name: "env_qa_unrestricted", env: "qa", want: envPruneWant(envPruneRepo("u-wrong-env")), checkWant: true},
		{name: "env_qa_repo", env: "qa", repos: []string{envPruneRepo("u-wrong-env")}, want: envPruneWant(envPruneRepo("u-wrong-env")), checkWant: true},
		{name: "env_empty", env: "", repos: all, want: envPruneWant(), checkWant: true},
		{name: "repos_empty_string", env: "prod", repos: []string{""}, want: envPruneWant(), checkWant: true},
	}
}

func queryEnvPruneProbe(t *testing.T, ctx context.Context, probe *sql.Stmt, variant string, tc envPruneCase) []string {
	t.Helper()
	rows, err := probe.QueryContext(ctx, "", "", tc.env, array.Of(tc.repos), array.Of(tc.scopes))
	if err != nil {
		t.Fatalf("execute %s %s: %v", variant, tc.name, err)
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var kind, repo string
		if err := rows.Scan(&kind, &repo); err != nil {
			t.Fatalf("scan %s %s: %v", variant, tc.name, err)
		}
		out = append(out, kind+"|"+repo)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows %s %s: %v", variant, tc.name, err)
	}
	sort.Strings(out)
	return out
}

// seedRuntimeFilterEnvPruneCorpus seeds one uniquely decoded repository
// per discriminating shape, so a dropped arm loses a visible row even
// though runtime_filter_repositories collapses with DISTINCT.
func seedRuntimeFilterEnvPruneCorpus(t *testing.T, ctx context.Context, tx *sql.Tx) {
	t.Helper()
	envelopeRepo := envPruneRepo("u-envelope")
	envelopeGit := "git-repository-scope:" + envPruneRepo("u-envelope-git")
	envelopeGitPad := "git-repository-scope:  " + envPruneRepo("u-envelope-gitpad")
	envelopePadded := envPruneRepo("u-envelope-padded") + " "
	scopes := []struct{ scopeID, generationID string }{
		{envPruneScopeA, envPruneGenA},
		{envPruneScopeB, envPruneGenB},
		{envPruneScopeX, envPruneGenX},
		{envelopeRepo, "generation:8989:envelope:active"},
		{envelopeGit, "generation:8989:envelope-git:active"},
		{envelopeGitPad, "generation:8989:envelope-gitpad:active"},
		{envelopePadded, "generation:8989:envelope-padded:active"},
	}
	genByScope := map[string]string{}
	for _, scope := range scopes {
		genByScope[scope.scopeID] = scope.generationID
		if _, err := tx.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload
) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', '{}'::jsonb)`, scope.scopeID); err != nil {
			t.Fatalf("insert scope %q: %v", scope.scopeID, err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, activated_at, payload
) VALUES ($1, $2, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb)`, scope.generationID, scope.scopeID); err != nil {
			t.Fatalf("insert generation %s: %v", scope.generationID, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, scope.generationID, scope.scopeID); err != nil {
			t.Fatalf("activate generation %s: %v", scope.generationID, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, observed_at, ingested_at,
  status, superseded_at, payload
) VALUES ('generation:8989:a:stale', $1, 'synthetic', NOW(), NOW(), 'superseded', NOW(), '{}'::jsonb)`, envPruneScopeA); err != nil {
		t.Fatalf("insert stale generation: %v", err)
	}
	prod := func(payload map[string]any) map[string]any {
		if _, ok := payload["environment"]; !ok {
			payload["environment"] = "prod"
		}
		if _, ok := payload["outcome"]; !ok {
			payload["outcome"] = "exact"
		}
		return payload
	}
	type seed struct {
		id        string
		scope     string
		gen       string
		tombstone bool
		payload   map[string]any
	}
	x := func(id string, payload map[string]any) seed {
		return seed{id: id, scope: envPruneScopeX, gen: envPruneGenX, payload: prod(payload)}
	}
	seeds := []seed{
		x("fact:8989:u-exact", map[string]any{"repository_id": envPruneRepo("u-exact")}),
		x("fact:8989:u-padded-repo", map[string]any{"repository_id": "  " + envPruneRepo("u-padded-repo") + "  "}),
		x("fact:8989:u-padded-env", map[string]any{"repository_id": envPruneRepo("u-padded-env"), "environment": "  prod  "}),
		x("fact:8989:u-repoid", map[string]any{"repo_id": envPruneRepo("u-repoid")}),
		x("fact:8989:u-repoid-padded", map[string]any{"repo_id": "  " + envPruneRepo("u-repoid-padded") + "  "}),
		x("fact:8989:u-payload-scope", map[string]any{"scope_id": envPruneRepo("u-payload-scope")}),
		x("fact:8989:u-payload-git", map[string]any{"scope_id": "git-repository-scope:" + envPruneRepo("u-payload-git")}),
		x("fact:8989:u-payload-git-padded", map[string]any{"scope_id": "  git-repository-scope:" + envPruneRepo("u-payload-git-padded") + "  "}),
		x("fact:8989:u-related", map[string]any{"related_scope_ids": []string{envPruneRepo("u-related")}}),
		x("fact:8989:u-related-git", map[string]any{"related_scope_ids": []string{"git-repository-scope:" + envPruneRepo("u-related-git")}}),
		x("fact:8989:u-related-padded", map[string]any{"related_scope_ids": []string{"  " + envPruneRepo("u-related-padded") + "  "}}),
		x("fact:8989:u-conflict-high", map[string]any{"repository_id": envPruneRepo("u-conflict-high"), "repo_id": envPruneRepo("u-conflict-low"), "scope_id": envPruneRepo("u-conflict-low2"), "related_scope_ids": []string{envPruneRepo("u-conflict-low3")}}),
		x("fact:8989:u-conflict-repoid", map[string]any{"repo_id": envPruneRepo("u-conflict-repoid"), "scope_id": envPruneRepo("u-conflict-scope")}),
		x("fact:8989:u-both-padded", map[string]any{"repository_id": "  " + envPruneRepo("u-both-padded") + "  ", "environment": "  prod  "}),
		x("fact:8989:u-wrong-env", map[string]any{"repository_id": envPruneRepo("u-wrong-env"), "environment": "qa"}),
		x("fact:8989:u-prov", map[string]any{"repository_id": envPruneRepo("u-prov"), "provenance_only": "true"}),
		x("fact:8989:u-bad-outcome", map[string]any{"repository_id": envPruneRepo("u-bad-outcome"), "outcome": "rejected"}),
		x("fact:8989:u-nonstring-env", map[string]any{"repository_id": envPruneRepo("u-nonstring-env"), "environment": 123}),
		{id: "fact:8989:u-tombstone", scope: envPruneScopeX, gen: envPruneGenX, tombstone: true, payload: prod(map[string]any{"repository_id": envPruneRepo("u-tombstone")})},
		{id: "fact:8989:u-scope-a", scope: envPruneScopeA, gen: envPruneGenA, payload: prod(map[string]any{"repository_id": envPruneRepo("u-scope-a")})},
		{id: "fact:8989:u-scope-b", scope: envPruneScopeB, gen: envPruneGenB, payload: prod(map[string]any{"repository_id": envPruneRepo("u-scope-b")})},
		{id: "fact:8989:scope-a-no-anchor", scope: envPruneScopeA, gen: envPruneGenA, payload: prod(map[string]any{})},
		{id: "fact:8989:u-inactive", scope: envPruneScopeA, gen: "generation:8989:a:stale", payload: prod(map[string]any{"repository_id": envPruneRepo("u-inactive")})},
		{id: "fact:8989:u-envelope", scope: envelopeRepo, gen: genByScope[envelopeRepo], payload: prod(map[string]any{})},
		{id: "fact:8989:u-envelope-git", scope: envelopeGit, gen: genByScope[envelopeGit], payload: prod(map[string]any{})},
		{id: "fact:8989:u-envelope-gitpad", scope: envelopeGitPad, gen: genByScope[envelopeGitPad], payload: prod(map[string]any{})},
		{id: "fact:8989:u-envelope-padded", scope: envelopePadded, gen: genByScope[envelopePadded], payload: prod(map[string]any{})},
		{id: "fact:8989:target-a", scope: envPruneScopeA, gen: envPruneGenA, payload: prod(map[string]any{"repository_id": envPruneTarget})},
		{id: "fact:8989:target-b", scope: envPruneScopeB, gen: envPruneGenB, payload: prod(map[string]any{"repository_id": envPruneTarget})},
		{id: "fact:8989:decoy-a", scope: envPruneScopeA, gen: envPruneGenA, payload: prod(map[string]any{"repository_id": envPruneDecoy})},
		x("fact:8989:decoy-conflict", map[string]any{"repository_id": envPruneDecoy, "repo_id": envPruneTarget}),
	}
	for _, s := range seeds {
		payloadJSON, err := json.Marshal(s.payload)
		if err != nil {
			t.Fatalf("marshal fact %s: %v", s.id, err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
  source_system, source_fact_key, observed_at, ingested_at,
  is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, 'reducer_ci_cd_run_correlation', $1, 'synthetic', $1, NOW(), NOW(), $4, $5::jsonb, fact_domain_family('reducer_ci_cd_run_correlation'))`,
			s.id, s.scope, s.gen, s.tombstone, string(payloadJSON)); err != nil {
			t.Fatalf("insert fact %s: %v", s.id, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("analyze seeded facts: %v", err)
	}
}
