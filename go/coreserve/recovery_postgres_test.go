// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const skippedScopesCounter = "eshu_dp_recovery_scopes_skipped_total"

// TestAdminRefinalizeRecoverConsumerLive mounts the refinalize,
// recover-generations and replay routes over their own least-privilege
// roles, built from the exported surface only, and drives each against its
// own seeded scope. Refinalize deletes the succeeded reducer row through the
// table-level DELETE grant, keeps the failed one, enqueues one projector row,
// and appends no audit event. Recover-generations runs the same rebuild under
// a body key on the shared admin_replay_requests ledger: a repeat answers
// the recorded outcome, and a key replay already completed answers 409.
//
// It needs a database already bootstrapped by core at the pinned parent
// commit and the disposable opt-in; see openLiveConsumer.
func TestAdminRefinalizeRecoverConsumerLive(t *testing.T) {
	c := openLiveConsumer(t)
	ctx := c.ctx
	instruments, reader := meteredInstruments(t)
	audit := c.auditAppender(t, instruments)
	refinalizeMux, recoverMux, replayMux := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	for _, m := range []struct {
		mux   *http.ServeMux
		id    coreserve.AdminMutationOperationID
		mount func(*http.ServeMux, coreserve.AdminMutationDeps) error
	}{
		{refinalizeMux, coreserve.AdminMutationRefinalize, coreserve.MountAdminRefinalize},
		{recoverMux, coreserve.AdminMutationRecoverGenerations, coreserve.MountAdminRecoverGenerations},
		{replayMux, coreserve.AdminMutationReplay, coreserve.MountAdminReplay},
	} {
		deps := coreserve.AdminMutationDeps{DB: c.rolePool(t, operationGrants(t, m.id)), Audit: audit, Instruments: instruments}
		if err := m.mount(m.mux, deps); err != nil {
			t.Fatalf("mount %s: %v", m.id, err)
		}
	}
	prefix := "coreserve-" + randomSuffix(t)
	unknown := prefix + "-unknown-scope"

	t.Run("refinalize", func(t *testing.T) {
		scope, failed, succeeded := seedReducerScope(t, c, prefix+"-ref")
		auditBefore := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
		code, body := postAdminLive(t, refinalizeMux, refinalizeRoute, map[string]any{"scope_ids": []string{scope, unknown}})
		if code != http.StatusOK || jsonNumber(body, "enqueued") != 1 || jsonNumber(body, "reducer_work_deleted") != 1 {
			t.Fatalf("refinalize = %d %s; want 200 with enqueued 1 and reducer_work_deleted 1", code, body)
		}
		if got := countRowsArg(t, c, `SELECT count(*) FROM fact_work_items WHERE work_item_id = $1`, succeeded); got != 0 {
			t.Errorf("succeeded reducer rows after refinalize = %d; want 0 (deleted)", got)
		}
		if got := fieldOf(t, c, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, failed); got != "failed" {
			t.Errorf("failed reducer row status = %q; want failed (untouched)", got)
		}
		if got := countRowsArg(t, c, `SELECT count(*) FROM fact_work_items WHERE scope_id = $1 AND stage = 'projector' AND status = 'pending'`, scope); got != 1 {
			t.Errorf("pending projector rows = %d; want 1", got)
		}
		if got := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`) - auditBefore; got != 0 {
			t.Errorf("governance audit events grew by %d; want 0 (refinalize does not audit)", got)
		}
		if got := counterSum(t, reader, skippedScopesCounter); got != 1 {
			t.Errorf("%s = %d; want 1 (the unknown scope)", skippedScopesCounter, got)
		}
	})

	t.Run("recover_generations", func(t *testing.T) {
		scope, _, succeeded := seedReducerScope(t, c, prefix+"-rec")
		_, replayable, _ := seedReducerScope(t, c, prefix+"-rpl")
		key, replayKey := prefix+"-recover", prefix+"-replay"
		auditBefore := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
		recoverBody := func(k string) map[string]any {
			return map[string]any{"scope_ids": []string{scope, unknown}, "reason": "coreserve consumer proof", "idempotency_key": k}
		}

		code, body := postAdminLive(t, recoverMux, recoverGenerationsRoute, recoverBody(key))
		if code != http.StatusOK || jsonString(body, "status") != "recovered" || jsonBool(body, "duplicate") || jsonNumber(body, "enqueued") != 1 {
			t.Fatalf("recover = %d %s; want 200 recovered, duplicate false, enqueued 1", code, body)
		}
		if got := countRowsArg(t, c, `SELECT count(*) FROM fact_work_items WHERE work_item_id = $1`, succeeded); got != 0 {
			t.Errorf("succeeded reducer rows after recover = %d; want 0 (deleted)", got)
		}
		code, body = postAdminLive(t, recoverMux, recoverGenerationsRoute, recoverBody(key))
		if code != http.StatusOK || !jsonBool(body, "duplicate") {
			t.Fatalf("repeat recover = %d %s; want 200 duplicate true", code, body)
		}
		if got := fieldOf(t, c, `SELECT status FROM admin_replay_requests WHERE idempotency_key = $1`, key); got != "completed" {
			t.Errorf("ledger %s status = %q; want completed", key, got)
		}

		code, body = postAdminLive(t, replayMux, replayRoute, map[string]any{
			"work_item_ids": []string{replayable}, "reason": "coreserve consumer proof", "idempotency_key": replayKey,
		})
		if code != http.StatusOK || jsonNumber(body, "replayed_count") != 1 {
			t.Fatalf("replay = %d %s; want 200 with replayed_count 1", code, body)
		}
		if code, body := postAdminLive(t, recoverMux, recoverGenerationsRoute, recoverBody(replayKey)); code != http.StatusConflict {
			t.Fatalf("recover with the replay key = %d %s; want 409 (shared ledger)", code, body)
		}
		if got := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`) - auditBefore; got != 4 {
			t.Errorf("governance audit events grew by %d; want 4 (recover, duplicate, replay, refused key)", got)
		}
		if got := counterSum(t, reader, skippedScopesCounter); got != 2 {
			t.Errorf("%s = %d; want 2 (one unknown scope per rebuild; the duplicate does not rebuild)", skippedScopesCounter, got)
		}
	})
}

// jsonString reads one string field of a JSON object, or "".
func jsonString(body []byte, field string) string {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	s, _ := payload[field].(string)
	return s
}

// jsonBool reads one boolean field of a JSON object, or false.
func jsonBool(body []byte, field string) bool {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return false
	}
	b, _ := payload[field].(bool)
	return b
}
