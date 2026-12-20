// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin recover-generations manifest: refinalize's manifest plus the shared ledger rows is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role, covering a fresh and a duplicate recovery, a key reused with other scopes or all_scopes, all_scopes, a replay-completed key refused on the shared ledger and the missing reason and key refusals with their exact audit reasons; every unit is necessary under force_generic_plan through the production store and recovery port in handler order; statements outside it are denied; a denied claim, refinalize, finalize or duplicate read each leave their documented state; eight concurrent posts of one key recover once; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/recovery"
)

// TestRecoverGenerationsLeastPrivilegeLive proves the #327 manifest against
// the production schema: enough to recover through the mounted route in
// every plan mode, nothing in it removable, nothing outside it usable, and
// every write trigger on the tables it writes accounted for.
func TestRecoverGenerationsLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.RecoverGenerations)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, refinalizeTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireRecoverSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("recover_generations manifest: %d rows, %d units", len(grants), len(units))
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			requireRecoverUnitNecessary(t, db, grants, unit, fmt.Sprintf("gn%02d", i))
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT idempotency_key, status FROM admin_replay_requests LIMIT 1`); err != nil {
			t.Fatalf("recover role cannot read a granted ledger column: %v", err)
		}
		denied := slices.DeleteFunc(slices.Clone(refinalizeDenied), func(stmt string) bool {
			return strings.Contains(stmt, replayLedgerTable)
		})
		requireDenied(t, db, opPool, "recover role", append(denied,
			`SELECT completed_at FROM admin_replay_requests`,
			`DELETE FROM admin_replay_requests`,
			`UPDATE admin_replay_requests SET idempotency_key = 'denied'`,
		))
	})

	misprovisioned := func(t *testing.T, p string, table string, privilege mutation.Privilege, column string) (*http.ServeMux, refinalizeSeed, map[string]string, map[string]int) {
		t.Helper()
		s := db.seedRefinalize(t, p)
		short := withoutUnit(grants, findUnit(t, grants, table, privilege, column))
		mux := opMux(t, db, mutation.MountRecoverGenerations, db.createRole(t, short), auditRole, minimalityMode, nil)
		return mux, s, db.refinalizeState(t, s), db.auditReasons(t)
	}

	t.Run("claim denied over HTTP", func(t *testing.T) {
		mux, s, before, audits := misprovisioned(t, "gc", replayLedgerTable, mutation.PrivilegeInsert, "created_at")
		requireReply(t, "recover without INSERT(created_at)", postAdmin(mux, recoverGenerationsRoute, recoverBody(s.scopes(), "gc-key")),
			http.StatusInternalServerError)
		if got := db.ledgerStatus(t, "gc-key"); len(got) != 0 {
			t.Fatalf("denied claim left ledger rows %v", got)
		}
		requireUnchanged(t, "denied claim", db, s, before)
		requireAuditDelta(t, audits, db.auditReasons(t), map[string]int{})
	})

	t.Run("refinalize denied over HTTP", func(t *testing.T) {
		mux, s, before, audits := misprovisioned(t, "gr", "graph_projection_phase_state", mutation.PrivilegeDelete, "")
		body := recoverBody(s.scopes(), "gr-key")
		reply := requireReply(t, "recover without DELETE graph_projection_phase_state", postAdmin(mux, recoverGenerationsRoute, body),
			http.StatusInternalServerError)
		if !strings.Contains(reply.raw, "recover-generations failed") {
			t.Fatalf("500 body = %s, want core's fixed recover failure", reply.raw)
		}
		requireUnchanged(t, "denied refinalize", db, s, before)
		requireStates(t, "ledger", db.ledgerStatus(t, "gr-key"), []string{"gr-key"}, admin.ReplayRequestStatusInProgress)
		requireReply(t, "retry with the stranded key", postAdmin(mux, recoverGenerationsRoute, body), http.StatusConflict)
		requireAuditDelta(t, audits, db.auditReasons(t), map[string]int{})
	})

	t.Run("finalize denied over HTTP", func(t *testing.T) {
		mux, s, _, audits := misprovisioned(t, "gf", replayLedgerTable, mutation.PrivilegeUpdate, "completed_at")
		reply := requireReply(t, "recover without UPDATE(completed_at)",
			postAdmin(mux, recoverGenerationsRoute, recoverBody(s.scopes(), "gf-key")), http.StatusInternalServerError)
		if !strings.Contains(reply.raw, "recover-generations applied but recording its idempotency outcome failed") {
			t.Fatalf("500 body = %s, want core's record-failed message", reply.raw)
		}
		requireRefinalized(t, db, s)
		requireStates(t, "ledger", db.ledgerStatus(t, "gf-key"), []string{"gf-key"}, admin.ReplayRequestStatusInProgress)
		requireAuditDelta(t, audits, db.auditReasons(t), map[string]int{})
	})

	t.Run("duplicate read denied over HTTP", func(t *testing.T) {
		mux, s, _, audits := misprovisioned(t, "gd", replayLedgerTable, mutation.PrivilegeSelect, "work_item_ids")
		body := recoverBody(s.scopes(), "gd-key")
		requireRefinalizeReply(t, "first recover", requireReply(t, "first recover",
			postAdmin(mux, recoverGenerationsRoute, body), http.StatusOK), true)
		requireReply(t, "same key without SELECT(work_item_ids)", postAdmin(mux, recoverGenerationsRoute, body),
			http.StatusInternalServerError)
		requireStates(t, "ledger", db.ledgerStatus(t, "gd-key"), []string{"gd-key"}, admin.ReplayRequestStatusCompleted)
		requireAuditDelta(t, audits, db.auditReasons(t), map[string]int{"recover_generations_accepted_partial": 1})
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		s := db.seedRefinalize(t, "gx")
		mux := opMux(t, db, mutation.MountRecoverGenerations, db.createRole(t, grants), auditRole, minimalityMode, nil)
		winner := requireOneFreshWinner(t, concurrentPosts(mux, recoverGenerationsRoute, recoverBody(s.scopes(), "gx-key"), 8))
		requireRefinalizeReply(t, "winner", winner, true)
		requireRefinalized(t, db, s)
		requireStates(t, "ledger", db.ledgerStatus(t, "gx-key"), []string{"gx-key"}, admin.ReplayRequestStatusCompleted)
	})
}

func requireRecoverSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "gs-" + strings.ReplaceAll(mode, "_", "")
	s := db.seedRefinalize(t, p)
	inst, reader := meteredInstruments(t)
	mux := opMux(t, db, mutation.MountRecoverGenerations, db.createRole(t, grants), auditRole, mode, inst)
	replayMux := opMux(t, db, mutation.MountReplay, db.createRole(t, operationGrants(t, mutation.Replay)), auditRole, mode, nil)
	before := db.auditReasons(t)
	key := func(n string) string { return p + "-" + n }
	post := func(what string, body map[string]any, want int) adminReply {
		t.Helper()
		return requireReply(t, what, postAdmin(mux, recoverGenerationsRoute, body), want)
	}

	fresh := post("fresh recovery", recoverBody(s.scopes(), key("fresh")), http.StatusOK)
	if fresh.duplicate() || fresh.body["status"] != "recovered" {
		t.Fatalf("fresh recovery: %s, want a fresh recovered answer", fresh.raw)
	}
	requireRefinalizeReply(t, "fresh recovery", fresh, true)
	requireRefinalized(t, db, s)
	dup := post("duplicate", recoverBody(s.scopes(), key("fresh")), http.StatusOK)
	if !dup.duplicate() || dup.number("enqueued") != refinalizeEnqueued {
		t.Fatalf("duplicate: %s, want the recorded outcome", dup.raw)
	}
	post("same key, other scopes", recoverBody([]string{s.active}, key("fresh")), http.StatusConflict)
	post("same key, all_scopes", map[string]any{"all_scopes": true, "reason": "least-privilege proof", "idempotency_key": key("fresh")},
		http.StatusConflict)
	clean := post("recovery with nothing skipped", recoverBody([]string{s.active}, key("clean")), http.StatusOK)
	if clean.number("enqueued") != 1 || clean.duplicate() {
		t.Fatalf("clean recovery: %s, want one fresh scope", clean.raw)
	}
	// Collected before all_scopes, whose counts depend on every scope in the
	// database: one skipped pair and one delta pair, from the fresh run.
	requireRecoveryCounters(t, reader, 1)
	all := post("all_scopes", map[string]any{"all_scopes": true, "reason": "least-privilege proof", "idempotency_key": key("all")},
		http.StatusOK)
	if all.number("enqueued") < refinalizeEnqueued || all.duplicate() {
		t.Fatalf("all_scopes: %s, want at least this seed's %d scopes", all.raw, refinalizeEnqueued)
	}
	// Replay, reopen and recover-generations share admin_replay_requests: a
	// key a replay completed is a reused key here.
	requireReply(t, "replay on the shared ledger", postAdmin(replayMux, replayRoute, map[string]any{
		"scope_id": s.noActive, "reason": "least-privilege proof", "idempotency_key": key("shared"),
	}), http.StatusOK)
	post("replay-completed key", recoverBody([]string{s.active}, key("shared")), http.StatusConflict)
	post("missing reason", map[string]any{"scope_ids": []string{s.active}, "idempotency_key": key("noreason")}, http.StatusBadRequest)
	post("missing key", map[string]any{"scope_ids": []string{s.active}, "reason": "least-privilege proof"}, http.StatusBadRequest)

	done := admin.ReplayRequestStatusCompleted
	ledger := db.ledgerStatus(t, key("fresh"), key("clean"), key("all"), key("shared"), key("noreason"))
	if want := map[string]string{key("fresh"): done, key("clean"): done, key("all"): done, key("shared"): done}; !maps.Equal(ledger, want) {
		t.Fatalf("ledger = %v, want %v (refusals never consume a key)", ledger, want)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{
		"recover_generations_accepted_partial": 2, "recover_generations_accepted": 1,
		"recover_generations_idempotent_replay": 1, "recover_generations_idempotency_key_reused": 3,
		"recover_generations_refused_missing_reason": 1, "recover_generations_refused_missing_idempotency_key": 1,
		"replay_accepted": 1,
	})
}

// requireRecoverUnitNecessary removes one unit and runs the handler's store
// and recovery calls in handler order under force_generic_plan. The first
// denied call must leave its own effect absent.
func requireRecoverUnitNecessary(t *testing.T, db *liveDatabase, grants []mutation.Grant, unit grantUnit, prefix string) {
	t.Helper()
	s := db.seedRefinalize(t, prefix)
	before := db.refinalizeState(t, s)
	pool := db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode)
	store := query.NewPostgresAdminStore(pool, nil)
	port, err := query.NewCoreAdminRecovery(pool, nil)
	if err != nil {
		t.Fatalf("NewCoreAdminRecovery: %v", err)
	}
	key := prefix + "-key"
	inProgress := func(t *testing.T) {
		requireStates(t, "ledger", db.ledgerStatus(t, key), []string{key}, admin.ReplayRequestStatusInProgress)
	}
	var claimedAt time.Time
	claimAt := time.Now().UTC().Truncate(time.Microsecond)
	requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, []storeStep{
		{name: "claim", run: func() error {
			c, err := store.ClaimReplayIdempotency(db.ctx, key, "fingerprint", claimAt, admin.DefaultInProgressExpiry)
			claimedAt = c.ClaimedAt
			return err
		}, unchanged: func(t *testing.T) {
			if got := db.ledgerStatus(t, key); len(got) != 0 {
				t.Fatalf("denied claim left ledger rows %v", got)
			}
			requireUnchanged(t, "denied claim", db, s, before)
		}},
		{name: "duplicate claim", run: func() error {
			_, err := store.ClaimReplayIdempotency(db.ctx, key, "fingerprint", claimAt, admin.DefaultInProgressExpiry)
			return err
		}, unchanged: inProgress},
		{name: "reclaim stale", run: func() error {
			c, err := store.ClaimReplayIdempotency(db.ctx, key, "fingerprint", claimAt.Add(2*admin.DefaultInProgressExpiry), admin.DefaultInProgressExpiry)
			if err == nil {
				claimedAt = c.ClaimedAt
			}
			return err
		}, unchanged: inProgress},
		{name: "refinalize", run: func() error {
			_, err := port.Refinalize(db.ctx, recovery.RefinalizeFilter{ScopeIDs: s.scopes()})
			return err
		}, unchanged: func(t *testing.T) {
			requireUnchanged(t, "denied refinalize", db, s, before)
			inProgress(t)
		}},
		{name: "complete", run: func() error {
			return store.CompleteReplayIdempotency(db.ctx, key, claimedAt, refinalizeEnqueued, s.scopes()[:4], time.Now().UTC())
		}, unchanged: inProgress},
	})
}
