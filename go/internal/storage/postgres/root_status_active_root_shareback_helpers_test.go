// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scalars"
)

// root_status_active_root_shareback_helpers_test.go holds copies of the
// status_active harness helpers that root-retained proofs still share
// after the cluster moved to status/store; the originals live there.

var statusSemanticsAsOf = time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

func openStatusSemanticsSchema(ctx context.Context, t *testing.T, dsn string) *sql.Conn {
	t.Helper()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open postgres connection: %v", err)
	}
	schema := fmt.Sprintf("status_semantics_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = conn.Close()
	})
	for _, stmt := range []string{"CREATE SCHEMA " + schema, "SET search_path TO " + schema + ", public"} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, def := range BootstrapDefinitions() {
		// Public-only definitions (241's database-global authority, #7033)
		// refuse isolated schemas by design; these status-semantics
		// fixtures prove non-authority behavior and never read authority
		// tables, so they skip them the same way ApplyBootstrap does for
		// test binaries (see skipPublicOnlyDefinitionsForIsolatedTestBootstrap).
		if def.PublicOnly {
			continue
		}
		if _, err := conn.ExecContext(ctx, def.SQL); err != nil {
			t.Fatalf("apply migration %s: %v", def.Name, err)
		}
	}
	return conn
}

type sqlConnQueryer struct{ conn *sql.Conn }

func (q sqlConnQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.conn.QueryContext(ctx, query, args...)
}

func listDomainBacklogs(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
) ([]statuspkg.DomainBacklog, error) {
	rows, err := queryer.QueryContext(ctx, domainBacklogQuery, asOf)
	if err != nil {
		return nil, fmt.Errorf("list domain backlogs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	backlogs := []statuspkg.DomainBacklog{}
	for rows.Next() {
		var domain string
		var outstandingCount int64
		var inFlightCount int64
		var retryingCount int64
		var deadLetterCount int64
		var failedCount int64
		var oldestOutstandingAgeSeconds float64
		if scanErr := rows.Scan(
			&domain,
			&outstandingCount,
			&inFlightCount,
			&retryingCount,
			&deadLetterCount,
			&failedCount,
			&oldestOutstandingAgeSeconds,
		); scanErr != nil {
			return nil, fmt.Errorf("list domain backlogs: %w", scanErr)
		}
		backlogs = append(backlogs, statuspkg.DomainBacklog{
			Domain:      domain,
			Outstanding: int(outstandingCount),
			InFlight:    int(inFlightCount),
			Retrying:    int(retryingCount),
			DeadLetter:  int(deadLetterCount),
			Failed:      int(failedCount),
			OldestAge:   scalars.DurationFromSeconds(oldestOutstandingAgeSeconds),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list domain backlogs: %w", err)
	}

	return backlogs, nil
}

func diffAgainstOracle(ctx context.Context, t *testing.T, conn *sql.Conn, candidate string, asOf time.Time) historyDiff {
	t.Helper()
	query := `WITH oracle AS MATERIALIZED (` + activeWorkSummaryPreHistoryGroupsOracle + `),
candidate AS MATERIALIZED (SELECT * FROM (` + candidate + `) AS candidate_rows WHERE section <> '` + activeWorkSectionMode + `')
SELECT (SELECT COUNT(*) FROM oracle),
       (SELECT COUNT(*) FROM candidate),
       (SELECT COUNT(*) FROM (SELECT * FROM oracle EXCEPT ALL SELECT * FROM candidate) AS oracle_only),
       (SELECT COUNT(*) FROM (SELECT * FROM candidate EXCEPT ALL SELECT * FROM oracle) AS candidate_only)`
	var d historyDiff
	if err := conn.QueryRowContext(ctx, query, asOf).Scan(
		&d.oracleRows, &d.candidateRows, &d.oracleOnly, &d.candidateOnly,
	); err != nil {
		t.Fatalf("diff against oracle: %v", err)
	}
	return d
}

const (
	stageCountsQuery = `
WITH ` + activeFactWorkItemsCTE + `
` + stageCountsSelect + `
ORDER BY ` + stageCountsOrder + `
`
	domainBacklogQuery = `
WITH ` + activeFactWorkItemsCTE + `,
` + domainBacklogCTEs + `
` + domainBacklogSelect + `
ORDER BY ` + domainBacklogOrder + `
`
	queueSnapshotQuery = `
WITH ` + activeFactWorkItemsCTE + `
` + queueSnapshotSelect + `
`
)

func readQueueSnapshot(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
) (statuspkg.QueueSnapshot, error) {
	rows, err := queryer.QueryContext(ctx, queueSnapshotQuery, asOf)
	if err != nil {
		return statuspkg.QueueSnapshot{}, fmt.Errorf("read queue snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return statuspkg.QueueSnapshot{}, fmt.Errorf("read queue snapshot: %w", err)
		}
		return statuspkg.QueueSnapshot{}, nil
	}

	var totalCount int64
	var outstandingCount int64
	var pendingCount int64
	var inFlightCount int64
	var retryingCount int64
	var succeededCount int64
	var deadLetterCount int64
	var failedCount int64
	var provenanceEdgeIdentityUpgradeApplied bool
	var provenanceEdgeIdentityUpgradeRequired int64
	var oldestOutstandingAgeSeconds float64
	var overdueClaimCount int64
	if scanErr := rows.Scan(
		&totalCount,
		&outstandingCount,
		&pendingCount,
		&inFlightCount,
		&retryingCount,
		&succeededCount,
		&deadLetterCount,
		&failedCount,
		&provenanceEdgeIdentityUpgradeApplied,
		&provenanceEdgeIdentityUpgradeRequired,
		&oldestOutstandingAgeSeconds,
		&overdueClaimCount,
	); scanErr != nil {
		return statuspkg.QueueSnapshot{}, fmt.Errorf("read queue snapshot: %w", scanErr)
	}
	if err := rows.Err(); err != nil {
		return statuspkg.QueueSnapshot{}, fmt.Errorf("read queue snapshot: %w", err)
	}

	return statuspkg.QueueSnapshot{
		Total:                                 int(totalCount),
		Outstanding:                           int(outstandingCount),
		Pending:                               int(pendingCount),
		InFlight:                              int(inFlightCount),
		Retrying:                              int(retryingCount),
		Succeeded:                             int(succeededCount),
		DeadLetter:                            int(deadLetterCount),
		Failed:                                int(failedCount),
		ProvenanceEdgeIdentityUpgradeApplied:  provenanceEdgeIdentityUpgradeApplied,
		ProvenanceEdgeIdentityUpgradeRequired: int(provenanceEdgeIdentityUpgradeRequired),
		OldestOutstandingAge:                  scalars.DurationFromSeconds(oldestOutstandingAgeSeconds),
		OverdueClaims:                         int(overdueClaimCount),
	}, nil
}

type historyWork struct {
	id, scope, gen, stage, domain, status string
	conflictDomain, conflictKey           string
	claimUntil, visibleAt                 string
	failureClass, failureMessage          string
	failureDetails                        string
	provenance                            bool
	payload                               string
	created, updated                      string
}

func checkSummaryPlanInGateStates(ctx context.Context, t *testing.T, conn db.Executor, asOf time.Time) {
	t.Helper()
	queryer, ok := conn.(db.Queryer)
	if !ok {
		t.Fatal("proof connection does not support QueryContext")
	}
	literal := "'" + asOf.UTC().Format(time.RFC3339) + "'::timestamptz"
	for _, state := range summaryPlanGateStates {
		if state.seed != "" {
			if _, err := conn.ExecContext(ctx, state.seed); err != nil {
				t.Fatalf("seed %s state: %v", state.mode, err)
			}
		}
		if got := summaryModeOf(ctx, t, queryer, activeWorkSummaryQuery, asOf); got != state.mode {
			t.Fatalf("summary gate took %s, want %s in this state", got, state.mode)
		}
		plan, err := statusActiveGenerationExplainAnalyze(ctx, conn, activeWorkSummaryQuery, asOf)
		if err != nil {
			t.Fatalf("explain analyze summary (%s): %v", state.mode, err)
		}
		checkSummaryPlan(t, state.mode, plan)
	}

	if _, err := conn.ExecContext(ctx, "PREPARE "+summaryGenericStatement+"(timestamptz) AS "+activeWorkSummaryQuery); err != nil {
		t.Fatalf("prepare summary: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "DEALLOCATE "+summaryGenericStatement) }()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("force generic plan: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), "RESET plan_cache_mode") }()
	execute := "EXECUTE " + summaryGenericStatement + "(" + literal + ")"
	for i := 0; i < 6; i++ {
		if got := summaryModeOf(ctx, t, queryer, execute); got != activeWorkModeGrouped {
			t.Fatalf("generic execution %d took %s, want grouped", i+1, got)
		}
	}
	plan, err := statusActiveGenerationExplainAnalyze(ctx, conn, execute)
	if err != nil {
		t.Fatalf("explain analyze generic summary: %v", err)
	}
	if !strings.Contains(plan, "$1") {
		t.Fatalf("plan_cache_mode=force_generic_plan produced a custom plan (no $1):\n%s", plan)
	}
	checkSummaryPlan(t, "generic", plan)
}

func checkSummaryGenerationScans(plan string) error {
	const (
		fullScan = "Seq Scan on scope_generations"
		detail   = "active_fact_work_items"
		history  = "fact_work_history_counts"
		outside  = "outside active_fact_work_items and fact_work_history_counts"
	)
	lines := strings.Split(plan, "\n")
	detailLo, detailHi, ok := explainCTERange(lines, detail)
	if !ok {
		return fmt.Errorf("plan has no %s CTE", detail)
	}
	historyLo, historyHi, _ := explainCTERange(lines, history)
	var errs []error
	counts := map[string]int{}
	for i, line := range lines {
		if !strings.Contains(line, fullScan) {
			continue
		}
		where := outside
		switch {
		case i > detailLo && i < detailHi:
			where = detail
		case i > historyLo && i < historyHi:
			where = history
		}
		counts[where]++
		parent, parentName := explainParent(lines, i), "plan root"
		if parent >= 0 {
			parentName = explainNodeName(lines[parent])
		}
		if !explainSinglePassParent(parentName) {
			errs = append(errs, fmt.Errorf("%s: full scope_generations scan under %q, want Hash, Parallel Hash, a hash join, Sort, Gather, or Gather Merge: %s",
				where, parentName, strings.TrimSpace(line)))
		}
		limit := explainLoopLimit(lines, i)
		if loops, ok := explainLoops(line); ok && loops > limit {
			errs = append(errs, fmt.Errorf("%s: full scope_generations scan loops=%d, want at most %d (Workers Launched + 1)", where, loops, limit))
		}
		if parent >= 0 {
			if loops, ok := explainLoops(lines[parent]); ok && loops > limit {
				errs = append(errs, fmt.Errorf("%s: full scope_generations scan parent %q loops=%d, want at most %d (Workers Launched + 1)", where, parentName, loops, limit))
			}
		}
	}
	for _, where := range []string{detail, history} {
		if counts[where] > 1 {
			errs = append(errs, fmt.Errorf("%s: %d full scope_generations scans, want at most 1", where, counts[where]))
		}
	}
	if counts[outside] > 0 {
		errs = append(errs, fmt.Errorf("%d full scope_generations scans %s", counts[outside], outside))
	}
	return errors.Join(errs...)
}

func seedStatusSemanticsFixture(ctx context.Context, t *testing.T, conn *sql.Conn) {
	t.Helper()
	at := func(offset time.Duration) time.Time { return statusSemanticsAsOf.Add(offset) }
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed: %v\n%s", err, query)
		}
	}
	for _, scope := range []struct{ id, active string }{
		{"s-stale", "g-new"},
		{"s-tie", "g-tie-b"},
		{"s-noactive", ""},
		{"s-missing", "g-missing-pointer"},
		{"s-newer", "g-n1"},
		// Active pointer names another scope's generation: it must not count
		// as this scope's active generation.
		{"s-foreign", "g-na"},
	} {
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
  collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)`,
			scope.id, at(-3*time.Hour), scope.active)
	}
	for _, gen := range []struct {
		id, scope string
		ingested  time.Duration
	}{
		{"g-old", "s-stale", -3 * time.Hour},
		{"g-new", "s-stale", -2 * time.Hour},
		{"g-tie-a", "s-tie", -2 * time.Hour},
		{"g-tie-b", "s-tie", -2 * time.Hour},
		{"g-tie-c", "s-tie", -2 * time.Hour},
		{"g-na", "s-noactive", -3 * time.Hour},
		{"g-mp", "s-missing", -3 * time.Hour},
		{"g-n1", "s-newer", -3 * time.Hour},
		{"g-n2", "s-newer", -2 * time.Hour},
		{"g-f-old", "s-foreign", -4 * time.Hour},
	} {
		exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at,
  ingested_at, status, payload)
VALUES ($1, $2, 'snapshot', $3, $3,
  CASE WHEN EXISTS (SELECT 1 FROM ingestion_scopes WHERE active_generation_id = $1)
       THEN 'active' ELSE 'superseded' END, '{}'::jsonb)`, gen.id, gen.scope, at(gen.ingested))
	}
	for _, work := range []struct {
		id, stage, domain, status, scope, gen, conflictDomain, failure string
		created, updated                                               time.Duration
		claimUntil                                                     *time.Duration
	}{
		{id: "w-old-pending", stage: "reducer", domain: "done", status: "pending", scope: "s-stale", gen: "g-old", conflictDomain: "cd"},
		{id: "w-old-claimed", stage: "reducer", domain: "done", status: "claimed", scope: "s-stale", gen: "g-old", conflictDomain: "c-old", claimUntil: durationPtr(-time.Minute)},
		{id: "w-old-succeeded", stage: "reducer", domain: "done", status: "succeeded", scope: "s-stale", gen: "g-old", conflictDomain: "c1"},
		{id: "w-old-superseded", stage: "reducer", domain: "done", status: "superseded", scope: "s-stale", gen: "g-old", conflictDomain: "c1"},
		{id: "w-old-dead", stage: "reducer", domain: "done", status: "dead_letter", scope: "s-stale", gen: "g-old", conflictDomain: "c1", failure: "hidden", updated: -time.Minute},
		{id: "w-new-pending", stage: "reducer", domain: "done", status: "pending", scope: "s-stale", gen: "g-new", conflictDomain: "c1", created: -10 * time.Minute},
		{id: "w-projector-old", stage: "projector", domain: "dproj", status: "pending", scope: "s-stale", gen: "g-old", conflictDomain: "c1"},
		{id: "w-tie-a", stage: "reducer", domain: "d2", status: "retrying", scope: "s-tie", gen: "g-tie-a", conflictDomain: "c2", failure: "hidden-tie", updated: -2 * time.Minute},
		{id: "w-tie-c", stage: "reducer", domain: "d2", status: "retrying", scope: "s-tie", gen: "g-tie-c", conflictDomain: "c2", failure: "boom", updated: -5 * time.Minute},
		{id: "w-na-failed", stage: "reducer", domain: "d3", status: "failed", scope: "s-noactive", gen: "g-na", conflictDomain: "c3"},
		{id: "w-mp-pending", stage: "reducer", domain: "d3", status: "pending", scope: "s-missing", gen: "g-mp", conflictDomain: "c3"},
		{id: "w-n2-pending", stage: "reducer", domain: "d4", status: "pending", scope: "s-newer", gen: "g-n2", conflictDomain: "cd"},
		{id: "w-foreign-pending", stage: "reducer", domain: "dforeign", status: "pending", scope: "s-foreign", gen: "g-f-old", conflictDomain: "c4"},
		{id: "w-n1-claimed", stage: "reducer", domain: "d5", status: "claimed", scope: "s-newer", gen: "g-n1", conflictDomain: "cd", claimUntil: durationPtr(10 * time.Minute)},
	} {
		created := work.created
		if created == 0 {
			created = -30 * time.Minute
		}
		updated := work.updated
		if updated == 0 {
			updated = -20 * time.Minute
		}
		var claimUntil any
		if work.claimUntil != nil {
			claimUntil = at(*work.claimUntil)
		}
		exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain,
  conflict_domain, conflict_key, status, attempt_count, claim_until, failure_class,
  payload, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, 'k', $7, 0, $8, NULLIF($9, ''), '{}'::jsonb, $10, $11)`,
			work.id, work.scope, work.gen, work.stage, work.domain, work.conflictDomain,
			work.status, claimUntil, work.failure, at(created), at(updated))
	}
	for _, intent := range []struct {
		id, domain         string
		created, completed time.Duration
	}{
		{"i-done", "done", -3 * time.Hour, 0},
		{"i-shared-1", "shared", -2 * time.Hour, 0},
		{"i-shared-2", "shared", -time.Hour, 0},
		{"i-shared-3", "shared", -4 * time.Hour, -time.Hour},
		{"i-completed", "completedonly", -time.Hour, -time.Minute},
		{"i-completedlease", "completedlease", -time.Hour, -time.Minute},
		{"i-expired", "expired", -4 * time.Hour, 0},
	} {
		var completed any
		if intent.completed != 0 {
			completed = at(intent.completed)
		}
		exec(`INSERT INTO shared_projection_intents (intent_id, projection_domain, partition_key,
  repository_id, source_run_id, generation_id, payload, created_at, completed_at)
VALUES ($1, $2, 'p', 'r', 'run', 'g', '{}'::jsonb, $3, $4)`, intent.id, intent.domain, at(intent.created), completed)
	}
	for _, lease := range []struct {
		domain, owner string
		expires       time.Duration
	}{
		{"completedlease", "worker", 5 * time.Minute},
		{"leaseonly", "worker", 5 * time.Minute},
		{"expired", "worker", -5 * time.Minute},
		{"unowned", "", 5 * time.Minute},
	} {
		exec(`INSERT INTO shared_projection_partition_leases (projection_domain, partition_id,
  partition_count, lease_owner, lease_expires_at, updated_at)
VALUES ($1, 0, 1, NULLIF($2, ''), $3, $4)`, lease.domain, lease.owner, at(lease.expires), statusSemanticsAsOf)
	}
	if _, err := conn.ExecContext(ctx, "ANALYZE"); err != nil {
		t.Fatalf("analyze: %v", err)
	}
}

func seedActiveWorkDifferentialExtras(ctx context.Context, t *testing.T, conn *sql.Conn) {
	t.Helper()
	at := func(offset time.Duration) time.Time { return statusSemanticsAsOf.Add(offset) }
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed extras: %v\n%s", err, query)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
  collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ('s-extra', 'repository', 'git', 's-extra', 'git', 's-extra', $1, $1, 'active', 'g-extra', '{}'::jsonb)`, at(-3*time.Hour))
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('g-extra', 's-extra', 'snapshot', $1, $1, 'active', '{}'::jsonb)`, at(-2*time.Hour))
	insertWork := func(id, domain, status, conflictDomain, conflictKey, failure string, created, updated time.Duration, claimUntil any) {
		exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain,
  conflict_domain, conflict_key, status, attempt_count, claim_until, failure_class,
  payload, created_at, updated_at)
VALUES ($1, 's-extra', 'g-extra', 'reducer', $2, $3, $4, $5, 0, $6, NULLIF($7, ''), '{}'::jsonb, $8, $9)`,
			id, domain, conflictDomain, conflictKey, status, claimUntil, failure, at(created), at(updated))
	}
	for i := 0; i < 13; i++ {
		domain := []string{"dx-a", "dx-b", "dx-c"}[i%3]
		key := "key-" + string(rune('a'+i))
		// Ages repeat every four keys, so several keys tie on age.
		created := -time.Duration(10+(i%4)*5) * time.Minute
		insertWork("w-fence-"+key, domain, "claimed", "cx", key, "", created, -time.Minute, at(10*time.Minute))
		insertWork("w-block-"+key, domain, "pending", "cx", key, "", created, -time.Minute, nil)
	}
	insertWork("w-fail-tie-b", "dx-fail", "failed", "cf", "f1", "tie-b", -time.Hour, -3*time.Minute, nil)
	insertWork("w-fail-tie-a", "dx-fail", "retrying", "cf", "f2", "tie-a", -time.Hour, -3*time.Minute, nil)
	insertWork("w-fail-older", "dx-fail", "dead_letter", "cf", "f3", "older", -time.Hour, -4*time.Minute, nil)
	if _, err := conn.ExecContext(ctx, "ANALYZE"); err != nil {
		t.Fatalf("analyze extras: %v", err)
	}
}

func resetHistoryCase(ctx context.Context, t *testing.T, conn *sql.Conn) {
	t.Helper()
	historyExec(ctx, t, conn, `DELETE FROM fact_work_items;
DELETE FROM graph_projection_phase_state;
DELETE FROM shared_projection_intents;
DELETE FROM shared_projection_partition_leases;
DELETE FROM scope_generations;
DELETE FROM ingestion_scopes`)
}

func historyWorkRows(ctx context.Context, t *testing.T, conn *sql.Conn, rows ...historyWork) {
	t.Helper()
	for _, w := range rows {
		historyExec(ctx, t, conn, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id,
  stage, domain, status, conflict_domain, conflict_key, claim_until, visible_at, failure_class,
  failure_message, failure_details, provenance_edge_identity_upgrade_required, payload, created_at, updated_at)
VALUES ($1::text, $2::text, $3::text, $4::text, $5::text, $6::text,
  COALESCE(NULLIF($7::text, ''), 'scope'), NULLIF($8::text, ''),
  NULLIF($9::text, '')::timestamptz, NULLIF($10::text, '')::timestamptz,
  NULLIF($11::text, ''), NULLIF($12::text, ''), NULLIF($13::text, ''), $14::boolean,
  COALESCE(NULLIF($15::text, ''), '{}')::jsonb, ($16::text)::timestamptz, ($17::text)::timestamptz)`,
			w.id, w.scope, w.gen, w.stage, w.domain, w.status, w.conflictDomain, w.conflictKey,
			w.claimUntil, w.visibleAt, w.failureClass, w.failureMessage, w.failureDetails,
			w.provenance, w.payload, w.created, w.updated)
	}
}

const (
	historyCreated = "2026-10-05 01:01:41+00"
	historyUpdated = "2026-10-05 02:00:00+00"
)

func historyScopes(ctx context.Context, t *testing.T, conn *sql.Conn, pairs ...[2]string) {
	t.Helper()
	for _, pair := range pairs {
		historyExec(ctx, t, conn, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system,
  source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1::text, 'repository', 'git', $1::text, 'git', $1::text, TIMESTAMPTZ '2026-10-04 00:00:00+00',
  TIMESTAMPTZ '2026-10-04 00:00:00+00', 'active', NULLIF($2::text, ''), '{}'::jsonb)`, pair[0], pair[1])
	}
}

func historyGenerations(ctx context.Context, t *testing.T, conn *sql.Conn, rows ...[4]string) {
	t.Helper()
	for _, row := range rows {
		historyExec(ctx, t, conn, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind,
  observed_at, ingested_at, status, payload)
VALUES ($1::text, $2::text, 'snapshot', ($3::text)::timestamptz, ($3::text)::timestamptz, $4::text, '{}'::jsonb)`,
			row[0], row[1], row[2], row[3])
	}
}

func durationPtr(d time.Duration) *time.Duration { return &d }

const activeWorkSummaryPreHistoryGroupsOracle = `
WITH active_fact_work_items_scope_state AS MATERIALIZED (
  SELECT scope.scope_id,
         scope.active_generation_id,
         active_generation.generation_id AS present_active_generation_id,
         active_generation.ingested_at AS active_ingested_at
  FROM ingestion_scopes AS scope
  LEFT JOIN LATERAL (
    SELECT generation.generation_id, generation.ingested_at
    FROM scope_generations AS generation
    WHERE generation.generation_id = scope.active_generation_id
      AND generation.scope_id = scope.scope_id
    -- generation_id is the primary key; LIMIT 1 keeps this a per-scope
    -- index probe instead of letting the planner flatten it into a scan.
    LIMIT 1
  ) AS active_generation ON TRUE
),
active_fact_work_items AS MATERIALIZED (
  SELECT CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.work_item_id END AS work_item_id,
         CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.scope_id END AS scope_id,
         CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.generation_id END AS generation_id,
         work.stage,
         CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.domain END AS domain,
         work.status,
         CASE WHEN work.stage = 'reducer' AND work.status IN ('pending', 'claimed', 'running', 'retrying') THEN work.conflict_domain END AS conflict_domain,
         CASE WHEN work.stage = 'reducer' AND work.status IN ('pending', 'claimed', 'running', 'retrying') THEN work.conflict_key END AS conflict_key,
         work.visible_at,
         work.claim_until,
         work.created_at,
         work.reopened_at,
         work.updated_at,
         CASE WHEN work.stage = 'reducer'
                   AND work.status IN ('pending', 'retrying', 'claimed', 'running')
              THEN work.payload END AS payload,
         CASE WHEN work.status IN ('retrying', 'failed', 'dead_letter')
              THEN work.failure_class END AS failure_class,
         CASE WHEN work.status IN ('retrying', 'failed', 'dead_letter')
              THEN work.failure_message END AS failure_message,
         CASE WHEN work.status IN ('retrying', 'failed', 'dead_letter')
              THEN work.failure_details END AS failure_details,
         work.provenance_edge_identity_upgrade_required
  FROM (SELECT * FROM fact_work_items OFFSET 0) AS work
  JOIN active_fact_work_items_scope_state AS scope_state
    ON scope_state.scope_id = work.scope_id
  JOIN scope_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  WHERE NOT (
    work.stage IN ('reducer', 'projector')
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        scope_state.present_active_generation_id IS NOT NULL
        AND work.generation_id <> scope_state.active_generation_id
        AND (
          stale_generation.ingested_at < scope_state.active_ingested_at
          OR (
            stale_generation.ingested_at = scope_state.active_ingested_at
            AND stale_generation.generation_id < scope_state.present_active_generation_id
          )
        )
      )
      OR (
        scope_state.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )
),
fact_domain_backlogs AS (
  SELECT domain,
         COUNT(*) FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying')) AS outstanding_count,
         COUNT(*) FILTER (WHERE status IN ('claimed', 'running')) AS in_flight_count,
         COUNT(*) FILTER (WHERE status = 'retrying') AS retrying_count,
         COUNT(*) FILTER (WHERE status = 'dead_letter') AS dead_letter_count,
         COUNT(*) FILTER (WHERE status = 'failed') AS failed_count,
         GREATEST(
           COALESCE(
             EXTRACT(
               EPOCH FROM (
                 $1 - (
                   MIN(COALESCE(reopened_at, created_at))
                     FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying'))
                 )
               )
             ),
             0
           ),
           0
         ) AS oldest_outstanding_age_seconds
  FROM active_fact_work_items
  WHERE status IN ('pending', 'claimed', 'running', 'retrying', 'dead_letter', 'failed')
  GROUP BY domain
  HAVING COUNT(*) FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying', 'dead_letter', 'failed')) > 0
),
shared_projection_active_leases AS (
  SELECT projection_domain AS domain,
         COUNT(*) AS in_flight_count
  FROM shared_projection_partition_leases
  WHERE lease_owner IS NOT NULL
    AND lease_expires_at IS NOT NULL
    AND lease_expires_at > $1
  GROUP BY projection_domain
),
-- Only pending intents or a live lease can produce a shared projection
-- backlog row, so read pending intents once instead of joining every intent
-- row (completed rows accumulate into the hundreds of thousands; #6794).
-- A reopened intent ages from its reopen (#9320, migration 245), the same
-- COALESCE(reopened_at, created_at) definition as the fact work item backlog
-- (#9292); created_at stays the intent's acceptance epoch (#7323).
shared_projection_pending AS (
  SELECT projection_domain AS domain,
         COUNT(*) AS outstanding_count,
         MIN(COALESCE(reopened_at, created_at)) AS oldest_created_at
  FROM shared_projection_intents
  WHERE completed_at IS NULL
  GROUP BY projection_domain
),
shared_projection_domain_backlogs AS (
  SELECT COALESCE(pending.domain, active.domain) AS domain,
         -- A live-lease domain with no pending intent has zero outstanding
         -- intents. The pre-#6794 LEFT JOIN counted the null-extended row of
         -- a lease-only domain as one phantom pending intent.
         COALESCE(pending.outstanding_count, 0) AS outstanding_count,
         COALESCE(active.in_flight_count, 0) AS in_flight_count,
         0::BIGINT AS retrying_count,
         0::BIGINT AS dead_letter_count,
         0::BIGINT AS failed_count,
         GREATEST(
           COALESCE(EXTRACT(EPOCH FROM ($1 - pending.oldest_created_at)), 0),
           0
         ) AS oldest_outstanding_age_seconds
  FROM shared_projection_pending AS pending
  FULL OUTER JOIN shared_projection_active_leases AS active
    ON active.domain = pending.domain
),
reducer_claim_readiness_requirements(domain, keyspace, phase, acceptance_unit_source, acceptance_unit_prefix) AS (
    VALUES
        ('aws_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('aws_cloud_image_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('cloud_resource_ownership_correlation', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('terraform_state_cloud_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('azure_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('gcp_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('workload_cloud_relationship_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('observability_coverage_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_can_assume_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_escalation_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_can_perform_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_logs_to_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_external_principal_grant_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('rds_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('iam_instance_profile_role_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_internet_exposure_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_instance_identity_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('s3_internet_exposure_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('kubernetes_correlation_materialization', 'kubernetes_workload_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('kubernetes_topology_materialization', 'kubernetes_workload_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'security_group_rule_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'security_group_endpoint_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('security_group_reachability_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'payload_entity_key', ''),
        ('ec2_uses_profile_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'ec2_instance_node_materialization:'),
        ('ec2_uses_profile_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'aws_resource_materialization:'),
        ('ec2_block_device_kms_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'ec2_instance_node_materialization:'),
        ('ec2_block_device_kms_posture_materialization', 'cloud_resource_uid', 'canonical_nodes_committed', 'scope_prefix', 'aws_resource_materialization:')
),
eligible AS (
    SELECT work_item_id,
           scope_id,
           generation_id,
           domain,
           conflict_domain,
           COALESCE(conflict_key, scope_id) AS conflict_key,
           COALESCE(visible_at, created_at) AS available_at,
           payload
    FROM active_fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('pending', 'retrying', 'claimed', 'running')
      AND (visible_at IS NULL OR visible_at <= $1)
      AND (claim_until IS NULL OR claim_until <= $1)
),
inflight_leases AS MATERIALIZED (
    SELECT work_item_id,
           domain,
           conflict_domain,
           COALESCE(conflict_key, scope_id) AS conflict_key
    FROM fact_work_items
    WHERE stage = 'reducer'
      AND status IN ('claimed', 'running')
      AND claim_until > $1
),
blocked AS (
    SELECT work_item_id,
           domain,
           conflict_domain,
           conflict_key,
           available_at
    FROM eligible
    WHERE COALESCE(
        (conflict_domain, conflict_key) IN (SELECT conflict_domain, conflict_key FROM inflight_leases),
        FALSE)
),
readiness_blocked AS (
    -- Surface each missing readiness requirement as its own bounded blockage row.
    -- Multi-key domains such as security-group reachability and EC2 profile
    -- edges appear once per missing keyspace/entity-key requirement.
    SELECT eligible.work_item_id,
           eligible.domain,
           'readiness' AS conflict_domain,
           readiness_req.keyspace || ':' || readiness_req.phase || ':' ||
               CASE readiness_req.acceptance_unit_source
                      WHEN 'payload_entity_key' THEN COALESCE(NULLIF(eligible.payload->>'entity_key', ''), eligible.scope_id)
                      WHEN 'scope_prefix' THEN readiness_req.acceptance_unit_prefix || eligible.scope_id
                      ELSE eligible.scope_id
                      END AS conflict_key,
           eligible.available_at
    FROM eligible
    JOIN reducer_claim_readiness_requirements AS readiness_req
      ON readiness_req.domain = eligible.domain
      -- #12876/#12919: the same observability-only exemption the claim gate
      -- applies, shared so an observability-only intent the claim takes is
      -- never reported readiness-blocked here.
      AND (
                eligible.domain <> 'observability_coverage_materialization'
                OR (
                    COALESCE(eligible.payload->>'reason', '') <> 'observability source facts observed'
                    AND COALESCE(NULLIF(eligible.payload->>'entity_key', ''), eligible.scope_id) NOT LIKE 'observability_topology:%'
                )
            )
      AND NOT EXISTS (
          SELECT 1
          FROM graph_projection_phase_state AS readiness_phase
          WHERE readiness_phase.scope_id = eligible.scope_id
            AND readiness_phase.acceptance_unit_id = CASE readiness_req.acceptance_unit_source
                      WHEN 'payload_entity_key' THEN COALESCE(NULLIF(eligible.payload->>'entity_key', ''), eligible.scope_id)
                      WHEN 'scope_prefix' THEN readiness_req.acceptance_unit_prefix || eligible.scope_id
                      ELSE eligible.scope_id
                      END
            AND readiness_phase.source_run_id = eligible.generation_id
            AND readiness_phase.generation_id = eligible.generation_id
            AND readiness_phase.keyspace = readiness_req.keyspace
            AND readiness_phase.phase = readiness_req.phase
      )
),
all_blocked AS (
    SELECT work_item_id, domain, conflict_domain, conflict_key, available_at FROM blocked
    UNION ALL
    SELECT work_item_id, domain, conflict_domain, conflict_key, available_at FROM readiness_blocked
),
blockage_groups AS (
    SELECT domain,
           conflict_domain,
           conflict_key,
           COUNT(DISTINCT work_item_id) AS blocked_count,
           COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(available_at))), 0) AS oldest_blocked_age_seconds
    FROM all_blocked
    GROUP BY domain, conflict_domain, conflict_key
),
holder_map AS MATERIALIZED (
    -- One row mapping each live lease's (conflict_domain, conflict_key), as a
    -- JSON array rendered to text so no key can collide, to the domain holding
    -- it. fact_work_items_reducer_live_lease_uniq allows one live lease per key.
    SELECT COALESCE(
        jsonb_object_agg(jsonb_build_array(conflict_domain, conflict_key)::text, domain),
        '{}'::jsonb) AS by_key
    FROM inflight_leases
),
blockage_rows AS (
    -- Name the domain that holds each fence (#8954). holder_map is one row, so
    -- no join method is left to choose and the lease set is read once whatever
    -- the statistics say. A readiness row has no lease and reports an empty
    -- holder.
    SELECT blockage_groups.domain,
           blockage_groups.conflict_domain,
           blockage_groups.conflict_key,
           COALESCE(holder_map.by_key ->> jsonb_build_array(blockage_groups.conflict_domain, blockage_groups.conflict_key)::text, '') AS holder_domain,
           blockage_groups.blocked_count,
           blockage_groups.oldest_blocked_age_seconds
    FROM blockage_groups
    CROSS JOIN holder_map
),
domain_blocked AS (
    SELECT domain,
           COUNT(DISTINCT work_item_id) AS domain_blocked_count
    FROM all_blocked
    GROUP BY domain
),
active_work_stage AS (
  SELECT ROW_NUMBER() OVER (ORDER BY stage, status) AS ordinal, to_jsonb(section_row) AS section_json
  FROM (
SELECT stage, status, COUNT(*) AS count
FROM active_fact_work_items
GROUP BY stage, status
  ) AS section_row
),
active_work_backlog AS (
  SELECT ROW_NUMBER() OVER (ORDER BY outstanding_count DESC, oldest_outstanding_age_seconds DESC, domain ASC) AS ordinal, to_jsonb(section_row) AS section_json
  FROM (
SELECT domain,
       SUM(outstanding_count) AS outstanding_count,
       SUM(in_flight_count) AS in_flight_count,
       SUM(retrying_count) AS retrying_count,
       SUM(dead_letter_count) AS dead_letter_count,
       SUM(failed_count) AS failed_count,
       MAX(oldest_outstanding_age_seconds) AS oldest_outstanding_age_seconds
FROM (
  SELECT * FROM fact_domain_backlogs
  UNION ALL
  SELECT * FROM shared_projection_domain_backlogs
) AS domain_backlogs
GROUP BY domain
HAVING SUM(outstanding_count) + SUM(in_flight_count) + SUM(retrying_count) + SUM(dead_letter_count) + SUM(failed_count) > 0
  ) AS section_row
),
active_work_queue AS (
  SELECT 1::BIGINT AS ordinal, to_jsonb(section_row) AS section_json
  FROM (
SELECT (SELECT COUNT(*) FROM fact_work_items) AS total_count,
       COUNT(*) FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying')) AS outstanding_count,
       COUNT(*) FILTER (WHERE status = 'pending') AS pending_count,
       COUNT(*) FILTER (WHERE status IN ('claimed', 'running')) AS in_flight_count,
       COUNT(*) FILTER (WHERE status = 'retrying') AS retrying_count,
       COUNT(*) FILTER (WHERE status = 'succeeded') AS succeeded_count,
       COUNT(*) FILTER (WHERE status = 'dead_letter') AS dead_letter_count,
       COUNT(*) FILTER (WHERE status = 'failed') AS failed_count,
	   EXISTS (
	     SELECT 1
	     FROM cross_scope_completion_upgrade_markers
	     WHERE marker_name = 'provenance_edge_identity_upgrade_096'
	   ) AS provenance_edge_identity_upgrade_applied,
	   COUNT(*) FILTER (
	     WHERE provenance_edge_identity_upgrade_required
	       AND stage = 'reducer'
	       AND domain IN ('package_source_correlation', 'container_image_identity')
	       AND status IN ('pending', 'claimed', 'running', 'retrying')
	   ) AS provenance_edge_identity_upgrade_required,
       GREATEST(
         COALESCE(
           EXTRACT(
             EPOCH FROM (
               $1 - (
                 MIN(COALESCE(reopened_at, created_at))
                   FILTER (WHERE status IN ('pending', 'claimed', 'running', 'retrying'))
               )
             )
           ),
           0
         ),
         0
       ) AS oldest_outstanding_age_seconds,
       COUNT(*) FILTER (
         WHERE status IN ('claimed', 'running')
           AND claim_until IS NOT NULL
           AND claim_until < $1
       ) AS overdue_claim_count
FROM active_fact_work_items
  ) AS section_row
),
active_work_blockage AS (
  SELECT ordinal, section_json
  FROM (
    SELECT ROW_NUMBER() OVER (ORDER BY blocked_count DESC, oldest_blocked_age_seconds DESC, domain ASC, conflict_key ASC) AS ordinal, to_jsonb(section_row) AS section_json
    FROM (
SELECT 'reducer' AS stage,
       domain,
       conflict_domain,
       conflict_key,
       holder_domain,
       domain_blocked_count AS blocked_count,
       oldest_blocked_age_seconds
FROM blockage_rows
JOIN domain_blocked USING (domain)
    ) AS section_row
  ) AS ranked
  WHERE ordinal <= 10
),
active_work_failure AS (
  SELECT ordinal, section_json
  FROM (
    SELECT ROW_NUMBER() OVER (ORDER BY updated_at DESC, work_item_id ASC) AS ordinal, to_jsonb(section_row) AS section_json
    FROM (
SELECT stage,
       domain,
       status,
       work_item_id,
       scope_id,
       generation_id,
       COALESCE(failure_class, '') AS failure_class,
       COALESCE(failure_message, '') AS failure_message,
       COALESCE(failure_details, '') AS failure_details,
       updated_at
FROM active_fact_work_items
WHERE status IN ('retrying', 'failed', 'dead_letter')
  AND (
    NULLIF(BTRIM(COALESCE(failure_class, '')), '') IS NOT NULL
    OR NULLIF(BTRIM(COALESCE(failure_message, '')), '') IS NOT NULL
    OR NULLIF(BTRIM(COALESCE(failure_details, '')), '') IS NOT NULL
  )
    ) AS section_row
  ) AS ranked
  WHERE ordinal = 1
)
SELECT 'stage' AS section, ordinal, section_json::text FROM active_work_stage
UNION ALL
SELECT 'backlog', ordinal, section_json::text FROM active_work_backlog
UNION ALL
SELECT 'queue', ordinal, section_json::text FROM active_work_queue
UNION ALL
SELECT 'blockage', ordinal, section_json::text FROM active_work_blockage
UNION ALL
SELECT 'failure', ordinal, section_json::text FROM active_work_failure
ORDER BY section, ordinal
`

func checkSummaryPlan(t *testing.T, name, plan string) {
	t.Helper()
	if !strings.Contains(plan, "actual time") {
		t.Fatalf("%s summary plan has no actuals, so the loops rules cannot run:\n%s", name, plan)
	}
	if err := checkSummaryGateRunsOnce(plan); err != nil {
		t.Fatalf("%s summary plan: %v\n%s", name, err, plan)
	}
	if err := checkSummaryGenerationScans(plan); err != nil {
		t.Fatalf("%s summary plan: %v\nplan:\n%s", name, err, plan)
	}
	t.Logf("%s summary plan:\n%s", name, plan)
}

func explainCTERange(lines []string, name string) (int, int, bool) {
	for i, line := range lines {
		if strings.TrimSpace(line) != "CTE "+name {
			continue
		}
		end := i + 1
		for end < len(lines) && explainIndent(lines[end]) > explainIndent(line) {
			end++
		}
		return i, end, true
	}
	return 0, 0, false
}

func explainLoopLimit(lines []string, i int) int {
	for j := explainParent(lines, i); j >= 0; j = explainParent(lines, j) {
		if name := explainNodeName(lines[j]); name != "Gather" && name != "Gather Merge" {
			continue
		}
		for k := j + 1; k < len(lines) && explainIndent(lines[k]) > explainIndent(lines[j]); k++ {
			detail := strings.TrimSpace(lines[k])
			if strings.HasPrefix(detail, "->") {
				break
			}
			if m := explainWorkersPattern.FindStringSubmatch(detail); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					return n + 1
				}
			}
		}
		return 1
	}
	return 1
}

func explainLoops(line string) (int, bool) {
	m := explainLoopsPattern.FindStringSubmatch(line)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

func explainNodeName(line string) string {
	body := strings.TrimPrefix(strings.TrimSpace(line), "->  ")
	name, _, _ := strings.Cut(body, "  (")
	return strings.TrimSpace(name)
}

func explainParent(lines []string, i int) int {
	for j := i - 1; j >= 0; j-- {
		if strings.TrimSpace(lines[j]) != "" && explainIndent(lines[j]) < explainIndent(lines[i]) {
			return j
		}
	}
	return -1
}

func explainSinglePassParent(name string) bool {
	base := strings.TrimPrefix(name, "Parallel ")
	switch {
	case base == "Hash", name == "Sort", name == "Gather", name == "Gather Merge":
		return true
	default:
		return strings.HasPrefix(base, "Hash ") && strings.HasSuffix(base, " Join")
	}
}

type historyDiff struct {
	oracleRows, candidateRows int64
	oracleOnly, candidateOnly int64
}

func historyExec(ctx context.Context, t *testing.T, conn *sql.Conn, query string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("seed: %v\n%s", err, query)
	}
}

const summaryGenericStatement = "eshu_7009_active_work_summary"

func summaryModeOf(ctx context.Context, t *testing.T, queryer db.Queryer, query string, args ...any) string {
	t.Helper()
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("run summary: %v", err)
	}
	defer func() { _ = rows.Close() }()
	mode := ""
	for rows.Next() {
		var section, raw string
		var ordinal int64
		if err := rows.Scan(&section, &ordinal, &raw); err != nil {
			t.Fatalf("scan summary row: %v", err)
		}
		if section != activeWorkSectionMode {
			continue
		}
		var row struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal([]byte(raw), &row); err != nil {
			t.Fatalf("decode mode row %s: %v", raw, err)
		}
		mode = row.Mode
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("summary rows: %v", err)
	}
	return mode
}

var summaryPlanGateStates = []struct {
	mode string
	seed string
}{
	{mode: activeWorkModeDetail},
	{
		mode: activeWorkModeGrouped,
		seed: "UPDATE fact_work_items SET status = 'succeeded' WHERE status IN ('pending', 'retrying', 'failed'); ANALYZE fact_work_items",
	},
}

func (d historyDiff) equal() bool {
	return d.oracleRows == d.candidateRows && d.oracleOnly == 0 && d.candidateOnly == 0
}

func checkSummaryGateRunsOnce(plan string) error {
	lines := strings.Split(plan, "\n")
	lo, hi, ok := explainCTERange(lines, "fact_work_summary_mode")
	if !ok || hi <= lo+1 {
		return fmt.Errorf("plan has no fact_work_summary_mode CTE")
	}
	if loops, ok := explainLoops(lines[lo+1]); !ok || loops != 1 {
		return fmt.Errorf("gate CTE node %q: want actual loops=1", strings.TrimSpace(lines[lo+1]))
	}
	return nil
}

func explainIndent(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

var (
	explainLoopsPattern   = regexp.MustCompile(`\(actual [^)]*\bloops=(\d+)\)`)
	explainWorkersPattern = regexp.MustCompile(`^Workers Launched: (\d+)$`)
)

// historyEdgeAsOf is the status clock of the edge cases ported from the #7009
// C3 shim fixture; their timestamps and expected values are relative to it.
var historyEdgeAsOf = time.Date(2026, time.October, 5, 2, 1, 41, 0, time.UTC)

const historyBusyWorkSQL = `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, active_generation_id, payload)
SELECT 'bs-' || i, 'repository', 'git', 'bs-' || i, 'git', 'bs-' || i,
       TIMESTAMPTZ '2026-10-04 00:00:00+00', TIMESTAMPTZ '2026-10-04 00:00:00+00', 'active',
       CASE WHEN i % 7 = 0 THEN NULL
            WHEN i % 11 = 0 THEN 'bg-missing-' || i
            ELSE 'bg-' || i || '-3' END,
       '{}'::jsonb
FROM generate_series(1, 40) AS i;
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
SELECT 'bg-' || i || '-' || g, 'bs-' || i, 'snapshot', ts, ts,
       CASE WHEN g = 3 AND i % 7 <> 0 AND i % 11 <> 0 THEN 'active' ELSE 'superseded' END, '{}'::jsonb
FROM generate_series(1, 40) AS i
CROSS JOIN generate_series(0, 4) AS g
CROSS JOIN LATERAL (
  SELECT TIMESTAMPTZ '2026-10-04 00:00:00+00'
         + make_interval(hours => CASE WHEN g >= 2 AND i % 3 = 0 THEN 2 ELSE g END) AS ts
) AS stamp;
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status,
  conflict_domain, conflict_key, claim_until, visible_at, failure_message, payload, created_at, updated_at)
SELECT 'bw-' || n, 'bs-' || scope_n,
       CASE WHEN n % 97 = 0 THEN 'bg-' || (1 + (n + 1) % 40) || '-' || n % 5
            ELSE 'bg-' || scope_n || '-' || n % 5 END,
       CASE WHEN n % 4 = 0 THEN 'projector' ELSE 'reducer' END,
       (ARRAY['package_source_correlation', 'gcp_relationship_materialization', 'alpha', 'beta',
              'container_image_identity'])[1 + (n / 5) % 5],
       status, 'busy',
       CASE WHEN status IN ('claimed', 'running') THEN 'bk-' || n ELSE 'bk-' || (n - 10) END,
       CASE WHEN status IN ('claimed', 'running') THEN
              TIMESTAMPTZ '2026-10-05 02:01:41+00'
              + CASE WHEN n % 20 < 10 THEN INTERVAL '-1 minute' ELSE INTERVAL '10 minutes' END
       END,
       CASE WHEN n % 30 = 0 THEN TIMESTAMPTZ '2026-10-05 03:01:41+00' END,
       CASE WHEN status IN ('retrying', 'failed', 'dead_letter') AND n % 3 <> 0 THEN 'busy-fail-' || n END,
       jsonb_build_object('entity_key', 'ek-' || n % 7),
       TIMESTAMPTZ '2026-10-05 02:01:41+00' - make_interval(mins => n % 300),
       TIMESTAMPTZ '2026-10-05 02:01:41+00' - make_interval(mins => n % 17)
FROM generate_series(1, 3000) AS n
CROSS JOIN LATERAL (
  SELECT 1 + n % 40 AS scope_n,
         CASE WHEN n % 10 IN (0, 1)
              THEN (ARRAY['pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter'])[1 + (n / 10) % 6]
              WHEN n % 50 = 3 THEN 'quarantined'
              WHEN n % 10 = 2 THEN 'superseded'
              ELSE 'succeeded' END AS status
) AS shape;
INSERT INTO graph_projection_phase_state (scope_id, acceptance_unit_id, source_run_id, generation_id,
  keyspace, phase, committed_at, updated_at)
SELECT 'bs-' || i, 'ek-1', 'bg-' || i || '-3', 'bg-' || i || '-3', 'cloud_resource_uid',
       'canonical_nodes_committed', TIMESTAMPTZ '2026-10-05 01:00:00+00', TIMESTAMPTZ '2026-10-05 01:00:00+00'
FROM generate_series(1, 40) AS i;
ANALYZE`

func readSummaryMode(ctx context.Context, t *testing.T, conn *sql.Conn, query string, asOf time.Time) (string, float64) {
	t.Helper()
	var raw string
	if err := conn.QueryRowContext(ctx, `SELECT section_json FROM (`+query+`) AS summary WHERE section = $2`,
		asOf, store.ActiveWorkSectionMode).Scan(&raw); err != nil {
		t.Fatalf("read mode row: %v", err)
	}
	var row struct {
		Mode     string  `json:"mode"`
		Estimate float64 `json:"estimate"`
	}
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatalf("decode mode row %s: %v", raw, err)
	}
	return row.Mode, row.Estimate
}
