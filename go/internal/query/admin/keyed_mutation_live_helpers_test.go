// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/store"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
	maintenance "github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
)

// Fixture for the #11759 keyed admin mutation contention proof. One scope
// holds keyedLiveRows failed reducer rows behind a 1 ms per-row update
// trigger, so overlapping dead-letter, skip, and replay statements really
// interleave. Each replica is an admin Handler on its own pool over the
// real admin store, maintenance stores, and governance audit store.
const (
	keyedLiveScope     = "km"
	keyedLiveRows      = 40
	keyedLiveRepos     = 24
	keyedLivePoolConns = 4
)

// keyedLiveCatalog resolves km-repo-NN to one git default-branch scope.
// The catalog lookup is a read outside every conflict domain under proof.
type keyedLiveCatalog struct{}

func (keyedLiveCatalog) MatchRepositories(_ context.Context, selector string) ([]querycontract.RepositoryCatalogEntry, error) {
	if !strings.HasPrefix(selector, "km-repo-") {
		return nil, nil
	}
	id := "repository:" + selector
	return []querycontract.RepositoryCatalogEntry{{ID: id, ScopeID: "git-repository-scope:" + id}}, nil
}

// keyedLivePool opens one replica pool whose sessions resolve the proof
// schema first.
func keyedLivePool(t *testing.T, dsn, schema string, conns int) *sql.DB {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	cfg.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// keyedLiveAudit wraps the governance audit store to surface the append
// errors the handler drops by design (an audit write never fails the
// action), so the proof can tell a lost row from a never-written one.
type keyedLiveAudit struct {
	inner auditstore.GovernanceAuditStore
	mu    sync.Mutex
	errs  []string
}

func (a *keyedLiveAudit) Append(ctx context.Context, events []governanceaudit.Event) error {
	err := a.inner.Append(ctx, events)
	if err != nil {
		a.mu.Lock()
		for _, event := range events {
			a.errs = append(a.errs, event.CorrelationID+" "+event.ReasonCode+": "+err.Error())
		}
		a.mu.Unlock()
	}
	return err
}

// appendErrors returns and clears the recorded append failures.
func (a *keyedLiveAudit) appendErrors() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.errs
	a.errs = nil
	return out
}

// keyedLiveReplica mounts the production admin handler on pool.
func keyedLiveReplica(pool *sql.DB, auditLog *keyedLiveAudit) *http.ServeMux {
	return testutil.MountAdminHandler(&admin.Handler{
		Store:               store.NewStore(pool),
		Audit:               auditLog,
		Reindexer:           maintenance.NewStatusRequestStore(postgres.SQLDB{DB: pool}),
		Repositories:        keyedLiveCatalog{},
		RepositoryReindexer: maintenance.NewRepositoryReindexStore(postgres.SQLDB{DB: pool}),
	})
}

// seedKeyedLive inserts the scope, its active generation, the failed rows,
// and the per-row update sleep trigger.
func seedKeyedLive(t *testing.T, ctx context.Context, base *sql.DB, at time.Time) {
	t.Helper()
	interleaveExec(t, ctx, base, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $1 || '-g', '{}'::jsonb)`, keyedLiveScope, at)
	interleaveExec(t, ctx, base, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
VALUES ($1 || '-g', $1, 'snapshot', 'x', $2, $2, 'active', $2, NULL, '{}'::jsonb)`, keyedLiveScope, at)
	interleaveExec(t, ctx, base, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, failure_class, payload, created_at, updated_at)
SELECT 'km-w' || lpad(g::text, 3, '0'), $1, $1 || '-g', 'reducer', 'workload_identity', 'scope',
    'km-w' || g, 'failed', 3, 'retry_exhausted', jsonb_build_object('source_system', 'git'),
    $2::timestamptz, $2::timestamptz + g * interval '1 second'
FROM generate_series(1, $3::int) AS g`, keyedLiveScope, at, keyedLiveRows)
	interleaveExec(t, ctx, base, `
CREATE FUNCTION keyed_live_sleep() RETURNS trigger LANGUAGE plpgsql AS $fn$
BEGIN PERFORM pg_sleep(0.001); RETURN NEW; END $fn$`)
	interleaveExec(t, ctx, base, `
CREATE TRIGGER zz_keyed_live_sleep BEFORE UPDATE ON fact_work_items
FOR EACH ROW EXECUTE FUNCTION keyed_live_sleep()`)
}

// resetKeyedLive returns every row to failed before a round.
func resetKeyedLive(t *testing.T, ctx context.Context, base *sql.DB, at time.Time) {
	t.Helper()
	interleaveExec(t, ctx, base, `
UPDATE fact_work_items SET status = 'failed', failure_class = 'retry_exhausted', lease_owner = NULL,
    claim_until = NULL, failure_details = NULL,
    updated_at = $1::timestamptz + (substr(work_item_id, 5)::int * interval '1 second')
WHERE scope_id = $2`, at, keyedLiveScope)
}

// keyedLiveResult is one request's answer.
type keyedLiveResult struct {
	group  string
	keyed  bool
	status int
	body   map[string]any
}

// outcome is the comparable effect handle of an answer: the sorted work
// item ids, the backfill request id, or the recorded watermarks.
func (r keyedLiveResult) outcome() string {
	switch {
	case r.body["backfill_request"] != nil:
		request, _ := r.body["backfill_request"].(map[string]any)
		return fmt.Sprint(request["backfill_request_id"], "@", request["created_at"])
	case r.body["requested_at"] != nil:
		return fmt.Sprint(r.body["requested_at"])
	case r.body["repositories"] != nil:
		encoded, _ := json.Marshal(r.body["repositories"])
		return string(encoded)
	}
	var ids []string
	if items, ok := r.body["items"].([]any); ok {
		for _, item := range items {
			row, _ := item.(map[string]any)
			ids = append(ids, fmt.Sprint(row["work_item_id"]))
		}
	} else if recorded, ok := r.body["work_item_ids"].([]any); ok {
		for _, id := range recorded {
			ids = append(ids, fmt.Sprint(id))
		}
	}
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

// postKeyedLive posts body to path with an optional Idempotency-Key and a
// distinct correlation id.
func postKeyedLive(t *testing.T, mux *http.ServeMux, group, path, body, key, correlationID string) keyedLiveResult {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Correlation-ID", correlationID)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	result := keyedLiveResult{group: group, keyed: key != "", status: rec.Code}
	if err := json.Unmarshal(rec.Body.Bytes(), &result.body); err != nil {
		t.Errorf("%s: decode %d body %q: %v", group, rec.Code, rec.Body.String(), err)
	}
	return result
}

// keyedLiveCounts reports the row counts the proof reports before and after.
func keyedLiveCounts(t *testing.T, ctx context.Context, base *sql.DB) string {
	t.Helper()
	var parts []string
	for _, q := range []struct{ name, sql string }{
		{"fact_work_items failed", `SELECT count(*) FROM fact_work_items WHERE status = 'failed'`},
		{"fact_work_items dead_letter", `SELECT count(*) FROM fact_work_items WHERE status = 'dead_letter'`},
		{"fact_work_items pending", `SELECT count(*) FROM fact_work_items WHERE status = 'pending'`},
		{"fact_backfill_requests", `SELECT count(*) FROM fact_backfill_requests`},
		{"admin_replay_requests", `SELECT count(*) FROM admin_replay_requests`},
		{"repository_reindex_requests", `SELECT count(*) FROM repository_reindex_requests`},
		{"governance_audit_events", `SELECT count(*) FROM governance_audit_events`},
	} {
		var n int
		if err := base.QueryRowContext(ctx, q.sql).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", q.name, err)
		}
		parts = append(parts, fmt.Sprintf("%s=%d", q.name, n))
	}
	return strings.Join(parts, " ")
}

// keyedLiveScalar scans one integer.
func keyedLiveScalar(t *testing.T, ctx context.Context, base *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := base.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("scan %.60s: %v", query, err)
	}
	return n
}
