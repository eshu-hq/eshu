// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func collectCanonicalReadSampleCount(t *testing.T, ctx context.Context, reader sdkmetric.Reader) uint64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect error = %v", err)
	}
	return canonicalReadSampleCount(rm)
}

const (
	scaledPerfNonTFRepoCount     = 200
	scaledPerfTFRepoCount        = 50
	scaledPerfTargetOwnedCount   = 5
	scaledPerfMeasuredIterations = 20
	scaledPerfFastPathP95Budget  = 100 * time.Millisecond
	scaledPerfReopenP95Budget    = 250 * time.Millisecond
)

// runConfigStateDriftRepoReopenScaledPerfLive exercises the production
// ConfigStateDriftRuntimeTrigger.TriggerConfigStateDriftForRepository path
// against a seeded live PostgreSQL database (250 repositories: 200 non-TF +
// 50 TF-bearing repos, 50 active state_snapshot:* scopes) and asserts both
// bounded p95 latency budgets and indexed EXPLAIN (ANALYZE, BUFFERS) plans.
func runConfigStateDriftRepoReopenScaledPerfLive(t *testing.T, ctx context.Context, database *sql.DB) {
	t.Helper()
	sqlDB := liveSQLDB{DB: database}
	inst, reader := newEnqueueInstruments(t)
	trigger := ConfigStateDriftRuntimeTrigger{
		Queue:       reducerqueue.NewReducerQueue(sqlDB, "", 0),
		DB:          sqlDB,
		Instruments: inst,
	}

	now := time.Now().UTC()
	var targetOwnedWorkIDs []string
	var targetBackendBlocks []string
	for i := 0; i < scaledPerfTargetOwnedCount; i++ {
		bucket := "scaled-owned"
		key := fmt.Sprintf("svc-%02d.tfstate", i)
		_, workID := seedLiveStateScope(t, ctx, database, bucket, key, fmt.Sprintf("sg-scaled-owned-%02d", i))
		targetOwnedWorkIDs = append(targetOwnedWorkIDs, workID)
		targetBackendBlocks = append(targetBackendBlocks, fmt.Sprintf(
			`{"backend_kind":"s3","bucket":%q,"bucket_is_literal":true,"key":%q,"key_is_literal":true,"region":"us-east-1","region_is_literal":true}`,
			bucket, key,
		))
	}

	const targetRepoScope = "repo:github.com/example/scaled-tf-000"
	const targetRepoID = "scaled-tf-000"
	seedLiveRepoScope(t, ctx, database, targetRepoScope, targetRepoID, "scaled-tf-000-gen-0", "sha-tf-0", "/scaled-tf-000", []driftOverlayFile{{
		factID:       "f-scaled-tf-000-main",
		stableKey:    "file:scaled-tf-000:main.tf",
		relativePath: "main.tf",
		payload: fmt.Sprintf(
			`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.init","resource_type":"aws_s3_bucket","resource_name":"init"}],"terraform_variables":[],"terraform_locals":[]}}`,
			targetRepoID, strings.Join(targetBackendBlocks, ","),
		),
	}})

	for i := 1; i < scaledPerfTFRepoCount; i++ {
		repoID := fmt.Sprintf("scaled-tf-%03d", i)
		repoScope := "repo:github.com/example/" + repoID
		bucket := "scaled-other"
		key := fmt.Sprintf("repo-%03d.tfstate", i)
		seedLiveStateScope(t, ctx, database, bucket, key, fmt.Sprintf("sg-scaled-other-%03d", i))
		seedLiveRepoScope(t, ctx, database, repoScope, repoID, repoID+"-gen-0", fmt.Sprintf("sha-tf-%03d", i), "/"+repoID, []driftOverlayFile{{
			factID:       "f-" + repoID + "-main",
			stableKey:    "file:" + repoID + ":main.tf",
			relativePath: "main.tf",
			payload:      fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":%s}`, repoID, makeS3BackendFactJSON(bucket, key, false)),
		}})
	}

	for i := 0; i < scaledPerfNonTFRepoCount; i++ {
		repoID := fmt.Sprintf("scaled-nontf-%03d", i)
		repoScope := "repo:github.com/example/" + repoID
		seedLiveRepoScope(t, ctx, database, repoScope, repoID, repoID+"-gen-0", fmt.Sprintf("sha-nontf-%03d", i), "/"+repoID, []driftOverlayFile{{
			factID:       "f-" + repoID + "-readme",
			stableKey:    "file:" + repoID + ":README.md",
			relativePath: "README.md",
			payload:      fmt.Sprintf(`{"repo_id":%q,"relative_path":"README.md","parsed_file_data":{}}`, repoID),
		}})
	}

	// Seed realistic background rows in fact_work_items (2,000 rows) and
	// config_state_drift_repo_reopen_fingerprints (200 rows) so PostgreSQL's
	// cost-based planner uses primary-key index scans under default settings.
	if _, err := database.ExecContext(ctx, `
		INSERT INTO fact_work_items (
			work_item_id, scope_id, generation_id, stage, domain, status,
			attempt_count, visible_at, created_at, updated_at, payload
		)
		SELECT
			'bg-work-' || lpad(g::text, 5, '0'),
			'repo:github.com/example/scaled-nontf-' || lpad(((g - 1) % 200)::text, 3, '0'),
			'scaled-nontf-' || lpad(((g - 1) % 200)::text, 3, '0') || '-gen-0',
			'reducer',
			'config_state_drift',
			'succeeded',
			1, $1, $1, $1, '{}'::jsonb
		FROM generate_series(1, 2000) AS g
		ON CONFLICT (work_item_id) DO NOTHING
	`, now); err != nil {
		t.Fatalf("seed background fact_work_items: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
		INSERT INTO config_state_drift_repo_reopen_fingerprints (
			scope_id, generation_id, config_fingerprint, backend_targets, updated_at
		)
		SELECT
			'repo:github.com/example/scaled-tf-' || lpad(g::text, 3, '0'),
			'scaled-tf-' || lpad(g::text, 3, '0') || '-gen-0',
			repeat('a', 64),
			'[]'::jsonb,
			$1
		FROM generate_series(1, $2) AS g
		ON CONFLICT (scope_id) DO NOTHING
	`, now, scaledPerfTFRepoCount-1); err != nil {
		t.Fatalf("seed background fingerprints: %v", err)
	}

	if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes, scope_generations, fact_records, fact_work_items, config_state_drift_repo_reopen_fingerprints`); err != nil {
		t.Fatalf("ANALYZE scaled corpus: %v", err)
	}

	// Warm up target repo fingerprint once so unchanged_tf_gate hits persisted state.
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, targetRepoScope, "scaled-tf-000-gen-0"); err != nil {
		t.Fatalf("warmup Trigger(targetRepoScope) error = %v", err)
	}

	// 1. Measure non_tf_skip on 20 non-TF repository activations.
	scansBeforeNonTF := collectCanonicalReadSampleCount(t, ctx, reader)
	nonTFDurations := make([]time.Duration, 0, scaledPerfMeasuredIterations)
	for i := 0; i < scaledPerfMeasuredIterations; i++ {
		repoID := fmt.Sprintf("scaled-nontf-%03d", i)
		repoScope := "repo:github.com/example/" + repoID
		start := time.Now()
		if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, repoID+"-gen-0"); err != nil {
			t.Fatalf("Trigger(non-tf %s) error = %v", repoScope, err)
		}
		nonTFDurations = append(nonTFDurations, time.Since(start))
	}
	nonTFScans := collectCanonicalReadSampleCount(t, ctx, reader) - scansBeforeNonTF
	if nonTFScans != 0 {
		t.Fatalf("non_tf_skip canonical scans = %d, want 0", nonTFScans)
	}
	nonTFP50, nonTFP95 := percentileDurations(nonTFDurations)
	t.Logf("LIVE_SCALED_PERF non_tf_skip (250 repos, n=%d): p50=%s p95=%s budget=%s canonical_scans=%d",
		scaledPerfMeasuredIterations, nonTFP50, nonTFP95, scaledPerfFastPathP95Budget, nonTFScans)
	if nonTFP95 > scaledPerfFastPathP95Budget {
		t.Fatalf("non_tf_skip p95 = %s exceeds budget %s", nonTFP95, scaledPerfFastPathP95Budget)
	}

	// 2. Measure unchanged_tf_gate on 20 unchanged Terraform repo activations.
	scansBeforeUnchanged := collectCanonicalReadSampleCount(t, ctx, reader)
	unchangedDurations := make([]time.Duration, 0, scaledPerfMeasuredIterations)
	for i := 0; i < scaledPerfMeasuredIterations; i++ {
		start := time.Now()
		if err := trigger.TriggerConfigStateDriftForRepository(ctx, targetRepoScope, "scaled-tf-000-gen-0"); err != nil {
			t.Fatalf("Trigger(unchanged %d) error = %v", i, err)
		}
		unchangedDurations = append(unchangedDurations, time.Since(start))
	}
	unchangedScans := collectCanonicalReadSampleCount(t, ctx, reader) - scansBeforeUnchanged
	if unchangedScans != 0 {
		t.Fatalf("unchanged_tf_gate canonical scans = %d, want 0", unchangedScans)
	}
	unchangedP50, unchangedP95 := percentileDurations(unchangedDurations)
	t.Logf("LIVE_SCALED_PERF unchanged_tf_gate (250 repos, n=%d): p50=%s p95=%s budget=%s canonical_scans=%d",
		scaledPerfMeasuredIterations, unchangedP50, unchangedP95, scaledPerfFastPathP95Budget, unchangedScans)
	if unchangedP95 > scaledPerfFastPathP95Budget {
		t.Fatalf("unchanged_tf_gate p95 = %s exceeds budget %s", unchangedP95, scaledPerfFastPathP95Budget)
	}

	// 3. Measure changed_tf_reopen across 20 config mutations reopening 5 owned scopes each.
	scansBeforeChanged := collectCanonicalReadSampleCount(t, ctx, reader)
	changedDurations := make([]time.Duration, 0, scaledPerfMeasuredIterations)
	prevGenID := "scaled-tf-000-gen-0"
	for i := 1; i <= scaledPerfMeasuredIterations; i++ {
		if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded', cross_scope_replay_required = FALSE, last_requeue_reason = NULL WHERE work_item_id = ANY($1::text[])`, array.StringArray(targetOwnedWorkIDs)); err != nil {
			t.Fatalf("reset target work items succeeded (iter %d): %v", i, err)
		}
		genID := fmt.Sprintf("scaled-tf-000-gen-%d", i)
		seedLiveRepoScope(t, ctx, database, targetRepoScope, targetRepoID, genID, fmt.Sprintf("sha-tf-%d", i), "/scaled-tf-000", []driftOverlayFile{{
			factID:       fmt.Sprintf("f-scaled-tf-000-main-%d", i),
			stableKey:    "file:scaled-tf-000:main.tf",
			relativePath: "main.tf",
			payload: fmt.Sprintf(
				`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.rev_%d","resource_type":"aws_s3_bucket","resource_name":"rev_%d"}],"terraform_variables":[],"terraform_locals":[]}}`,
				targetRepoID, strings.Join(targetBackendBlocks, ","), i, i,
			),
		}})
		if _, err := database.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND generation_id = $2`, targetRepoScope, prevGenID); err != nil {
			t.Fatalf("supersede %s: %v", prevGenID, err)
		}
		prevGenID = genID

		start := time.Now()
		if err := trigger.TriggerConfigStateDriftForRepository(ctx, targetRepoScope, genID); err != nil {
			t.Fatalf("Trigger(changed iter %d) error = %v", i, err)
		}
		changedDurations = append(changedDurations, time.Since(start))

		for _, workID := range targetOwnedWorkIDs {
			status, _, reason := readWorkItemStateLive(t, ctx, database, workID)
			if status != "pending" || !reason.Valid || reason.String != string(telemetry.RequeueReasonCrossScopeReplay) {
				t.Fatalf("iter %d work_item %s = (%q, %v), want (pending, cross_scope_replay)", i, workID, status, reason)
			}
		}
	}
	changedScans := collectCanonicalReadSampleCount(t, ctx, reader) - scansBeforeChanged
	if changedScans != scaledPerfMeasuredIterations {
		t.Fatalf("changed_tf_reopen canonical scans = %d across %d activations, want exactly 1 scan/activation", changedScans, scaledPerfMeasuredIterations)
	}
	changedP50, changedP95 := percentileDurations(changedDurations)
	t.Logf("LIVE_SCALED_PERF changed_tf_reopen_5_backends (250 repos / 50 TF repos, n=%d): p50=%s p95=%s budget=%s canonical_scans=%d (1.000/op)",
		scaledPerfMeasuredIterations, changedP50, changedP95, scaledPerfReopenP95Budget, changedScans)
	if changedP95 > scaledPerfReopenP95Budget {
		t.Fatalf("changed_tf_reopen p95 = %s exceeds budget %s", changedP95, scaledPerfReopenP95Budget)
	}

	// 4. Assert indexed EXPLAIN (ANALYZE, BUFFERS) plan shapes on seeded corpus.
	// Seed 500 fingerprint rows across dedicated background scopes so the
	// fingerprint table spans multiple heap pages and PostgreSQL's planner uses
	// config_state_drift_repo_reopen_fingerprints_pkey under default settings.
	if _, err := database.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, payload
		)
		SELECT
			'repo:github.com/example/bg-fp-' || lpad(g::text, 4, '0'),
			'repository', 'git', 'bg-fp-' || lpad(g::text, 4, '0'), 'git',
			'bg-fp-' || lpad(g::text, 4, '0'), $1, $1, 'active', '{}'::jsonb
		FROM generate_series(1, 500) AS g
		ON CONFLICT (scope_id) DO NOTHING
	`, now); err != nil {
		t.Fatalf("seed background fingerprint scopes: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
		INSERT INTO config_state_drift_repo_reopen_fingerprints (
			scope_id, generation_id, config_fingerprint, backend_targets, updated_at
		)
		SELECT
			'repo:github.com/example/bg-fp-' || lpad(g::text, 4, '0'),
			'bg-fp-' || lpad(g::text, 4, '0') || '-gen-0',
			repeat('b', 64),
			'[]'::jsonb,
			$1
		FROM generate_series(1, 500) AS g
		ON CONFLICT (scope_id) DO NOTHING
	`, now); err != nil {
		t.Fatalf("seed background fingerprint rows for EXPLAIN: %v", err)
	}
	if _, err := database.ExecContext(ctx, `ANALYZE ingestion_scopes, scope_generations, fact_records, fact_work_items, config_state_drift_repo_reopen_fingerprints`); err != nil {
		t.Fatalf("ANALYZE before EXPLAIN assertions: %v", err)
	}
	flagPlan := captureAndAssertExplainPlan(t, ctx, database, "flag-inflight-scaled", flagConfigStateDriftInFlightReplayQuery, now, array.StringArray(targetOwnedWorkIDs))
	if strings.Contains(flagPlan, "Seq Scan on fact_work_items") {
		t.Fatalf("flag-inflight plan regressed to Seq Scan on fact_work_items:\n%s", flagPlan)
	}
	reopenPlan := captureAndAssertExplainPlan(t, ctx, database, "reopen-succeeded-scaled", reducerqueue.ReopenSucceededReducerWorkBatch(telemetry.RequeueReasonCrossScopeReplay), now, array.StringArray(targetOwnedWorkIDs))
	if strings.Contains(reopenPlan, "Seq Scan on fact_work_items") {
		t.Fatalf("reopen-succeeded plan regressed to Seq Scan on fact_work_items:\n%s", reopenPlan)
	}
	fpPlan := captureAndAssertExplainPlan(t, ctx, database, "select-fingerprint-scaled", tfstate.SelectRepoReopenFingerprintQuery, targetRepoScope)
	if strings.Contains(fpPlan, "Seq Scan on config_state_drift_repo_reopen_fingerprints") {
		t.Fatalf("select-fingerprint plan regressed to Seq Scan:\n%s", fpPlan)
	}
	_ = captureAndAssertExplainPlan(t, ctx, database, "repo-config-active-scaled", tfstate.ActiveRepoTerraformConfigForOverlayQuery, targetRepoScope)
	_ = captureAndAssertExplainPlan(t, ctx, database, "canonical-backend-active-scaled", tfstate.ActiveTerraformBackendCanonicalQuery)
}

func captureAndAssertExplainPlan(t *testing.T, ctx context.Context, database *sql.DB, name, query string, args ...any) string {
	t.Helper()
	rows, err := database.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %s: %v", name, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN %s: %v", name, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN %s: %v", name, err)
	}
	if len(lines) == 0 {
		t.Fatalf("EXPLAIN %s returned empty plan", name)
	}
	plan := strings.Join(lines, "\n")
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) [%s]:\n%s", name, plan)
	return plan
}

func percentileDurations(samples []time.Duration) (time.Duration, time.Duration) {
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	p50Idx := (len(sorted) - 1) * 50 / 100
	p95Idx := (len(sorted) - 1) * 95 / 100
	return sorted[p50Idx], sorted[p95Idx]
}
