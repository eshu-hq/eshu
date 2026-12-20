// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin replay manifest: the manifest is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role; every column unit is necessary under force_generic_plan through the production store; statements outside it are denied; every write trigger on the tables it writes is accounted for against pg_trigger; a missing grant answers 500 and strands the key in_progress; eight concurrent posts of one key replay each row once; the handler and store counters reach the host instruments; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const replayEventsTable = "fact_replay_events"

// TestReplayLeastPrivilegeLive proves the #331 manifest against the
// production schema: enough to replay through the mounted route in every
// plan mode, nothing in it removable, nothing outside it usable, and every
// write trigger on the tables it writes accounted for.
func TestReplayLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.Replay)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, replayTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireReplaySufficient(t, db, grants, auditRole, mode)
		})
	}

	for i, unit := range columnUnits(grants) {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			requireReplayUnitNecessary(t, db, grants, unit, fmt.Sprintf("rn%02d", i))
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT status, failure_class FROM fact_work_items LIMIT 1`); err != nil {
			t.Fatalf("replay role cannot read a granted column: %v", err)
		}
		requireDenied(t, db, opPool, "replay role", []string{
			`SELECT payload FROM fact_work_items`,
			`SELECT * FROM fact_work_items`,
			`UPDATE fact_work_items SET domain = 'denied'`,
			`UPDATE fact_work_items SET payload = '{}'::jsonb`,
			`DELETE FROM fact_work_items`,
			`INSERT INTO fact_work_items (work_item_id) VALUES ('denied')`,
			`SELECT operator_note FROM fact_replay_events`,
			`UPDATE scope_generations SET status = 'active'`,
			`SELECT source_key FROM ingestion_scopes`,
			`SELECT intent_id FROM shared_projection_intents`,
			`DELETE FROM admin_replay_requests`,
			`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
		})
		requireDenied(t, db, db.rolePool(t, auditRole, minimalityMode), "audit role", []string{
			`SELECT work_item_id FROM fact_work_items`,
		})
	})

	t.Run("missing work item grant over HTTP", func(t *testing.T) {
		s := db.seedWork(t, "rh")
		short := withoutUnit(grants, findUnit(t, grants, "fact_work_items", mutation.PrivilegeUpdate, "last_requeue_reason"))
		mux := opMux(t, db, mutation.MountReplay, db.createRole(t, short), auditRole, minimalityMode, nil)
		body := map[string]any{"scope_id": s.scope, "reason": "least-privilege proof", "idempotency_key": "rh-key"}
		requireReply(t, "replay without UPDATE(last_requeue_reason)", postAdmin(mux, replayRoute, body), http.StatusInternalServerError)
		requireReplayTerminal(t, db, s)
		requireStates(t, "ledger", db.ledgerStatus(t, "rh-key"), []string{"rh-key"}, admin.ReplayRequestStatusInProgress)
		requireReply(t, "retry with the stranded key", postAdmin(mux, replayRoute, body), http.StatusConflict)
	})

	t.Run("missing event grant over HTTP", func(t *testing.T) {
		s := db.seedWork(t, "re")
		short := withoutUnit(grants, findUnit(t, grants, replayEventsTable, mutation.PrivilegeInsert, "operator_note"))
		mux := opMux(t, db, mutation.MountReplay, db.createRole(t, short), auditRole, minimalityMode, nil)
		body := map[string]any{"scope_id": s.scope, "reason": "least-privilege proof", "idempotency_key": "re-key"}
		requireReply(t, "replay without INSERT fact_replay_events(operator_note)", postAdmin(mux, replayRoute, body), http.StatusInternalServerError)
		// The requeue UPDATE commits before the event insert: rows are
		// pending with no event, and the key stays in_progress.
		requireStates(t, "requeued row", db.workStatus(t, s.replayable()), s.replayable(), "pending")
		if events := db.replayEvents(t, s.scope); len(events) != 0 {
			t.Fatalf("replay events = %v, want none", events)
		}
		requireStates(t, "ledger", db.ledgerStatus(t, "re-key"), []string{"re-key"}, admin.ReplayRequestStatusInProgress)
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		s := db.seedWork(t, "rc")
		mux := opMux(t, db, mutation.MountReplay, db.createRole(t, grants), auditRole, minimalityMode, nil)
		body := map[string]any{"scope_id": s.scope, "reason": "least-privilege proof", "idempotency_key": "rc-key"}
		winner := requireOneFreshWinner(t, concurrentPosts(mux, replayRoute, body, 8))
		if n := winner.number("replayed_count"); n != len(s.replayable()) {
			t.Fatalf("winner replayed %d rows, want %d", n, len(s.replayable()))
		}
		requireOneEventEach(t, db, s.scope, s.replayable())
		requireStates(t, "ledger", db.ledgerStatus(t, "rc-key"), []string{"rc-key"}, admin.ReplayRequestStatusCompleted)
	})
}

func requireReplaySufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "rs-" + strings.ReplaceAll(mode, "_", "")
	s := db.seedWork(t, p)
	inst, reader := meteredInstruments(t)
	mux := opMux(t, db, mutation.MountReplay, db.createRole(t, grants), auditRole, mode, inst)
	before := db.auditReasons(t)
	key := func(n string) string { return p + "-" + n }
	scopeBody := map[string]any{"scope_id": s.scope, "reason": "least-privilege proof", "idempotency_key": key("scope")}

	first := requireReply(t, "scope replay", postAdmin(mux, replayRoute, scopeBody), http.StatusOK)
	if first.duplicate() || first.number("replayed_count") != len(s.replayable()) {
		t.Fatalf("scope replay: %s, want a fresh replay of %d rows", first.raw, len(s.replayable()))
	}
	dup := requireReply(t, "duplicate", postAdmin(mux, replayRoute, scopeBody), http.StatusOK)
	if !dup.duplicate() || dup.number("replayed_count") != len(s.replayable()) {
		t.Fatalf("duplicate: %s, want the recorded outcome", dup.raw)
	}
	reused := maps.Clone(scopeBody)
	reused["stage"] = "reducer"
	requireReply(t, "same key, other selectors", postAdmin(mux, replayRoute, reused), http.StatusConflict)
	requireReply(t, "superseded explicit id", postAdmin(mux, replayRoute, map[string]any{
		"work_item_ids": []string{s.projStale}, "reason": "least-privilege proof", "idempotency_key": key("stale"),
	}), http.StatusUnprocessableEntity)
	requireReply(t, "unsafe explicit id", postAdmin(mux, replayRoute, map[string]any{
		"work_item_ids": []string{s.unsafe}, "reason": "least-privilege proof", "idempotency_key": key("unsafe"),
	}), http.StatusUnprocessableEntity)
	forced := requireReply(t, "forced explicit id", postAdmin(mux, replayRoute, map[string]any{
		"work_item_ids": []string{s.unsafe}, "scope_id": s.scope, "stage": "reducer", "failure_class": s.unsafeClass,
		"force": true, "reason": "least-privilege proof", "idempotency_key": key("forced"),
	}), http.StatusOK)
	if forced.number("replayed_count") != 1 {
		t.Fatalf("forced replay: %s, want 1 row", forced.raw)
	}

	// Migration 529 dropped the retired 096 provenance update trigger, so
	// replayed provenance rows stay provenance_edge_identity_upgrade_required=false.
	want := map[string]string{
		s.projDead: "pending/false/-", s.redFailed: "pending/false/admin_replay",
		s.redImage: "pending/false/admin_replay", s.redPackage: "pending/false/admin_replay",
		s.unsafe: "pending/false/admin_replay", s.projStale: "dead_letter/false/-",
		s.succWorkload: "succeeded/false/-", s.succSubmodule: "succeeded/false/-", s.claimed: "claimed/false/-",
	}
	if got := db.workStates(t, slices.Collect(maps.Keys(want))); !maps.Equal(got, want) {
		t.Fatalf("work states = %v, want %v", got, want)
	}
	requireOneEventEach(t, db, s.scope, append(s.replayable(), s.unsafe))
	ledger := db.ledgerStatus(t, key("scope"), key("forced"), key("stale"), key("unsafe"))
	wantLedger := map[string]string{key("scope"): admin.ReplayRequestStatusCompleted, key("forced"): admin.ReplayRequestStatusCompleted}
	if !maps.Equal(ledger, wantLedger) {
		t.Fatalf("ledger = %v, want %v (refusals never consume a key)", ledger, wantLedger)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{
		"replay_accepted": 2, "replay_idempotent_replay": 1, "replay_idempotency_key_reused": 1,
		"replay_refused_superseded_generation": 1, "replay_refused_unsafe_work_items": 1,
	})
	if got := counterTotal(t, reader, "eshu_dp_superseded_generation_fence_total",
		telemetry.MetricDimensionFailureClass, failure.ReplayGenerationSupersededClass); got != 1 {
		t.Fatalf("superseded fence counter = %d, want 1 (handler instruments)", got)
	}
	if got := counterTotal(t, reader, "eshu_dp_reducer_requeue_total",
		telemetry.MetricDimensionReason, string(telemetry.RequeueReasonAdminReplay)); got != int64(len(s.replayableReducers())+1) {
		t.Fatalf("reducer requeue counter = %d, want %d (store instruments)", got, len(s.replayableReducers())+1)
	}
}

// requireReplayUnitNecessary removes one unit and runs the replay's store
// calls in handler order under force_generic_plan. The first denied call
// must leave its own effect absent.
func requireReplayUnitNecessary(t *testing.T, db *liveDatabase, grants []mutation.Grant, unit grantUnit, prefix string) {
	t.Helper()
	s := db.seedWork(t, prefix)
	store := query.NewPostgresAdminStore(db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode), nil)
	key := prefix + "-key"
	inProgress := func(t *testing.T) {
		requireStates(t, "ledger", db.ledgerStatus(t, key), []string{key}, admin.ReplayRequestStatusInProgress)
	}
	var claimedAt time.Time
	claimAt := time.Now().UTC().Truncate(time.Microsecond)
	requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, []storeStep{
		{name: "superseded read", run: func() error {
			_, err := store.SupersededReplayTargets(db.ctx, admin.UnsafeReplayTargetFilter{WorkItemIDs: []string{s.projStale}})
			return err
		}},
		{name: "unsafe read", run: func() error {
			_, err := store.UnsafeReplayTargets(db.ctx, admin.UnsafeReplayTargetFilter{
				WorkItemIDs: []string{s.unsafe}, UnsafeFailureClasses: recovery.UnsafeReplayFailureClasses(),
			})
			return err
		}},
		{name: "claim", run: func() error {
			c, err := store.ClaimReplayIdempotency(db.ctx, key, "fingerprint", claimAt, admin.DefaultInProgressExpiry)
			claimedAt = c.ClaimedAt
			return err
		}, unchanged: func(t *testing.T) {
			if got := db.ledgerStatus(t, key); len(got) != 0 {
				t.Fatalf("denied claim left ledger rows %v", got)
			}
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
		{name: "replay", run: func() error {
			_, err := store.ReplayFailedWorkItems(db.ctx, admin.ReplayWorkItemFilter{
				ScopeID: s.scope, OperatorNote: "least-privilege proof", Limit: 100,
				ExcludeFailureClasses: recovery.UnsafeReplayFailureClasses(),
			})
			return err
		}, unchanged: func(t *testing.T) {
			if events := db.replayEvents(t, s.scope); len(events) != 0 {
				t.Fatalf("denied replay wrote events %v", events)
			}
			if grants[unit.row].Table == replayEventsTable {
				// The requeue commits before the event insert.
				requireStates(t, "requeued row", db.workStatus(t, s.replayable()), s.replayable(), "pending")
				return
			}
			requireReplayTerminal(t, db, s)
		}},
		{name: "complete", run: func() error {
			return store.CompleteReplayIdempotency(db.ctx, key, claimedAt, 1, []string{s.projDead}, time.Now().UTC())
		}, unchanged: inProgress},
	})
}

// requireReplayTerminal fails unless every replayable row kept its seeded
// terminal status.
func requireReplayTerminal(t *testing.T, db *liveDatabase, s workSeed) {
	t.Helper()
	want := map[string]string{s.projDead: "dead_letter", s.redFailed: "failed", s.redImage: "dead_letter", s.redPackage: "dead_letter"}
	if got := db.workStatus(t, s.replayable()); !maps.Equal(got, want) {
		t.Fatalf("replayable rows = %v, want them untouched %v", got, want)
	}
	if events := db.replayEvents(t, s.scope); len(events) != 0 {
		t.Fatalf("replay events = %v, want none", events)
	}
}

// requireOneEventEach fails unless the scope has exactly one replay event
// for each id and none for any other row.
func requireOneEventEach(t *testing.T, db *liveDatabase, scope string, ids []string) {
	t.Helper()
	want := map[string]int{}
	for _, id := range ids {
		want[id] = 1
	}
	if got := db.replayEvents(t, scope); !maps.Equal(got, want) {
		t.Fatalf("replay events = %v, want one each for %v", got, ids)
	}
}

// requireDenied fails unless every statement fails with SQLSTATE 42501.
func requireDenied(t *testing.T, db *liveDatabase, pool *sql.DB, who string, stmts []string) {
	t.Helper()
	for _, stmt := range stmts {
		_, err := pool.ExecContext(db.ctx, stmt)
		if got := sqlState(err); got != sqlStateDenied {
			t.Fatalf("%s %q: SQLSTATE %q (err %v), want %s", who, stmt, got, err, sqlStateDenied)
		}
	}
}

// requireAuditDelta fails unless the audit rows grew by exactly want per
// reason code, and by nothing else.
func requireAuditDelta(t *testing.T, before, after, want map[string]int) {
	t.Helper()
	got := map[string]int{}
	for reason, n := range after {
		if d := n - before[reason]; d != 0 {
			got[reason] = d
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("audit rows grew by %v, want %v", got, want)
	}
}
