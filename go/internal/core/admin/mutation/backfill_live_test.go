// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin backfill manifest: the manifest is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role, keyless and keyed; every column unit is necessary under force_generic_plan through the production store; statements outside it are denied; no write trigger on the tables it writes; ledger rows serve only the keyed path; an unknown scope_id or generation_id answers 404 keyless and keyed without stranding a key; a missing operation grant rolls back the claim cleanly (500, no ledger row), while a missing finalize grant answers 500 and strands the key in_progress; eight concurrent posts of one key apply it once; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
)

type keyedBackfillStore interface {
	RequestBackfillKeyed(
		ctx context.Context,
		key, fingerprint string,
		now time.Time,
		input admin.BackfillInput,
	) (admin.ReplayIdempotencyClaim, *admin.BackfillRequest, error)
}

// TestBackfillLeastPrivilegeLive proves the #318 manifest against the
// production schema: enough to record backfill requests through the mounted
// route in every plan mode, keyless and keyed, nothing in it removable,
// nothing outside it usable, and no write trigger on the tables it writes.
func TestBackfillLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.Backfill)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, noTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireBackfillSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("backfill manifest: %d rows, %d units", len(grants), len(units))
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			prefix := fmt.Sprintf("bn%02d", i)
			s := db.plantScope(t, prefix+"-scope", prefix+"-key", true)
			store := query.NewPostgresAdminStore(db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode), nil)
			atomicStore, ok := store.(keyedBackfillStore)
			if !ok {
				t.Fatalf("NewPostgresAdminStore does not implement RequestBackfillKeyed")
			}
			key := prefix + "-key"
			input := admin.BackfillInput{ScopeID: s.scope, GenerationID: s.gen, OperatorNote: proofNote}
			claimAt := time.Now().UTC().Truncate(time.Microsecond)
			var claimedAt time.Time
			steps := []storeStep{
				{name: "backfill keyed", run: func() error {
					c, _, err := atomicStore.RequestBackfillKeyed(db.ctx, key, "fingerprint", claimAt, input)
					if err == nil {
						claimedAt = c.ClaimedAt
					}
					return err
				}, unchanged: func(t *testing.T) {
					requireBackfillRows(t, db, s.scope, 0)
					if got := db.ledgerStatus(t, key); len(got) != 0 {
						t.Fatalf("denied keyed backfill left ledger rows %v", got)
					}
				}},
				{name: "duplicate keyed backfill", run: func() error {
					// Pass a timestamp well past DefaultInProgressExpiry:
					// RequestBackfillKeyed never reclaims stale in_progress
					// rows and must only run the duplicate-key SELECT.
					c, _, err := atomicStore.RequestBackfillKeyed(db.ctx, key, "fingerprint", claimAt.Add(2*admin.DefaultInProgressExpiry), input)
					if err == nil && c.Claimed {
						t.Fatalf("duplicate keyed backfill unexpectedly reclaimed %s", key)
					}
					return err
				}, unchanged: func(t *testing.T) {
					requireBackfillRows(t, db, s.scope, 1)
					requireKeyInProgress(t, db, key)
				}},
				{name: "complete", run: func() error {
					return store.CompleteReplayIdempotency(db.ctx, key, claimedAt, 1, []string{"outcome"}, time.Now().UTC())
				}, unchanged: func(t *testing.T) {
					requireKeyInProgress(t, db, key)
				}},
			}
			requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, steps)
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `INSERT INTO fact_backfill_requests (backfill_request_id, created_at) VALUES ('granted', now())`); err != nil {
			t.Fatalf("backfill role cannot insert its granted columns: %v", err)
		}
		requireDenied(t, db, opPool, "backfill role", []string{
			`SELECT backfill_request_id FROM fact_backfill_requests`,
			`UPDATE fact_backfill_requests SET operator_note = 'denied'`,
			`DELETE FROM fact_backfill_requests`,
			`SELECT scope_id FROM ingestion_scopes`,
			`SELECT generation_id FROM scope_generations`,
			`SELECT work_item_id FROM fact_work_items`,
			`UPDATE fact_work_items SET status = 'pending'`,
			`SELECT completed_at FROM admin_replay_requests`,
			`UPDATE admin_replay_requests SET created_at = now()`,
			`UPDATE admin_replay_requests SET reason_code = ''`,
			`DELETE FROM admin_replay_requests`,
			`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
		})
	})

	t.Run("ledger rows serve only the keyed path", func(t *testing.T) {
		s := db.plantScope(t, "bl-scope", "bl-key", true)
		requireLedgerOnlyForKeyed(t, db, mutation.MountBackfill, grants, backfillCase(s), auditRole, "bl-key")
		requireBackfillRows(t, db, s.scope, 1)
	})

	t.Run("missing backfill grant over HTTP", func(t *testing.T) {
		s := db.plantScope(t, "bh-scope", "bh-key", true)
		short := withoutUnit(grants, findUnit(t, grants, "fact_backfill_requests", mutation.PrivilegeInsert, "operator_note"))
		mux := opMux(t, db, mutation.MountBackfill, db.createRole(t, short), auditRole, minimalityMode, nil)
		before := db.auditReasons(t)
		requireReply(t, "keyed post with missing backfill grant", postKeyed(mux, backfillRoute, "bh-key", backfillCase(s).body), http.StatusInternalServerError)
		if got := db.ledgerStatus(t, "bh-key"); len(got) != 0 {
			t.Fatalf("rolled-back keyed backfill left ledger rows %v, want empty", got)
		}
		requireAuditDelta(t, before, db.auditReasons(t), map[string]int{})
		requireBackfillRows(t, db, s.scope, 0)
	})

	t.Run("unknown scope_id and generation_id", func(t *testing.T) {
		valid := db.plantScope(t, "bu-valid", "bu-valid-key", true)
		mux := opMux(t, db, mutation.MountBackfill, db.createRole(t, grants), auditRole, minimalityMode, nil)
		unknownScopeBody := map[string]any{"scope_id": "unknown-scope-does-not-exist", "operator_note": proofNote}
		unknownGenBody := map[string]any{"generation_id": "unknown-gen-does-not-exist", "operator_note": proofNote}

		before := db.auditReasons(t)
		requireReply(t, "keyless unknown scope", postAdmin(mux, backfillRoute, unknownScopeBody), http.StatusNotFound)
		requireReply(t, "keyed unknown scope", postKeyed(mux, backfillRoute, "bu-key-scope", unknownScopeBody), http.StatusNotFound)
		requireReply(t, "keyed unknown generation", postKeyed(mux, backfillRoute, "bu-key-gen", unknownGenBody), http.StatusNotFound)
		requireAuditDelta(t, before, db.auditReasons(t), map[string]int{
			"backfill_refused_unknown_scope":      2,
			"backfill_refused_unknown_generation": 1,
		})
		if got := db.ledgerStatus(t, "bu-key-scope", "bu-key-gen"); len(got) != 0 {
			t.Fatalf("unknown backfill target stranded ledger rows %v, want empty", got)
		}

		// Same key may now backfill a valid scope cleanly without 409 in_progress.
		fresh := requireReply(t, "retry same key on valid scope", postKeyed(mux, backfillRoute, "bu-key-scope", backfillCase(valid).body), http.StatusOK)
		if fresh.duplicate() || fresh.body["idempotency_key"] != "bu-key-scope" {
			t.Fatalf("valid retry after 404 = %s, want fresh keyed 200", fresh.raw)
		}
		requireBackfillRows(t, db, valid.scope, 1)
		requireStates(t, "ledger", db.ledgerStatus(t, "bu-key-scope"), []string{"bu-key-scope"}, admin.ReplayRequestStatusCompleted)
	})

	t.Run("missing finalize grant over HTTP", func(t *testing.T) {
		s := db.plantScope(t, "bf-scope", "bf-key", true)
		short := withoutUnit(grants, findUnit(t, grants, replayLedgerTable, mutation.PrivilegeUpdate, "completed_at"))
		mux := opMux(t, db, mutation.MountBackfill, db.createRole(t, short), auditRole, minimalityMode, nil)
		requireStrandedKey(t, db, mux, backfillRoute, "bf-key", backfillCase(s).body)
		// The insert committed before the finalize failed.
		requireBackfillRows(t, db, s.scope, 1)
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		s := db.plantScope(t, "bc-scope", "bc-key", true)
		mux := opMux(t, db, mutation.MountBackfill, db.createRole(t, grants), auditRole, minimalityMode, nil)
		requireOneFreshWinner(t, concurrentKeyedPosts(mux, backfillRoute, "bc-key", backfillCase(s).body, 8))
		requireBackfillRows(t, db, s.scope, 1)
		requireStates(t, "ledger", db.ledgerStatus(t, "bc-key"), []string{"bc-key"}, admin.ReplayRequestStatusCompleted)
	})
}

// backfillCase is the keyed backfill of s; other changes only the note.
func backfillCase(s scopeSeed) headerKeyCase {
	body := map[string]any{"scope_id": s.scope, "generation_id": s.gen, "operator_note": proofNote}
	other := maps.Clone(body)
	other["operator_note"] = "another note"
	return headerKeyCase{reason: "backfill", route: backfillRoute, success: http.StatusOK, accepted: "backfill_accepted", body: body, other: other}
}

func requireBackfillSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "bs-" + strings.ReplaceAll(mode, "_", "")
	s := db.plantScope(t, p+"-scope", p+"-source", true)
	mux := opMux(t, db, mutation.MountBackfill, db.createRole(t, grants), auditRole, mode, nil)
	c := backfillCase(s)
	before := db.auditReasons(t)

	// Without a key, a re-run records a second request, by decision.
	ids := map[string]bool{}
	for range 2 {
		r := requireReply(t, "keyless backfill", postAdmin(mux, backfillRoute, c.body), http.StatusOK)
		if _, keyed := r.body["idempotency_key"]; keyed {
			t.Fatalf("keyless backfill: %s, want no key fields", r.raw)
		}
		ids[backfillRequestID(r)] = true
	}
	if len(ids) != 2 {
		t.Fatalf("two keyless backfills recorded request ids %v, want two distinct", ids)
	}
	requireBackfillRows(t, db, s.scope, 2)
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"backfill_accepted": 2})

	fresh, dup := requireHeaderKeyContract(t, db, mux, c, p+"-key")
	if id := backfillRequestID(fresh); id == "" || backfillRequestID(dup) != id {
		t.Fatalf("duplicate answered request %q, want the first keyed request %q", backfillRequestID(dup), id)
	}
	// One keyed pair records one row; the refused requests record none.
	requireBackfillRows(t, db, s.scope, 3)
}

func backfillRequestID(r adminReply) string {
	request, _ := r.body["backfill_request"].(map[string]any)
	id, _ := request["backfill_request_id"].(string)
	return id
}

// requireBackfillRows fails unless the scope has exactly want backfill
// request rows.
func requireBackfillRows(t *testing.T, db *liveDatabase, scopeID string, want int) {
	t.Helper()
	var got int
	if err := db.admin.QueryRowContext(db.ctx, `SELECT count(*) FROM fact_backfill_requests WHERE scope_id = $1`, scopeID).Scan(&got); err != nil {
		t.Fatalf("count backfill requests: %v", err)
	}
	if got != want {
		t.Fatalf("backfill requests for %s = %d, want %d", scopeID, got, want)
	}
}
