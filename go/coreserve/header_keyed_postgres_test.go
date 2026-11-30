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

// TestAdminHeaderKeyedConsumerLive mounts the backfill, dead-letter, skip and
// reindex routes over their own least-privilege roles, built from the
// exported surface only, and drives each with the optional Idempotency-Key
// header against its own seeded scope. Each finalizes its key on the shared
// admin_replay_requests ledger, and a same-key backfill retry answers the
// recorded row without a second insert.
//
// It needs a database already bootstrapped by core at the pinned parent
// commit and the disposable opt-in; see openLiveConsumer.
func TestAdminHeaderKeyedConsumerLive(t *testing.T) {
	c := openLiveConsumer(t)
	ctx := c.ctx
	instruments, _ := meteredInstruments(t)
	audit := c.auditAppender(t, instruments)
	muxes := map[coreserve.AdminMutationOperationID]*http.ServeMux{}
	for id, mount := range map[coreserve.AdminMutationOperationID]func(*http.ServeMux, coreserve.AdminMutationDeps) error{
		coreserve.AdminMutationBackfill:   coreserve.MountAdminBackfill,
		coreserve.AdminMutationDeadLetter: coreserve.MountAdminDeadLetter,
		coreserve.AdminMutationSkip:       coreserve.MountAdminSkip,
		coreserve.AdminMutationReindex:    coreserve.MountAdminReindex,
	} {
		mux := http.NewServeMux()
		deps := coreserve.AdminMutationDeps{DB: c.rolePool(t, operationGrants(t, id)), Audit: audit, Instruments: instruments}
		if err := mount(mux, deps); err != nil {
			t.Fatalf("mount %s: %v", id, err)
		}
		muxes[id] = mux
	}
	prefix := "coreserve-" + randomSuffix(t)
	auditGrowth := func(t *testing.T, before, want int, what string) {
		t.Helper()
		if got := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`) - before; got != want {
			t.Errorf("governance audit events grew by %d; want %d (%s)", got, want, what)
		}
	}
	ledgerCompleted := func(t *testing.T, key string) {
		t.Helper()
		if got := fieldOf(t, c, `SELECT status FROM admin_replay_requests WHERE idempotency_key = $1`, key); got != "completed" {
			t.Errorf("ledger %s status = %q; want completed", key, got)
		}
	}

	t.Run("backfill", func(t *testing.T) {
		seed := prefix + "-bf"
		scope, _, _ := seedReducerScope(t, c, seed)
		key := prefix + "-backfill"
		before := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
		// seedReducerScope names the active generation <prefix>-gen.
		body := map[string]any{"scope_id": scope, "generation_id": seed + "-gen", "operator_note": "coreserve consumer proof"}
		code, resp := postKeyedLive(t, muxes[coreserve.AdminMutationBackfill], backfillRoute, key, body)
		if code != http.StatusOK || backfillRequestID(resp) == "" || jsonBool(resp, "duplicate") {
			t.Fatalf("backfill = %d %s; want 200 with a backfill_request_id, duplicate false", code, resp)
		}
		code, again := postKeyedLive(t, muxes[coreserve.AdminMutationBackfill], backfillRoute, key, body)
		if code != http.StatusOK || !jsonBool(again, "duplicate") || backfillRequestID(again) != backfillRequestID(resp) {
			t.Fatalf("same-key backfill = %d %s; want 200 duplicate true with the recorded row", code, again)
		}
		if got := countRowsArg(t, c, `SELECT count(*) FROM fact_backfill_requests WHERE scope_id = $1`, scope); got != 1 {
			t.Errorf("fact_backfill_requests rows = %d; want 1", got)
		}
		ledgerCompleted(t, key)
		auditGrowth(t, before, 2, "accepted backfill, idempotent replay")
	})

	t.Run("dead_letter", func(t *testing.T) {
		_, failed, _ := seedReducerScope(t, c, prefix+"-dl")
		key := prefix + "-dead-letter"
		before := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
		code, resp := postKeyedLive(t, muxes[coreserve.AdminMutationDeadLetter], deadLetterRoute, key, map[string]any{
			"work_item_ids": []string{failed}, "stage": "reducer", "limit": 10, "operator_note": "coreserve consumer proof",
		})
		if code != http.StatusOK || jsonNumber(resp, "count") != 1 {
			t.Fatalf("dead-letter = %d %s; want 200 with count 1", code, resp)
		}
		requireStatus(t, c, failed, "dead_letter", "operator_dead_letter")
		ledgerCompleted(t, key)
		auditGrowth(t, before, 1, "accepted dead-letter")
	})

	t.Run("skip", func(t *testing.T) {
		scope, failed, succeeded := seedReducerScope(t, c, prefix+"-sk")
		key := prefix + "-skip"
		before := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
		code, resp := postKeyedLive(t, muxes[coreserve.AdminMutationSkip], skipRoute, key, map[string]any{
			"repository_id": scope, "operator_note": "coreserve consumer proof",
		})
		if code != http.StatusOK || jsonNumber(resp, "count") != 1 {
			t.Fatalf("skip = %d %s; want 200 with count 1", code, resp)
		}
		requireStatus(t, c, failed, "dead_letter", "operator_skipped")
		if got := fieldOf(t, c, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, succeeded); got != "succeeded" {
			t.Errorf("succeeded row status = %q; want succeeded (skip leaves it alone)", got)
		}
		ledgerCompleted(t, key)
		auditGrowth(t, before, 1, "accepted skip")
	})

	t.Run("reindex", func(t *testing.T) {
		gitScope, name := seedReindexScope(t, c, prefix+"-ri")
		repoKey, workspaceKey := prefix+"-reindex-repo", prefix+"-reindex-workspace"
		before := countRows(ctx, t, c.admin, `SELECT count(*) FROM governance_audit_events`)
		mux := muxes[coreserve.AdminMutationReindex]
		if code, resp := postKeyedLive(t, mux, reindexRoute, repoKey, map[string]any{
			"scope": "repository", "repositories": []string{name},
		}); code != http.StatusAccepted {
			t.Fatalf("repository reindex = %d %s; want 202", code, resp)
		}
		if got := countRowsArg(t, c, `SELECT count(*) FROM repository_reindex_requests WHERE scope_id = $1`, gitScope); got != 1 {
			t.Errorf("repository_reindex_requests rows = %d; want 1", got)
		}
		if code, resp := postKeyedLive(t, mux, reindexRoute, workspaceKey, map[string]any{}); code != http.StatusAccepted {
			t.Fatalf("workspace reindex = %d %s; want 202", code, resp)
		}
		ledgerCompleted(t, repoKey)
		ledgerCompleted(t, workspaceKey)
		auditGrowth(t, before, 2, "accepted repository and workspace reindex")
	})
}

// backfillRequestID reads backfill_request.backfill_request_id, or "".
func backfillRequestID(body []byte) string {
	var payload struct {
		BackfillRequest struct {
			ID string `json:"backfill_request_id"`
		} `json:"backfill_request"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	return payload.BackfillRequest.ID
}

// requireStatus fails unless work item id has the given status and
// failure_class.
func requireStatus(t *testing.T, c *liveConsumer, id, status, failureClass string) {
	t.Helper()
	if got := fieldOf(t, c, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, id); got != status {
		t.Errorf("work item %s status = %q; want %q", id, got, status)
	}
	if got := fieldOf(t, c, `SELECT failure_class FROM fact_work_items WHERE work_item_id = $1`, id); got != failureClass {
		t.Errorf("work item %s failure_class = %q; want %q", id, got, failureClass)
	}
}

// seedReindexScope plants one git default-branch repository scope the
// catalog matcher resolves by name, and returns the scope and the name.
func seedReindexScope(t *testing.T, c *liveConsumer, prefix string) (scope, name string) {
	t.Helper()
	scope, name = "git-repository-scope:"+prefix+"-repo", prefix+"-name"
	if _, err := c.admin.ExecContext(c.ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
    collector_kind, partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', jsonb_build_object('repo_id', $3::text, 'name', $4::text))`,
		scope, time.Now().UTC(), scope+"-rid", name); err != nil {
		t.Fatalf("seed reindex scope: %v", err)
	}
	return scope, name
}

// postKeyedLive posts body to route as the shared principal with the
// Idempotency-Key header set to key.
func postKeyedLive(t *testing.T, mux http.Handler, route, key string, body map[string]any) (int, []byte) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(string(payload)))
	req.Header.Set("Idempotency-Key", key)
	req = req.WithContext(coreserve.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}
