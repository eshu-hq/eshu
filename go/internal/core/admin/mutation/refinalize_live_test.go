// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin refinalize manifest: the manifest, with its three table-level DELETE rows, is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto, including the EXCLUSIVE claim fence, the delta-active reindex watermark, the cascade delete and a convergent re-run; every column and table unit is necessary under force_generic_plan through core's recovery port with the seed left unchanged; statements outside it are denied; every INSERT, UPDATE and DELETE trigger on the tables it writes is accounted for against pg_trigger; a missing grant answers 500 with nothing changed; four concurrent posts converge with no deadlock; the skipped-scope and delta-active counters reach the host instruments; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// sqlStateDeadlock is deadlock_detected.
const sqlStateDeadlock = "40P01"

// TestRefinalizeLeastPrivilegeLive proves the #328 manifest against the
// production schema: enough to refinalize through the mounted route in
// every plan mode, nothing in it removable, nothing outside it usable, and
// every write trigger on the tables it writes accounted for.
func TestRefinalizeLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.Refinalize)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, refinalizeTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireRefinalizeSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("refinalize manifest: %d rows, %d units", len(grants), len(units))
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			s := db.seedRefinalize(t, fmt.Sprintf("fn%02d", i))
			before := db.refinalizeState(t, s)
			port := recoveryPort(t, db, withoutUnit(grants, unit))
			requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, []storeStep{
				{name: "refinalize", run: func() error {
					_, err := port.Refinalize(db.ctx, recovery.RefinalizeFilter{ScopeIDs: s.scopes()})
					return err
				}, unchanged: func(t *testing.T) { requireUnchanged(t, "denied refinalize", db, s, before) }},
			})
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT scope_id, status FROM fact_work_items LIMIT 1`); err != nil {
			t.Fatalf("refinalize role cannot read a granted column: %v", err)
		}
		requireDenied(t, db, opPool, "refinalize role", refinalizeDenied)
	})

	t.Run("missing phase delete over HTTP", func(t *testing.T) {
		s := db.seedRefinalize(t, "fh")
		before, audits := db.refinalizeState(t, s), db.auditReasons(t)
		short := withoutUnit(grants, findUnit(t, grants, "graph_projection_phase_state", mutation.PrivilegeDelete, ""))
		mux := opMux(t, db, mutation.MountRefinalize, db.createRole(t, short), auditRole, minimalityMode, nil)
		reply := requireReply(t, "refinalize without DELETE graph_projection_phase_state",
			postAdmin(mux, refinalizeRoute, refinalizeBody(s.scopes())), http.StatusInternalServerError)
		if !strings.Contains(reply.raw, "refinalize failed") {
			t.Fatalf("500 body = %s, want core's fixed refinalize failure", reply.raw)
		}
		requireUnchanged(t, "denied refinalize over HTTP", db, s, before)
		requireAuditDelta(t, audits, db.auditReasons(t), map[string]int{})
	})

	t.Run("concurrent posts converge", func(t *testing.T) {
		s := db.seedRefinalize(t, "fc")
		recorder := &sqlStateRecorder{}
		mux := tracedOpMux(t, db, mutation.MountRefinalize, db.createRole(t, grants), recorder)
		replies := concurrentPosts(mux, refinalizeRoute, refinalizeBody(s.scopes()), 4)
		totals := map[string]int{}
		for _, r := range replies {
			requireReply(t, "concurrent refinalize", r, http.StatusOK)
			for _, field := range []string{"reducer_work_deleted", "shared_intents_reopened", "generations_retired"} {
				totals[field] += r.number(field)
			}
		}
		// The fence serializes the four transactions: exactly one deletes,
		// reopens and retires; the others converge to zero.
		want := map[string]int{
			"reducer_work_deleted": refinalizeReducerDeleted, "shared_intents_reopened": refinalizeIntents,
			"generations_retired": refinalizeRetired,
		}
		if fmt.Sprint(totals) != fmt.Sprint(want) {
			t.Fatalf("summed outcome %v, want %v", totals, want)
		}
		if recorder.seen(sqlStateDeadlock) {
			t.Fatal("a concurrent refinalize hit deadlock_detected (40P01)")
		}
		requireRefinalized(t, db, s)
	})
}

// refinalizeDenied are statements on the tables the refinalize role touches
// that its manifest must not allow.
var refinalizeDenied = []string{
	`SELECT payload FROM fact_work_items`,
	`SELECT failure_message FROM fact_work_items`,
	`UPDATE fact_work_items SET domain = 'denied'`,
	`UPDATE fact_work_items SET payload = '{}'::jsonb`,
	// #11185: attempt_count is the projector claim fence; the role reads
	// it for the replay baseline and must never lower it.
	`UPDATE fact_work_items SET attempt_count = 0`,
	`TRUNCATE fact_work_items`,
	`SELECT source_key FROM ingestion_scopes`,
	`UPDATE ingestion_scopes SET active_generation_id = NULL`,
	`DELETE FROM ingestion_scopes`,
	`UPDATE scope_generations SET status = 'active'`,
	`SELECT payload FROM shared_projection_intents`,
	`DELETE FROM shared_projection_intents`,
	`UPDATE relationship_generations SET scope = 'denied'`,
	`DELETE FROM relationship_generations`,
	`DELETE FROM repository_reindex_requests`,
	`UPDATE graph_projection_phase_state SET phase = 'denied'`,
	`UPDATE shared_projection_acceptance SET generation_id = 'denied'`,
	`SELECT idempotency_key FROM admin_replay_requests`,
	`INSERT INTO admin_replay_requests (idempotency_key) VALUES ('denied')`,
	`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
	`SELECT event_id FROM governance_audit_events`,
}

func requireRefinalizeSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "fs-" + strings.ReplaceAll(mode, "_", "")
	s := db.seedRefinalize(t, p)
	inst, reader := meteredInstruments(t)
	mux := opMux(t, db, mutation.MountRefinalize, db.createRole(t, grants), auditRole, mode, inst)
	audits := db.auditReasons(t)

	first := requireReply(t, "refinalize", postAdmin(mux, refinalizeRoute, refinalizeBody(s.scopes())), http.StatusOK)
	requireRefinalizeReply(t, "refinalize", first, true)
	requireRefinalized(t, db, s)
	again := requireReply(t, "second refinalize", postAdmin(mux, refinalizeRoute, refinalizeBody(s.scopes())), http.StatusOK)
	requireRefinalizeReply(t, "second refinalize", again, false)
	requireRefinalized(t, db, s)
	requireAuditDelta(t, audits, db.auditReasons(t), map[string]int{})
	requireRecoveryCounters(t, reader, 2)
}

// requireRecoveryCounters checks the two existing recovery counters after
// runs refinalizes of one seed: the handler's skipped-scope counter (one
// no_active_generation and one unknown_scope each) and the store's
// delta-active counter (one requested and one unsupported each).
func requireRecoveryCounters(t *testing.T, reader *sdkmetric.ManualReader, runs int64) {
	t.Helper()
	for _, c := range []struct{ name, key, value string }{
		{"eshu_dp_recovery_scopes_skipped_total", telemetry.MetricDimensionReason, recovery.SkipReasonNoActiveGeneration},
		{"eshu_dp_recovery_scopes_skipped_total", telemetry.MetricDimensionReason, recovery.SkipReasonUnknownScope},
		{"eshu_dp_recovery_delta_active_scopes_total", telemetry.MetricDimensionOutcome, recovery.DeltaActiveOutcomeReindexRequested},
		{"eshu_dp_recovery_delta_active_scopes_total", telemetry.MetricDimensionOutcome, recovery.DeltaActiveOutcomeReindexUnsupported},
	} {
		if got := counterTotal(t, reader, c.name, c.key, c.value); got != runs {
			t.Fatalf("%s{%s=%s} = %d, want %d (host instruments)", c.name, c.key, c.value, got, runs)
		}
	}
}

// recoveryPort builds core's recovery port over a pool running as a fresh
// role that holds exactly grants, under force_generic_plan.
func recoveryPort(t *testing.T, db *liveDatabase, grants []mutation.Grant) query.RecoveryService {
	t.Helper()
	port, err := query.NewCoreAdminRecovery(db.rolePool(t, db.createRole(t, grants), minimalityMode), nil)
	if err != nil || port == nil {
		t.Fatalf("NewCoreAdminRecovery = %v, %v", port, err)
	}
	return port
}

// tracedOpMux mounts one operation over a traced pool running as opRole
// under force_generic_plan, with audit off.
func tracedOpMux(t *testing.T, db *liveDatabase, mount func(*http.ServeMux, mutation.Deps) error, opRole string, tracer *sqlStateRecorder) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := mount(mux, mutation.Deps{DB: db.tracedRolePool(t, opRole, minimalityMode, tracer)}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	return mux
}
