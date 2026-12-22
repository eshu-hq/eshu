// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10101 disposable PostgreSQL proof that the Terragrunt remote_state, local-candidate, and filtered tfstate discovery readers overlay a delta-active git scope's base full generation (delta-untouched, delta-added, delta-deleted, tombstone) and skip base scans when no scope is delta-active; reads ESHU_TFSTATE_DRIFT_OVERLAY_PROOF_DSN with its disposable opt-in
//eshu:readiness:env ESHU_TFSTATE_DRIFT_OVERLAY_PROOF_DISPOSABLE ESHU_TFSTATE_DRIFT_OVERLAY_PROOF_DSN

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

type discoveryOverlaySeedFact struct {
	factID    string
	factKind  string
	stableKey string
	tombstone bool
	payload   string
}

func seedDiscoveryOverlayLiveFixture(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	now := time.Now().UTC()
	exec := func(what, statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, statement, args...); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	exec("seed config scope", `
INSERT INTO ingestion_scopes
    (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ('repository:repo-drift', 'repository', 'git', 'repo-drift', 'git', 'repo-drift', $1, $1, 'active', 'gen-full', '{}'::jsonb)`, now)
	exec("seed gen-full", `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, source_commit_sha, observed_at, ingested_at, activated_at, status, payload)
VALUES ('gen-full', 'repository:repo-drift', 'sync', 'commit-full', $1, $1, $1, 'active', '{}'::jsonb)`, now)

	seedDiscoveryOverlayFacts(t, ctx, database, "gen-full", []discoveryOverlaySeedFact{
		{
			factID:    "fact-full-repo",
			factKind:  "repository",
			stableKey: "repository:repo-drift",
			payload:   `{"repo_id":"repo-drift","local_path":"/repo"}`,
		},
		{
			factID:    "fact-full-backend",
			factKind:  "file",
			stableKey: "file:repo-drift:backend.tf",
			payload: `{"repo_id":"repo-drift","relative_path":"backend.tf","parsed_file_data":{` +
				`"terraform_backends":[{"backend_kind":"s3","bucket":"drift-bucket","bucket_is_literal":true,` +
				`"key":"envs/prod.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true}],` +
				`"terraform_variables":[],"terraform_locals":[]}}`,
		},
		{
			factID:    "fact-full-terragrunt",
			factKind:  "file",
			stableKey: "file:repo-drift:live/prod/terragrunt.hcl",
			payload: `{"repo_id":"repo-drift","relative_path":"live/prod/terragrunt.hcl","parsed_file_data":{` +
				`"terragrunt_remote_states":[{"backend_kind":"s3","bucket":"drift-bucket","bucket_is_literal":true,` +
				`"key":"tg/prod.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"resolved_from":"self"}]}}`,
		},
		{
			factID:    "fact-full-local",
			factKind:  "terraform_state_candidate",
			stableKey: "terraform_state_candidate:repo-drift:prod-hash",
			payload:   `{"repo_id":"repo-drift","relative_path":"env/prod/terraform.tfstate"}`,
		},
	})
}

func seedDiscoveryOverlayFacts(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	generationID string,
	facts []discoveryOverlaySeedFact,
) {
	t.Helper()
	now := time.Now().UTC()
	for _, f := range facts {
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_records
    (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, 'repository:repo-drift', $2, $3, fact_domain_family($3), $4, 'git', $4, $5, $5, $6, $7::jsonb)`,
			f.factID, generationID, f.factKind, f.stableKey, now, f.tombstone, f.payload); err != nil {
			t.Fatalf("seed fact %s: %v", f.factID, err)
		}
	}
}

func seedDiscoveryOverlayDelta(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	generationID string,
	commit string,
	repositoryPayload string,
	facts []discoveryOverlaySeedFact,
) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations
    (generation_id, scope_id, trigger_kind, is_delta, source_commit_sha,
     delta_baseline_commit_sha, delta_union_base_commit_sha,
     observed_at, ingested_at, status, payload)
VALUES ($1, 'repository:repo-drift', 'sync', true, $2,
        'commit-full', 'commit-full', $3, $3, 'pending', '{}'::jsonb)`,
		generationID, commit, now); err != nil {
		t.Fatalf("seed %s: %v", generationID, err)
	}
	all := append([]discoveryOverlaySeedFact{{
		factID:    "fact-" + generationID + "-repo",
		factKind:  "repository",
		stableKey: "repository:repo-drift",
		payload:   repositoryPayload,
	}}, facts...)
	seedDiscoveryOverlayFacts(t, ctx, database, generationID, all)
}

func discoveryCandidateLocators(candidates []terraformstate.DiscoveryCandidate) []string {
	locators := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		locators = append(locators, candidate.State.Locator)
	}
	slices.Sort(locators)
	return locators
}

func requireDiscoveryLocators(t *testing.T, label string, got []terraformstate.DiscoveryCandidate, want []string) {
	t.Helper()
	gotLocators := discoveryCandidateLocators(got)
	wantSorted := slices.Clone(want)
	slices.Sort(wantSorted)
	if !slices.Equal(gotLocators, wantSorted) {
		t.Fatalf("%s: locators = %v, want %v", label, gotLocators, wantSorted)
	}
}

func (f *driftOverlayLiveFixture) requireFilteredReadMetricCount(want uint64) {
	f.t.Helper()
	var metrics metricdata.ResourceMetrics
	if err := f.reader.Collect(f.ctx, &metrics); err != nil {
		f.t.Fatalf("collect metrics: %v", err)
	}
	var got uint64
	for _, scope := range metrics.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "eshu_dp_terraform_backend_canonical_read_duration_seconds" {
				continue
			}
			hist, ok := metric.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			for _, point := range hist.DataPoints {
				attrs := map[string]string{}
				for _, attr := range point.Attributes.ToSlice() {
					attrs[string(attr.Key)] = attr.Value.String()
				}
				if attrs["read"] == "filtered" && attrs["outcome"] == "success" {
					got += point.Count
				}
			}
		}
	}
	if got < want {
		f.t.Fatalf("eshu_dp_terraform_backend_canonical_read_duration_seconds{read=\"filtered\",outcome=\"success\"} count = %d, want >= %d", got, want)
	}
}

// TestTerraformStateDiscoveryOverlayReadsLive is the live PostgreSQL proof for
// #10101: Terragrunt remote_state, local-candidate, and filtered discovery
// readers overlay a delta-active git scope's base full generation through the
// shared #10006 helper without running base scans when no scope is delta-active.
//
//   - base (full active): all three base candidates resolve on repo-scoped
//     discovery and both S3 candidates resolve on filtered-only discovery;
//     zero overlay statements run.
//   - delta-untouched (delta touching only outputs.tf active): all base
//     candidates survive across every leg, overlay engaged.
//   - delta-added (delta adding new backend, terragrunt, and local state
//     candidates): both base and delta-added candidates surface.
//   - delta-deleted (delta deleting all three base paths): zero candidates
//     return across every leg (no resurrection).
//   - delta-tombstone (delta tombstoning all three base keys): zero candidates
//     return across every leg (no resurrection).
func TestTerraformStateDiscoveryOverlayReadsLive(t *testing.T) {
	f := openDriftOverlayLiveFixture(t)
	ctx := f.ctx
	seedDiscoveryOverlayLiveFixture(t, ctx, f.database)

	const (
		configScope = "repository:repo-drift"
		repoID      = "repo-drift"
	)

	repoQuery := terraformstate.DiscoveryQuery{
		RepoIDs:                     []string{repoID},
		IncludeLocalStateCandidates: true,
		ApprovedLocalCandidates: []terraformstate.LocalStateCandidateRef{
			{RepoID: repoID, RelativePath: "env/prod/terraform.tfstate", TargetScopeID: "aws-prod"},
			{RepoID: repoID, RelativePath: "env/added/terraform.tfstate", TargetScopeID: "aws-prod"},
		},
	}
	filterQuery := terraformstate.DiscoveryQuery{
		BackendFilters: []terraformstate.DiscoveryBackendFilter{{
			TargetScopeID: "aws-prod",
			BackendKind:   terraformstate.BackendS3,
			Bucket:        "drift-bucket",
			Region:        "us-east-1",
		}},
	}

	checkPhase := func(phase string, wantOverlay bool, wantRepoLocators, wantFilterLocators []string) {
		t.Helper()

		f.counter.reset()
		repoCandidates, err := f.overlay.TerraformStateCandidates(ctx, repoQuery)
		if err != nil {
			t.Fatalf("%s (repo): TerraformStateCandidates() error = %v", phase, err)
		}
		requireDiscoveryLocators(t, phase+" (repo)", repoCandidates, wantRepoLocators)
		f.requireStatementMix(phase+" (repo)", wantOverlay)

		f.counter.reset()
		filterCandidates, err := f.overlay.TerraformStateCandidates(ctx, filterQuery)
		if err != nil {
			t.Fatalf("%s (filter): TerraformStateCandidates() error = %v", phase, err)
		}
		requireDiscoveryLocators(t, phase+" (filter)", filterCandidates, wantFilterLocators)
		for _, candidate := range filterCandidates {
			if candidate.TargetScopeID != "aws-prod" {
				t.Errorf("%s (filter): candidate %q TargetScopeID = %q, want aws-prod", phase, candidate.State.Locator, candidate.TargetScopeID)
			}
		}
		f.requireStatementMix(phase+" (filter)", wantOverlay)
	}

	baseRepoWant := []string{
		"s3://drift-bucket/envs/prod.tfstate",
		"s3://drift-bucket/tg/prod.tfstate",
		"/repo/env/prod/terraform.tfstate",
	}
	baseFilterWant := []string{
		"s3://drift-bucket/envs/prod.tfstate",
		"s3://drift-bucket/tg/prod.tfstate",
	}

	// Phase 1: full generation active — zero overlay statements.
	checkPhase("base", false, baseRepoWant, baseFilterWant)
	logDiscoveryOverlayPlans(t, ctx, f.database, "base(no-delta)", false, []string{repoID}, filterQuery.BackendFilters)

	// Phase 2: delta touching only outputs.tf — all base rows survive.
	seedDiscoveryOverlayDelta(t, ctx, f.database, "gen-delta-1", "commit-delta-1",
		`{"repo_id":"repo-drift","local_path":"/repo","delta_generation":true,`+
			`"delta_relative_paths":["outputs.tf"],"delta_deleted_relative_paths":[]}`,
		[]discoveryOverlaySeedFact{{
			factID:    "fact-d1-outputs",
			factKind:  "file",
			stableKey: "file:repo-drift:outputs.tf",
			payload:   `{"repo_id":"repo-drift","relative_path":"outputs.tf","parsed_file_data":{}}`,
		}})
	activateDriftOverlayGeneration(t, ctx, f.database, configScope, "gen-full", "gen-delta-1")
	checkPhase("delta-untouched", true, baseRepoWant, baseFilterWant)

	// Phase 3: delta adding a backend, terragrunt, and local state candidate.
	seedDiscoveryOverlayDelta(t, ctx, f.database, "gen-delta-2", "commit-delta-2",
		`{"repo_id":"repo-drift","local_path":"/repo","delta_generation":true,`+
			`"delta_relative_paths":["backend_added.tf","live/staging/terragrunt.hcl","env/added/terraform.tfstate"],`+
			`"delta_deleted_relative_paths":[]}`,
		[]discoveryOverlaySeedFact{
			{
				factID:    "fact-d2-backend",
				factKind:  "file",
				stableKey: "file:repo-drift:backend_added.tf",
				payload: `{"repo_id":"repo-drift","relative_path":"backend_added.tf","parsed_file_data":{` +
					`"terraform_backends":[{"backend_kind":"s3","bucket":"drift-bucket","bucket_is_literal":true,` +
					`"key":"envs/staging.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true}],` +
					`"terraform_variables":[],"terraform_locals":[]}}`,
			},
			{
				factID:    "fact-d2-terragrunt",
				factKind:  "file",
				stableKey: "file:repo-drift:live/staging/terragrunt.hcl",
				payload: `{"repo_id":"repo-drift","relative_path":"live/staging/terragrunt.hcl","parsed_file_data":{` +
					`"terragrunt_remote_states":[{"backend_kind":"s3","bucket":"drift-bucket","bucket_is_literal":true,` +
					`"key":"tg/staging.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true,"resolved_from":"self"}]}}`,
			},
			{
				factID:    "fact-d2-local",
				factKind:  "terraform_state_candidate",
				stableKey: "terraform_state_candidate:repo-drift:added-hash",
				payload:   `{"repo_id":"repo-drift","relative_path":"env/added/terraform.tfstate"}`,
			},
		})
	activateDriftOverlayGeneration(t, ctx, f.database, configScope, "gen-delta-1", "gen-delta-2")
	checkPhase("delta-added", true,
		append(slices.Clone(baseRepoWant),
			"s3://drift-bucket/envs/staging.tfstate",
			"s3://drift-bucket/tg/staging.tfstate",
			"/repo/env/added/terraform.tfstate",
		),
		append(slices.Clone(baseFilterWant),
			"s3://drift-bucket/envs/staging.tfstate",
			"s3://drift-bucket/tg/staging.tfstate",
		),
	)

	// Phase 4: delta deleting all three base paths via delta_deleted_relative_paths.
	seedDiscoveryOverlayDelta(t, ctx, f.database, "gen-delta-3", "commit-delta-3",
		`{"repo_id":"repo-drift","local_path":"/repo","delta_generation":true,`+
			`"delta_relative_paths":["outputs.tf"],`+
			`"delta_deleted_relative_paths":["backend.tf","live/prod/terragrunt.hcl","env/prod/terraform.tfstate"]}`,
		[]discoveryOverlaySeedFact{{
			factID:    "fact-d3-outputs",
			factKind:  "file",
			stableKey: "file:repo-drift:outputs.tf",
			payload:   `{"repo_id":"repo-drift","relative_path":"outputs.tf","parsed_file_data":{}}`,
		}})
	activateDriftOverlayGeneration(t, ctx, f.database, configScope, "gen-delta-2", "gen-delta-3")
	checkPhase("delta-deleted", true, nil, nil)

	// Phase 5: delta tombstoning all three base keys via is_tombstone = true.
	seedDiscoveryOverlayDelta(t, ctx, f.database, "gen-delta-4", "commit-delta-4",
		`{"repo_id":"repo-drift","local_path":"/repo","delta_generation":true,`+
			`"delta_relative_paths":["outputs.tf"],"delta_deleted_relative_paths":[]}`,
		[]discoveryOverlaySeedFact{
			{
				factID:    "fact-d4-outputs",
				factKind:  "file",
				stableKey: "file:repo-drift:outputs.tf",
				payload:   `{"repo_id":"repo-drift","relative_path":"outputs.tf","parsed_file_data":{}}`,
			},
			{
				factID:    "fact-d4-backend-tombstone",
				factKind:  "file",
				stableKey: "file:repo-drift:backend.tf",
				tombstone: true,
				payload:   `{"repo_id":"repo-drift","relative_path":"backend.tf"}`,
			},
			{
				factID:    "fact-d4-terragrunt-tombstone",
				factKind:  "file",
				stableKey: "file:repo-drift:live/prod/terragrunt.hcl",
				tombstone: true,
				payload:   `{"repo_id":"repo-drift","relative_path":"live/prod/terragrunt.hcl"}`,
			},
			{
				factID:    "fact-d4-local-tombstone",
				factKind:  "terraform_state_candidate",
				stableKey: "terraform_state_candidate:repo-drift:prod-hash",
				tombstone: true,
				payload:   `{"repo_id":"repo-drift","relative_path":"env/prod/terraform.tfstate"}`,
			},
		})
	activateDriftOverlayGeneration(t, ctx, f.database, configScope, "gen-delta-3", "gen-delta-4")
	checkPhase("delta-tombstone", true, nil, nil)

	f.requireDriftUnionCount("backend_facts", "union_base_found", 1)
	f.requireFilteredReadMetricCount(5)

	logDiscoveryOverlayPlans(t, ctx, f.database, "delta-active", true, []string{repoID}, filterQuery.BackendFilters)
}

func logDiscoveryOverlayPlans(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	phase string,
	includeBase bool,
	repoIDs []string,
	backendFilters []terraformstate.DiscoveryBackendFilter,
) {
	t.Helper()
	filterJSON, err := tfstate.TerraformStateBackendFiltersJSON(backendFilters)
	if err != nil {
		t.Fatalf("TerraformStateBackendFiltersJSON(): %v", err)
	}
	plan := func(what, query string, args ...any) {
		t.Helper()
		rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN %s: %v", what, err)
		}
		defer func() { _ = rows.Close() }()
		var kept []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan EXPLAIN %s: %v", what, err)
			}
			trimmed := strings.TrimSpace(line)
			if strings.Contains(trimmed, "Execution Time") || strings.Contains(trimmed, "Buffers:") ||
				strings.Contains(trimmed, "Index") || strings.Contains(trimmed, "CTE Scan") ||
				(!strings.HasPrefix(trimmed, "->") && !strings.HasPrefix(trimmed, "Planning")) {
				kept = append(kept, trimmed)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate EXPLAIN %s: %v", what, err)
		}
		t.Logf("AFTER plan [%s] %s:\n%s", phase, what, strings.Join(kept, "\n"))
	}

	baseGens := array.StringArray([]string{"gen-full"})
	repoArg := array.StringArray(repoIDs)
	queries := []struct {
		name  string
		query string
		arg   any
	}{
		{"terragrunt", tfstate.ActiveTerragruntRemoteStateFactsQuery, repoArg},
		{"local_candidates", tfstate.ActiveTerraformStateLocalCandidateFactsQuery, repoArg},
		{"filtered_backends", tfstate.ActiveTerraformBackendFactsByFilterQuery, filterJSON},
		{"filtered_terragrunt", tfstate.ActiveTerragruntRemoteStateFactsByFilterQuery, filterJSON},
	}
	for _, q := range queries {
		plan(q.name+"-active", q.query, q.arg)
		if !includeBase {
			continue
		}
		baseSQL, err := deriveDeltaOverlayBaseQuery(q.query, 2)
		if err != nil {
			t.Fatalf("derive %s base: %v", q.name, err)
		}
		plan(q.name+"-base", baseSQL, q.arg, baseGens)
	}
}
