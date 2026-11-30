// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// workSeed names the rows one replay or reopen fixture planted for one
// scope. Every fact_work_items row starts with attempt_count 3.
type workSeed struct {
	scope, sourceKey, genActive, genStale string
	// Replay targets: terminal rows on the active generation.
	projDead, redFailed, redImage, redPackage string
	// Rows a replay must leave alone: a projector row on the superseded
	// generation and a row in an unsafe failure class.
	projStale, unsafe, unsafeClass string
	// Reopen targets and a claimed row a reopen must leave alone.
	succWorkload, succSubmodule, claimed string
	// Two completed repo_dependency intents, each with an acceptance row.
	intents []string
}

// replayable is the set a scope-selector replay moves to pending.
func (s workSeed) replayable() []string {
	return []string{s.projDead, s.redFailed, s.redImage, s.redPackage}
}

// replayableReducers is the reducer subset of replayable.
func (s workSeed) replayableReducers() []string {
	return []string{s.redFailed, s.redImage, s.redPackage}
}

// seedWork plants one scope with a source key, a superseded and an active
// generation (the scope's pinned pointer), the work items above and two
// completed repo_dependency intents. The container_image_identity and
// package_source_correlation reducer rows seed the provenance update
// trigger's path.
func (db *liveDatabase) seedWork(t *testing.T, p string) workSeed {
	t.Helper()
	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	s := workSeed{
		scope: p + "-scope", sourceKey: p + "-key", genActive: p + "-gen", genStale: p + "-gen-stale",
		projDead: p + "-proj", redFailed: p + "-red-failed", redImage: p + "-red-image", redPackage: p + "-red-package",
		projStale: p + "-proj-stale", unsafe: p + "-unsafe", unsafeClass: recovery.UnsafeReplayFailureClasses()[0],
		succWorkload: p + "-succ-workload", succSubmodule: p + "-succ-submodule", claimed: p + "-claimed",
	}
	db.exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', '{}'::jsonb)`, s.scope, s.sourceKey, now)
	db.exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'test', $3, $3, 'superseded', '{}'::jsonb)`, s.genStale, s.scope, past)
	db.exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'test', $3, $3, 'active', '{}'::jsonb)`, s.genActive, s.scope, now)
	db.exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, s.scope, s.genActive)
	item := func(id, gen, stage, domain, status string, class any) {
		db.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, failure_class, failure_message, created_at, updated_at, payload)
VALUES ($1, $2, $3, $4, $5, $6, 3, $7, 'boom', $8, $8, '{}'::jsonb)`, id, s.scope, gen, stage, domain, status, class, past)
	}
	item(s.projDead, s.genActive, "projector", "source_local", "dead_letter", "retry_exhausted")
	item(s.redFailed, s.genActive, "reducer", "workload_materialization", "failed", nil)
	item(s.redImage, s.genActive, "reducer", "container_image_identity", "dead_letter", "retry_exhausted")
	item(s.redPackage, s.genActive, "reducer", "package_source_correlation", "dead_letter", "retry_exhausted")
	item(s.projStale, s.genStale, "projector", "source_local", "dead_letter", "retry_exhausted")
	item(s.unsafe, s.genActive, "reducer", "workload_materialization", "dead_letter", s.unsafeClass)
	item(s.succWorkload, s.genActive, "reducer", "workload_materialization", "succeeded", nil)
	item(s.succSubmodule, s.genActive, "reducer", "submodule_pin", "succeeded", nil)
	db.exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_key, status,
    attempt_count, lease_owner, claim_until, created_at, updated_at, payload)
VALUES ($1, $2, $3, 'reducer', 'workload_materialization', $1, 'claimed', 1, 'w', $4, $5, $5, '{}'::jsonb)`,
		s.claimed, s.scope, s.genActive, now.Add(time.Hour), past)
	for i := range 2 {
		id := fmt.Sprintf("%s-intent-%d", p, i)
		unit := fmt.Sprintf("%s-unit-%d", p, i)
		run := fmt.Sprintf("%s-run-%d", p, i)
		db.exec(`INSERT INTO shared_projection_intents (intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
    repository_id, source_run_id, generation_id, payload, created_at, completed_at)
VALUES ($1, 'repo_dependency', 'p0', $2, $3, 'repo', $4, $5, '{}'::jsonb, $6, $7)`, id, s.scope, unit, run, s.genActive, past, now)
		db.exec(`INSERT INTO shared_projection_acceptance (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $5)`, s.scope, unit, run, s.genActive, now)
		s.intents = append(s.intents, id)
	}
	db.exec(`ANALYZE fact_work_items, ingestion_scopes, scope_generations, shared_projection_intents, shared_projection_acceptance`)
	return s
}

// workStates reads each work item as "status/upgrade_required/reason",
// where reason is last_requeue_reason or "-".
func (db *liveDatabase) workStates(t *testing.T, ids []string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT work_item_id, status || '/' || provenance_edge_identity_upgrade_required::text || '/' ||
    coalesce(last_requeue_reason, '-') FROM fact_work_items WHERE work_item_id = ANY($1)`, ids)
}

// workStatus reads only the status of each work item.
func (db *liveDatabase) workStatus(t *testing.T, ids []string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT work_item_id, status FROM fact_work_items WHERE work_item_id = ANY($1)`, ids)
}

// intentStates reads each intent as "open" or "completed".
func (db *liveDatabase) intentStates(t *testing.T, ids []string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT intent_id, CASE WHEN completed_at IS NULL THEN 'open' ELSE 'completed' END
FROM shared_projection_intents WHERE intent_id = ANY($1)`, ids)
}

// ledgerStatus reads the admin_replay_requests status of each key; a key
// with no row is absent from the map.
func (db *liveDatabase) ledgerStatus(t *testing.T, keys ...string) map[string]string {
	t.Helper()
	return db.statusMap(t, `SELECT idempotency_key, status FROM admin_replay_requests WHERE idempotency_key = ANY($1)`, keys)
}

// replayEvents counts fact_replay_events rows per work item of one scope.
func (db *liveDatabase) replayEvents(t *testing.T, scope string) map[string]int {
	t.Helper()
	rows, err := db.admin.QueryContext(db.ctx, `SELECT work_item_id, count(*) FROM fact_replay_events WHERE scope_id = $1 GROUP BY work_item_id`, scope)
	if err != nil {
		t.Fatalf("count replay events: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			t.Fatalf("scan replay events: %v", err)
		}
		out[id] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("count replay events: %v", err)
	}
	return out
}

// opMux mounts one operation over a pool running as opRole, with audit over
// a pool running as auditRole and the given instruments.
func opMux(t *testing.T, db *liveDatabase, mount func(*http.ServeMux, mutation.Deps) error, opRole, auditRole, mode string, inst *telemetry.Instruments) *http.ServeMux {
	t.Helper()
	auditStore := query.CoreGovernanceAuditStore(db.rolePool(t, auditRole, mode), nil, nil)
	mux := http.NewServeMux()
	deps := mutation.Deps{DB: db.rolePool(t, opRole, mode), Audit: query.CoreGovernanceAuditAppender(auditStore), Instruments: inst}
	if err := mount(mux, deps); err != nil {
		t.Fatalf("mount: %v", err)
	}
	return mux
}

// adminReply is a decoded admin mutation answer.
type adminReply struct {
	code int
	body map[string]any
	raw  string
}

func (r adminReply) duplicate() bool { b, _ := r.body["duplicate"].(bool); return b }

func (r adminReply) number(field string) int { n, _ := r.body[field].(float64); return int(n) }

// postAdmin posts body to route as the shared principal with no
// Idempotency-Key header. It never calls t.Fatal, so it is safe from
// goroutines.
func postAdmin(mux *http.ServeMux, route string, body map[string]any) adminReply {
	return postKeyed(mux, route, "", body)
}

// postKeyed is postAdmin with an Idempotency-Key header; an empty key sends
// none. It never calls t.Fatal, so it is safe from goroutines.
func postKeyed(mux *http.ServeMux, route, key string, body map[string]any) adminReply {
	payload, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(string(payload)))
	if key != "" {
		req.Header.Set(idempotencyKeyHeader, key)
	}
	req = req.WithContext(query.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	reply := adminReply{code: rec.Code, raw: strings.TrimSpace(rec.Body.String())}
	_ = json.Unmarshal(rec.Body.Bytes(), &reply.body)
	return reply
}

// requireReply fails unless the reply has the wanted status.
func requireReply(t *testing.T, what string, got adminReply, want int) adminReply {
	t.Helper()
	if got.code != want {
		t.Fatalf("%s: status %d (%s), want %d", what, got.code, got.raw, want)
	}
	return got
}

// concurrentPosts posts the same body n times at once and returns the
// replies.
func concurrentPosts(mux *http.ServeMux, route string, body map[string]any, n int) []adminReply {
	return concurrentKeyedPosts(mux, route, "", body, n)
}

// concurrentKeyedPosts is concurrentPosts with an Idempotency-Key header on
// every post; an empty key sends none.
func concurrentKeyedPosts(mux *http.ServeMux, route, key string, body map[string]any, n int) []adminReply {
	replies := make([]adminReply, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			replies[i] = postKeyed(mux, route, key, body)
		}()
	}
	close(start)
	wg.Wait()
	return replies
}

// requireOneFreshWinner fails unless exactly one reply is a fresh 200 and
// every other one is a 409 or a duplicate 200. It returns the winner.
func requireOneFreshWinner(t *testing.T, replies []adminReply) adminReply {
	t.Helper()
	return requireOneFreshWinnerAt(t, replies, http.StatusOK)
}

// requireOneFreshWinnerAt is requireOneFreshWinner for a route whose
// success status is success (reindex answers 202).
func requireOneFreshWinnerAt(t *testing.T, replies []adminReply, success int) adminReply {
	t.Helper()
	var fresh []adminReply
	for _, r := range replies {
		switch {
		case r.code == success && !r.duplicate():
			fresh = append(fresh, r)
		case r.code == success, r.code == http.StatusConflict:
		default:
			t.Fatalf("concurrent post answered %d (%s), want %d or 409", r.code, r.raw, success)
		}
	}
	if len(fresh) != 1 {
		t.Fatalf("concurrent posts with one key gave %d fresh %ds, want 1: %+v", len(fresh), success, replies)
	}
	return fresh[0]
}

// meteredInstruments returns instruments over a manual reader.
func meteredInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("mutation-live"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

// counterTotal sums an int64 counter's points whose attribute key equals
// value.
func counterTotal(t *testing.T, reader *sdkmetric.ManualReader, name, key, value string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != name || !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				if v, _ := point.Attributes.Value(attribute.Key(key)); v.AsString() == value {
					total += point.Value
				}
			}
		}
	}
	return total
}

// storeStep is one store call of a necessity scenario, with the check that
// its own effect is absent after it was denied.
type storeStep struct {
	name      string
	run       func() error
	unchanged func(t *testing.T)
}

// requireFirstDenial runs steps in order until one fails. It fails unless a
// step was denied with 42501, or 42P01 when the removed unit is the schema
// row, and then runs that step's unchanged check.
func requireFirstDenial(t *testing.T, label string, schemaUnit bool, steps []storeStep) {
	t.Helper()
	for _, step := range steps {
		err := step.run()
		if err == nil {
			continue
		}
		got := sqlState(err)
		if got != sqlStateDenied && (got != sqlStateUndefinedTable || !schemaUnit) {
			t.Fatalf("without %s, step %s failed with SQLSTATE %q (err %v), want %s", label, step.name, got, err, sqlStateDenied)
		}
		if step.unchanged != nil {
			step.unchanged(t)
		}
		return
	}
	t.Fatalf("every step succeeded without %s: the unit is not needed", label)
}
