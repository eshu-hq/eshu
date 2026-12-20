// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin reopen manifest: the manifest is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role, including a replay-completed key refused on the shared ledger; every column unit is necessary under force_generic_plan through the production store; statements outside it are denied, including moving active_generation_id; every write trigger on the tables it writes is accounted for against pg_trigger; a missing grant answers 500 and strands the key in_progress; eight concurrent posts of one key reopen each row once; the store counter reaches the host instruments; disposable bootstrapped database per test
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
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestReopenLeastPrivilegeLive proves the #330 manifest against the
// production schema: enough to reopen through the mounted route in every
// plan mode, nothing in it removable, nothing outside it usable, and every
// write trigger on the tables it writes accounted for.
func TestReopenLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.Reopen)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, reopenTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireReopenSufficient(t, db, grants, auditRole, mode)
		})
	}

	for i, unit := range columnUnits(grants) {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			requireReopenUnitNecessary(t, db, grants, unit, fmt.Sprintf("on%02d", i))
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT scope_id, source_key FROM ingestion_scopes LIMIT 1`); err != nil {
			t.Fatalf("reopen role cannot read a granted column: %v", err)
		}
		requireDenied(t, db, opPool, "reopen role", []string{
			`UPDATE ingestion_scopes SET active_generation_id = NULL`,
			`SELECT payload FROM ingestion_scopes`,
			`DELETE FROM ingestion_scopes`,
			`SELECT payload FROM fact_work_items`,
			`SELECT failure_message FROM fact_work_items`,
			`UPDATE fact_work_items SET domain = 'denied'`,
			`SELECT payload FROM shared_projection_intents`,
			`UPDATE shared_projection_intents SET payload = '{}'::jsonb`,
			`DELETE FROM shared_projection_intents`,
			`UPDATE scope_generations SET status = 'active'`,
			`INSERT INTO fact_replay_events (replay_event_id) VALUES ('denied')`,
			`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
		})
		requireDenied(t, db, db.rolePool(t, auditRole, minimalityMode), "audit role", []string{
			`SELECT scope_id FROM ingestion_scopes`,
		})
	})

	t.Run("missing intent grant over HTTP", func(t *testing.T) {
		s := db.seedWork(t, "oh")
		short := withoutUnit(grants, findUnit(t, grants, "shared_projection_intents", mutation.PrivilegeUpdate, "reopened_at"))
		mux := opMux(t, db, mutation.MountReopen, db.createRole(t, short), auditRole, minimalityMode, nil)
		body := reopenBody(admin.ReopenDomainRepoDependency, s.scope, "oh-key")
		requireReply(t, "reopen without UPDATE(reopened_at)", postAdmin(mux, reopenRoute, body), http.StatusInternalServerError)
		requireStates(t, "intent", db.intentStates(t, s.intents), s.intents, "completed")
		requireStates(t, "ledger", db.ledgerStatus(t, "oh-key"), []string{"oh-key"}, admin.ReplayRequestStatusInProgress)
		requireReply(t, "retry with the stranded key", postAdmin(mux, reopenRoute, body), http.StatusConflict)
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		s := db.seedWork(t, "oc")
		mux := opMux(t, db, mutation.MountReopen, db.createRole(t, grants), auditRole, minimalityMode, nil)
		body := reopenBody(admin.ReopenDomainWorkloadMaterialization, s.scope, "oc-key")
		winner := requireOneFreshWinner(t, concurrentPosts(mux, reopenRoute, body, 8))
		if ids := winner.body["reopened_reducer_ids"]; fmt.Sprint(ids) != fmt.Sprint([]any{s.succWorkload}) {
			t.Fatalf("winner reopened %v, want [%s]", ids, s.succWorkload)
		}
		requireStates(t, "reopened row", db.workStatus(t, []string{s.succWorkload}), []string{s.succWorkload}, "pending")
		requireStates(t, "ledger", db.ledgerStatus(t, "oc-key"), []string{"oc-key"}, admin.ReplayRequestStatusCompleted)
	})
}

func reopenBody(domain, scope, key string) map[string]any {
	return map[string]any{"domain": domain, "scope_id": scope, "reason": "least-privilege proof", "idempotency_key": key}
}

func requireReopenSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "os-" + strings.ReplaceAll(mode, "_", "")
	s := db.seedWork(t, p)
	inst, reader := meteredInstruments(t)
	mux := opMux(t, db, mutation.MountReopen, db.createRole(t, grants), auditRole, mode, inst)
	replayMux := opMux(t, db, mutation.MountReplay, db.createRole(t, operationGrants(t, mutation.Replay)), auditRole, mode, nil)
	before := db.auditReasons(t)
	key := func(n string) string { return p + "-" + n }

	byKey := reopenBody(admin.ReopenDomainWorkloadMaterialization, s.sourceKey, key("workload"))
	first := requireReply(t, "workload by source key", postAdmin(mux, reopenRoute, byKey), http.StatusOK)
	if first.duplicate() || first.number("reopened_reducer_count") != 1 {
		t.Fatalf("workload reopen: %s, want one fresh reducer row", first.raw)
	}
	dup := requireReply(t, "duplicate", postAdmin(mux, reopenRoute, byKey), http.StatusOK)
	if !dup.duplicate() || dup.number("reopened_total_count") != 1 {
		t.Fatalf("duplicate: %s, want the recorded outcome", dup.raw)
	}
	sub := requireReply(t, "submodule_pin", postAdmin(mux, reopenRoute,
		reopenBody(admin.ReopenDomainSubmodulePin, s.scope, key("submodule"))), http.StatusOK)
	if sub.number("reopened_reducer_count") != 1 {
		t.Fatalf("submodule_pin reopen: %s, want one reducer row", sub.raw)
	}
	intents := requireReply(t, "repo_dependency", postAdmin(mux, reopenRoute,
		reopenBody(admin.ReopenDomainRepoDependency, s.scope, key("intents"))), http.StatusOK)
	if intents.number("reopened_intent_count") != len(s.intents) {
		t.Fatalf("repo_dependency reopen: %s, want %d intents", intents.raw, len(s.intents))
	}
	requireReply(t, "unknown scope", postAdmin(mux, reopenRoute,
		reopenBody(admin.ReopenDomainRepoDependency, s.scope+"-missing", key("missing"))), http.StatusNotFound)
	requireReply(t, "unknown domain", postAdmin(mux, reopenRoute,
		reopenBody("not_reopenable", s.scope, key("domain"))), http.StatusUnprocessableEntity)
	// The two operations share admin_replay_requests: a key a replay
	// completed is a reused key to reopen.
	requireReply(t, "replay on the shared ledger", postAdmin(replayMux, replayRoute, map[string]any{
		"scope_id": s.scope, "reason": "least-privilege proof", "idempotency_key": key("shared"),
	}), http.StatusOK)
	requireReply(t, "reopen with a replay-completed key", postAdmin(mux, reopenRoute,
		reopenBody(admin.ReopenDomainWorkloadMaterialization, s.scope, key("shared"))), http.StatusConflict)

	want := map[string]string{
		s.succWorkload: "pending/false/admin_reopen", s.succSubmodule: "pending/false/admin_reopen", s.claimed: "claimed/false/-",
	}
	if got := db.workStates(t, slices.Collect(maps.Keys(want))); !maps.Equal(got, want) {
		t.Fatalf("work states = %v, want %v", got, want)
	}
	requireStates(t, "intent", db.intentStates(t, s.intents), s.intents, "open")
	ledger := db.ledgerStatus(t, key("workload"), key("submodule"), key("intents"), key("missing"), key("domain"))
	done := admin.ReplayRequestStatusCompleted
	if wantLedger := map[string]string{key("workload"): done, key("submodule"): done, key("intents"): done}; !maps.Equal(ledger, wantLedger) {
		t.Fatalf("ledger = %v, want %v (refusals never consume a key)", ledger, wantLedger)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{
		"reopen_accepted": 3, "reopen_idempotent_replay": 1, "reopen_idempotency_key_reused": 1,
		"reopen_refused_unknown_scope": 1, "reopen_refused_unknown_domain": 1, "replay_accepted": 1,
	})
	if got := counterTotal(t, reader, "eshu_dp_reducer_requeue_total",
		telemetry.MetricDimensionReason, string(telemetry.RequeueReasonAdminReopen)); got != 2 {
		t.Fatalf("reducer requeue counter = %d, want 2 (store instruments)", got)
	}
}

// requireReopenUnitNecessary removes one unit and runs the reopen's store
// calls in handler order, covering both domain kinds, under
// force_generic_plan. The first denied call must leave its own effect
// absent.
func requireReopenUnitNecessary(t *testing.T, db *liveDatabase, grants []mutation.Grant, unit grantUnit, prefix string) {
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
		{name: "resolve", run: func() error {
			_, _, err := store.ResolveReopenTarget(db.ctx, s.sourceKey)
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
		{name: "reopen reducer rows", run: func() error {
			_, err := store.ReopenCompletedWork(db.ctx, admin.ReopenFilter{Domain: admin.ReopenDomainWorkloadMaterialization, ScopeID: s.scope})
			return err
		}, unchanged: func(t *testing.T) {
			requireStates(t, "reducer row", db.workStatus(t, []string{s.succWorkload}), []string{s.succWorkload}, "succeeded")
		}},
		{name: "reopen intents", run: func() error {
			_, err := store.ReopenCompletedWork(db.ctx, admin.ReopenFilter{Domain: admin.ReopenDomainRepoDependency, ScopeID: s.scope})
			return err
		}, unchanged: func(t *testing.T) {
			requireStates(t, "intent", db.intentStates(t, s.intents), s.intents, "completed")
		}},
		{name: "complete", run: func() error {
			return store.CompleteReplayIdempotency(db.ctx, key, claimedAt, 1, []string{s.succWorkload}, time.Now().UTC())
		}, unchanged: inProgress},
	})
}
