// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const requeueCounter = "eshu_dp_reducer_requeue_total"

// TestAdminReplayReopenConsumerLive mounts the replay and reopen routes over
// their own least-privilege roles, built from the exported surface only, and
// drives both against one seeded scope: replay moves a failed reducer row
// to pending, a replay key is refused on reopen because the two share
// admin_replay_requests, and reopen moves a succeeded reducer row to pending.
//
// It needs a database already bootstrapped by core at the pinned parent
// commit and the disposable opt-in; see openLiveConsumer.
func TestAdminReplayReopenConsumerLive(t *testing.T) {
	c := openLiveConsumer(t)
	ctx := c.ctx
	instruments, reader := meteredInstruments(t)
	audit := c.auditAppender(t, instruments)
	replayMux := http.NewServeMux()
	reopenMux := http.NewServeMux()
	for _, m := range []struct {
		mux   *http.ServeMux
		id    coreserve.AdminMutationOperationID
		mount func(*http.ServeMux, coreserve.AdminMutationDeps) error
	}{
		{replayMux, coreserve.AdminMutationReplay, coreserve.MountAdminReplay},
		{reopenMux, coreserve.AdminMutationReopen, coreserve.MountAdminReopen},
	} {
		deps := coreserve.AdminMutationDeps{DB: c.rolePool(t, operationGrants(t, m.id)), Audit: audit, Instruments: instruments}
		if err := m.mount(m.mux, deps); err != nil {
			t.Fatalf("mount %s: %v", m.id, err)
		}
	}

	prefix := "coreserve-" + randomSuffix(t)
	scope, failed, succeeded := seedReducerScope(t, c, prefix)
	auditBefore := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
	replayKey, reopenKey := prefix+"-replay", prefix+"-reopen"

	code, body := postAdminLive(t, replayMux, replayRoute, map[string]any{
		"work_item_ids": []string{failed}, "reason": "coreserve consumer proof", "idempotency_key": replayKey,
	})
	if code != http.StatusOK || jsonNumber(body, "replayed_count") != 1 {
		t.Fatalf("replay = %d %s; want 200 with replayed_count 1", code, body)
	}
	if got := fieldOf(t, c, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, failed); got != "pending" {
		t.Errorf("replayed row status = %q; want pending", got)
	}
	if got := countRowsArg(t, c, `SELECT count(*) FROM fact_replay_events WHERE work_item_id = $1`, failed); got != 1 {
		t.Errorf("fact_replay_events rows for the replayed item = %d; want 1", got)
	}

	reopenBody := func(key string) map[string]any {
		return map[string]any{
			"domain": "workload_materialization", "scope_id": scope, "reason": "coreserve consumer proof", "idempotency_key": key,
		}
	}
	if code, body := postAdminLive(t, reopenMux, reopenRoute, reopenBody(replayKey)); code != http.StatusConflict {
		t.Fatalf("reopen with the replay key = %d %s; want 409 (shared ledger)", code, body)
	}
	code, body = postAdminLive(t, reopenMux, reopenRoute, reopenBody(reopenKey))
	if code != http.StatusOK || jsonNumber(body, "reopened_reducer_count") != 1 {
		t.Fatalf("reopen = %d %s; want 200 with reopened_reducer_count 1", code, body)
	}
	if got := fieldOf(t, c, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, succeeded); got != "pending" {
		t.Errorf("reopened row status = %q; want pending", got)
	}
	for _, key := range []string{replayKey, reopenKey} {
		if got := fieldOf(t, c, `SELECT status FROM admin_replay_requests WHERE idempotency_key = $1`, key); got != "completed" {
			t.Errorf("ledger %s status = %q; want completed", key, got)
		}
	}
	if got := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`) - auditBefore; got != 3 {
		t.Errorf("governance audit events grew by %d; want 3 (replay accepted, reopen key reused, reopen accepted)", got)
	}
	if got := counterSum(t, reader, requeueCounter); got != 2 {
		t.Errorf("%s = %d; want 2 (one replayed and one reopened reducer row)", requeueCounter, got)
	}
}

// operationGrants returns the exported manifest of one operation.
func operationGrants(t *testing.T, id coreserve.AdminMutationOperationID) []coreserve.AdminMutationGrant {
	t.Helper()
	for _, op := range coreserve.AdminMutationOperations() {
		if op.ID == id {
			return op.Grants
		}
	}
	t.Fatalf("no operation %q in the registry", id)
	return nil
}

// seedReducerScope plants one git scope with one active generation, one
// failed and one succeeded workload_materialization reducer row, and returns
// the scope and the two work item ids.
func seedReducerScope(t *testing.T, c *liveConsumer, prefix string) (scope, failed, succeeded string) {
	t.Helper()
	scope, generation := prefix+"-scope", prefix+"-gen"
	failed, succeeded = prefix+"-failed", prefix+"-succeeded"
	now := time.Now().UTC()
	past := now.Add(-time.Hour)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := c.admin.ExecContext(c.ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', '{}'::jsonb)`, scope, prefix+"-key", now)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'test', $3, $3, 'active', '{}'::jsonb)`, generation, scope, now)
	exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, generation)
	for _, row := range []struct{ id, status string }{{failed, "failed"}, {succeeded, "succeeded"}} {
		exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, failure_message, created_at, updated_at, payload)
VALUES ($1, $2, $3, 'reducer', 'workload_materialization', $4, 3, 'boom', $5, $5, '{}'::jsonb)`, row.id, scope, generation, row.status, past)
	}
	return scope, failed, succeeded
}

// postAdminLive posts body to route as the shared principal.
func postAdminLive(t *testing.T, mux http.Handler, route string, body map[string]any) (int, []byte) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(string(payload)))
	req = req.WithContext(coreserve.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// jsonNumber reads one numeric field of a JSON object, or -1.
func jsonNumber(body []byte, field string) int {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return -1
	}
	n, ok := payload[field].(float64)
	if !ok {
		return -1
	}
	return int(n)
}
