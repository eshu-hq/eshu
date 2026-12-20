// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// idempotencyKeyHeader is the optional key backfill, dead-letter, skip and
// reindex read. invalidHeaderKey holds a space, outside the visible ASCII
// range core accepts.
const (
	idempotencyKeyHeader = "Idempotency-Key"
	invalidHeaderKey     = "two words"
	proofNote            = "least-privilege proof"
)

// scopeSeed names one planted ingestion scope and, when it has one, its
// active generation.
type scopeSeed struct{ scope, sourceKey, gen string }

// plantScope plants a repository scope; withGeneration adds an active
// generation and pins it as the scope's active_generation_id.
func (db *liveDatabase) plantScope(t *testing.T, scopeID, sourceKey string, withGeneration bool) scopeSeed {
	t.Helper()
	now := time.Now().UTC()
	s := scopeSeed{scope: scopeID, sourceKey: sourceKey}
	db.exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', '{}'::jsonb)`, scopeID, sourceKey, now)
	if withGeneration {
		s.gen = scopeID + "-gen"
		db.exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'test', $3, $3, 'active', '{}'::jsonb)`, s.gen, scopeID, now)
		db.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, s.gen)
	}
	return s
}

// skipSeed is seedWork plus three more unleased reducer rows a skip takes:
// a pending container_image_identity row, a retrying
// package_source_correlation row and a pending workload_materialization row.
type skipSeed struct {
	workSeed
	pendingImage, retryingPackage, pendingWorkload string
}

// eligible is every row a skip of the scope dead-letters.
func (s skipSeed) eligible() []string {
	return []string{s.redFailed, s.pendingImage, s.retryingPackage, s.pendingWorkload}
}

func (db *liveDatabase) seedSkip(t *testing.T, p string) skipSeed {
	t.Helper()
	s := skipSeed{workSeed: db.seedWork(t, p), pendingImage: p + "-pend-image", retryingPackage: p + "-retry-package", pendingWorkload: p + "-pend-workload"}
	past := time.Now().UTC().Add(-time.Hour)
	for _, row := range []struct{ id, domain, status string }{
		{s.pendingImage, "container_image_identity", "pending"},
		{s.retryingPackage, "package_source_correlation", "retrying"},
		{s.pendingWorkload, "workload_materialization", "pending"},
	} {
		db.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, created_at, updated_at, payload)
VALUES ($1, $2, $3, 'reducer', $4, $5, 1, $6, $6, '{}'::jsonb)`, row.id, s.scope, s.genActive, row.domain, row.status, past)
	}
	db.exec(`ANALYZE fact_work_items`)
	return s
}

// workItemStates reads each work item as
// "status/failure_class/lease_owner/operator_note/prior_status", with "-"
// for an absent value. The last two come from failure_details.
func (db *liveDatabase) workItemStates(t *testing.T, ids []string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT work_item_id, status || '/' || coalesce(failure_class, '-') || '/' || coalesce(lease_owner, '-') || '/' ||
    coalesce(failure_details::jsonb ->> 'operator_note', '-') || '/' || coalesce(failure_details::jsonb #>> '{prior_failure,status}', '-')
FROM fact_work_items WHERE work_item_id = ANY($1)`, ids)
}

// reindexSeed names a git default-branch scope the catalog resolves by
// name, and a repository scope it resolves but reindex refuses.
type reindexSeed struct{ gitScope, name, plainScope, plainName string }

func (db *liveDatabase) seedReindex(t *testing.T, p string) reindexSeed {
	t.Helper()
	s := reindexSeed{gitScope: scope.GitRepositoryScopePrefix + p + "-repo", name: p + "-name", plainScope: p + "-plain", plainName: p + "-plain-name"}
	now := time.Now().UTC()
	for _, row := range []struct{ id, name string }{{s.gitScope, s.name}, {s.plainScope, s.plainName}} {
		db.exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', jsonb_build_object('repo_id', $3::text, 'name', $4::text))`,
			row.id, now, row.id+"-rid", row.name)
	}
	return s
}

// fleetWatermark reads the repository ingester's reindex watermark; the
// zero time when it has none.
func (db *liveDatabase) fleetWatermark(t *testing.T) time.Time {
	t.Helper()
	var at sql.NullTime
	err := db.admin.QueryRowContext(db.ctx, `SELECT reindex_request_requested_at FROM runtime_ingester_control WHERE ingester = $1`,
		runtime.ReindexIngesterRepository).Scan(&at)
	if err != nil && err != sql.ErrNoRows {
		t.Fatalf("read fleet watermark: %v", err)
	}
	return at.Time
}

// repositoryWatermarks reads repository_reindex_requests rows of scopes as
// RFC 3339 times.
func (db *liveDatabase) repositoryWatermarks(t *testing.T, scopes ...string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT scope_id, to_char(requested_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US')
FROM repository_reindex_requests WHERE scope_id = ANY($1)`, scopes)
}

// plantCompletedKey writes a completed ledger row the way another request
// leaves it: a fingerprint no request of the operation under test has.
func (db *liveDatabase) plantCompletedKey(t *testing.T, key string) {
	t.Helper()
	db.exec(`INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at, completed_at)
VALUES ($1, 'another-request', $2, now(), now())`, key, admin.ReplayRequestStatusCompleted)
}

// headerKeyCase is one operation's keyed request pair.
type headerKeyCase struct {
	// reason is the operation's audit reason-code prefix.
	reason, route string
	// success is the route's success status; accepted is the reason code
	// of the allowed event a fresh request appends.
	success  int
	accepted string
	// body is the keyed request; other differs from it under the same key.
	body, other map[string]any
}

// requireHeaderKeyContract runs core's optional-key contract under key: a
// fresh request, its duplicate, the same key with another request, a key
// another request completed, and an invalid header. It checks the ledger
// and its own exact audit delta, and returns the fresh and duplicate
// replies.
func requireHeaderKeyContract(t *testing.T, db *liveDatabase, mux *http.ServeMux, c headerKeyCase, key string) (fresh, dup adminReply) {
	t.Helper()
	before := db.auditReasons(t)
	fresh = requireReply(t, c.reason+" fresh keyed", postKeyed(mux, c.route, key, c.body), c.success)
	if fresh.duplicate() || fresh.body["idempotency_key"] != key {
		t.Fatalf("%s fresh keyed: %s, want a fresh answer echoing %q", c.reason, fresh.raw, key)
	}
	dup = requireReply(t, c.reason+" duplicate", postKeyed(mux, c.route, key, c.body), c.success)
	if !dup.duplicate() || dup.body["idempotency_key"] != key {
		t.Fatalf("%s duplicate: %s, want the recorded outcome", c.reason, dup.raw)
	}
	requireReply(t, c.reason+" same key, other request", postKeyed(mux, c.route, key, c.other), http.StatusConflict)
	foreign := key + "-foreign"
	db.plantCompletedKey(t, foreign)
	requireReply(t, c.reason+" key another request completed", postKeyed(mux, c.route, foreign, c.body), http.StatusConflict)
	requireReply(t, c.reason+" invalid header", postKeyed(mux, c.route, invalidHeaderKey, c.body), http.StatusBadRequest)
	done := admin.ReplayRequestStatusCompleted
	requireStates(t, "ledger", db.ledgerStatus(t, key, foreign), []string{key, foreign}, done)
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{
		c.accepted: 1, c.reason + "_idempotent_replay": 1, c.reason + "_idempotency_key_reused": 2,
		c.reason + "_refused_invalid_idempotency_key": 1,
	})
	return fresh, dup
}

// withoutLedger is grants minus its admin_replay_requests rows.
func withoutLedger(grants []mutation.Grant) []mutation.Grant {
	return slices.DeleteFunc(slices.Clone(grants), func(g mutation.Grant) bool { return g.Table == replayLedgerTable })
}

// requireLedgerOnlyForKeyed proves the ledger rows serve the keyed path
// only: a role without them answers a keyless request with success and a
// keyed one with 500, claiming nothing.
func requireLedgerOnlyForKeyed(t *testing.T, db *liveDatabase, mount func(*http.ServeMux, mutation.Deps) error, grants []mutation.Grant,
	c headerKeyCase, auditRole, key string,
) {
	t.Helper()
	mux := opMux(t, db, mount, db.createRole(t, withoutLedger(grants)), auditRole, minimalityMode, nil)
	requireReply(t, c.reason+" keyless without the ledger rows", postAdmin(mux, c.route, c.body), c.success)
	requireReply(t, c.reason+" keyed without the ledger rows", postKeyed(mux, c.route, key, c.body), http.StatusInternalServerError)
	if got := db.ledgerStatus(t, key); len(got) != 0 {
		t.Fatalf("denied claim left ledger rows %v", got)
	}
}

// requireStrandedKey posts a keyed request whose mutation or finalize the
// role cannot run: 500, the key stays in_progress, a same-key retry is a
// 409, and no audit event is appended. The caller checks the mutation.
func requireStrandedKey(t *testing.T, db *liveDatabase, mux *http.ServeMux, route, key string, body map[string]any) {
	t.Helper()
	before := db.auditReasons(t)
	requireReply(t, "keyed post with a grant missing", postKeyed(mux, route, key, body), http.StatusInternalServerError)
	requireStates(t, "ledger", db.ledgerStatus(t, key), []string{key}, admin.ReplayRequestStatusInProgress)
	requireReply(t, "retry with the stranded key", postKeyed(mux, route, key, body), http.StatusConflict)
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{})
}

// ledgerClaimSteps are the claim, the fresh duplicate claim, and the stale
// CAS reclaim of one key, in handler order; a denied duplicate claim or
// reclaim leaves the key in_progress.
func ledgerClaimSteps(db *liveDatabase, store query.AdminStore, key string) []storeStep {
	claimAt := time.Now().UTC().Truncate(time.Microsecond)
	return []storeStep{
		{name: "claim", run: func() error {
			_, err := store.ClaimReplayIdempotency(db.ctx, key, "fingerprint", claimAt, admin.DefaultInProgressExpiry)
			return err
		}, unchanged: func(t *testing.T) {
			if got := db.ledgerStatus(t, key); len(got) != 0 {
				t.Fatalf("denied claim left ledger rows %v", got)
			}
		}},
		{name: "duplicate claim", run: func() error {
			_, err := store.ClaimReplayIdempotency(db.ctx, key, "fingerprint", claimAt, admin.DefaultInProgressExpiry)
			return err
		}, unchanged: func(t *testing.T) { requireKeyInProgress(t, db, key) }},
		{name: "reclaim stale", run: func() error {
			_, err := store.ClaimReplayIdempotency(db.ctx, key, "fingerprint", claimAt.Add(2*admin.DefaultInProgressExpiry), admin.DefaultInProgressExpiry)
			return err
		}, unchanged: func(t *testing.T) { requireKeyInProgress(t, db, key) }},
	}
}

// ledgerCompleteStep is the fenced finalize of key; denied, it leaves the key
// in_progress.
func ledgerCompleteStep(db *liveDatabase, store query.AdminStore, key string) storeStep {
	return storeStep{name: "complete", run: func() error {
		var claimedAt time.Time
		if err := db.admin.QueryRowContext(db.ctx, `SELECT created_at FROM admin_replay_requests WHERE idempotency_key = $1`, key).Scan(&claimedAt); err != nil {
			return err
		}
		return store.CompleteReplayIdempotency(db.ctx, key, claimedAt, 1, []string{"outcome"}, time.Now().UTC())
	}, unchanged: func(t *testing.T) { requireKeyInProgress(t, db, key) }}
}

func requireKeyInProgress(t *testing.T, db *liveDatabase, key string) {
	t.Helper()
	requireStates(t, "ledger", db.ledgerStatus(t, key), []string{key}, admin.ReplayRequestStatusInProgress)
}

// requireLockDenied fails unless LOCK TABLE table IN EXCLUSIVE MODE is
// denied: no column privilege satisfies LOCK TABLE.
func requireLockDenied(t *testing.T, db *liveDatabase, pool *sql.DB, who, table string) {
	t.Helper()
	tx, err := pool.BeginTx(db.ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(db.ctx, fmt.Sprintf(`LOCK TABLE %s IN EXCLUSIVE MODE`, table))
	if got := sqlState(err); got != sqlStateDenied {
		t.Fatalf("%s LOCK TABLE %s: SQLSTATE %q (err %v), want %s", who, table, got, err, sqlStateDenied)
	}
}
