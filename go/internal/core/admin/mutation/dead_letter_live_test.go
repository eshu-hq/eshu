// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin dead-letter manifest: the manifest is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role, keyless and keyed; every column unit is necessary under force_generic_plan through the production store; statements outside it, including a table lock on fact_work_items, are denied; every write trigger on the tables it writes is accounted for against pg_trigger; ledger rows serve only the keyed path; a missing operation grant or a missing finalize grant answers 500 and strands the key in_progress; eight concurrent posts of one key apply it once; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
)

// TestDeadLetterLeastPrivilegeLive proves the #323 manifest against the
// production schema: enough to dead-letter through the mounted route in
// every plan mode, keyless and keyed, nothing in it removable, nothing
// outside it usable, and every write trigger on the tables it writes
// accounted for.
func TestDeadLetterLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.DeadLetter)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, deadLetterSkipTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireDeadLetterSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("dead_letter manifest: %d rows, %d units", len(grants), len(units))
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			prefix := fmt.Sprintf("dn%02d", i)
			s := db.seedWork(t, prefix)
			store := query.NewPostgresAdminStore(db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode), nil)
			key := prefix + "-key"
			steps := append(ledgerClaimSteps(db, store, key), storeStep{name: "dead-letter", run: func() error {
				_, err := store.DeadLetterWorkItems(db.ctx, admin.DeadLetterFilter{
					WorkItemIDs: []string{s.redImage}, ScopeID: s.scope, Stage: "reducer", FailureClass: "retry_exhausted",
					OperatorNote: proofNote, Limit: 10,
				})
				return err
			}, unchanged: func(t *testing.T) {
				requireStates(t, "work item", db.workItemStates(t, []string{s.redImage}), []string{s.redImage}, "dead_letter/retry_exhausted/-/-/-")
				requireKeyInProgress(t, db, key)
			}}, ledgerCompleteStep(db, store, key))
			requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, steps)
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT failure_details, admission_wait_attempts FROM fact_work_items LIMIT 1`); err != nil {
			t.Fatalf("dead_letter role cannot read a granted column: %v", err)
		}
		requireDenied(t, db, opPool, "dead_letter role", append(slices.Clone(factWorkItemsMutationDenied),
			`SELECT scope_id FROM ingestion_scopes`,
			`SELECT generation_id FROM scope_generations`,
		))
		requireLockDenied(t, db, opPool, "dead_letter role", "fact_work_items")
	})

	t.Run("ledger rows serve only the keyed path", func(t *testing.T) {
		s := db.seedWork(t, "dl")
		requireLedgerOnlyForKeyed(t, db, mutation.MountDeadLetter, grants, deadLetterCase(s), auditRole, "dl-key")
	})

	t.Run("missing dead-letter grant over HTTP", func(t *testing.T) {
		s := db.seedWork(t, "dh")
		short := withoutUnit(grants, findUnit(t, grants, "fact_work_items", mutation.PrivilegeUpdate, "failure_details"))
		mux := opMux(t, db, mutation.MountDeadLetter, db.createRole(t, short), auditRole, minimalityMode, nil)
		requireStrandedKey(t, db, mux, deadLetterRoute, "dh-key", deadLetterCase(s).body)
		requireStates(t, "work item", db.workItemStates(t, []string{s.redFailed}), []string{s.redFailed}, "failed/-/-/-/-")
	})

	t.Run("missing finalize grant over HTTP", func(t *testing.T) {
		s := db.seedWork(t, "df")
		short := withoutUnit(grants, findUnit(t, grants, replayLedgerTable, mutation.PrivilegeUpdate, "completed_at"))
		mux := opMux(t, db, mutation.MountDeadLetter, db.createRole(t, short), auditRole, minimalityMode, nil)
		requireStrandedKey(t, db, mux, deadLetterRoute, "df-key", deadLetterCase(s).body)
		// The UPDATE committed before the finalize failed.
		requireStates(t, "work item", db.workItemStates(t, []string{s.redFailed}), []string{s.redFailed},
			"dead_letter/operator_dead_letter/-/"+proofNote+"/failed")
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		s := db.seedWork(t, "dc")
		mux := opMux(t, db, mutation.MountDeadLetter, db.createRole(t, grants), auditRole, minimalityMode, nil)
		winner := requireOneFreshWinner(t, concurrentKeyedPosts(mux, deadLetterRoute, "dc-key", deadLetterCase(s).body, 8))
		if winner.number("count") != 1 {
			t.Fatalf("winner dead-lettered %s, want 1 row", winner.raw)
		}
		requireStates(t, "ledger", db.ledgerStatus(t, "dc-key"), []string{"dc-key"}, admin.ReplayRequestStatusCompleted)
	})
}

// factWorkItemsMutationDenied are statements the dead_letter and skip roles
// must not run.
var factWorkItemsMutationDenied = []string{
	`SELECT payload FROM fact_work_items`,
	`SELECT last_requeue_reason FROM fact_work_items`,
	`UPDATE fact_work_items SET domain = 'denied'`,
	`UPDATE fact_work_items SET attempt_count = 0`,
	`DELETE FROM fact_work_items`,
	`INSERT INTO fact_work_items (work_item_id) VALUES ('denied')`,
	`TRUNCATE fact_work_items`,
	`UPDATE scope_generations SET status = 'active'`,
	`INSERT INTO fact_replay_events (replay_event_id) VALUES ('denied')`,
	`SELECT completed_at FROM admin_replay_requests`,
	`DELETE FROM admin_replay_requests`,
	`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
}

// deadLetterCase dead-letters s's failed reducer row by explicit id with a
// stage filter; the claimed and succeeded ids it also names are not
// terminal and stay as they are. other changes only the note.
func deadLetterCase(s workSeed) headerKeyCase {
	body := map[string]any{
		"work_item_ids": []string{s.redFailed, s.claimed, s.succWorkload}, "stage": "reducer", "limit": 10, "operator_note": proofNote,
	}
	other := maps.Clone(body)
	other["operator_note"] = "another note"
	return headerKeyCase{
		reason: "dead_letter", route: deadLetterRoute, success: http.StatusOK, accepted: "dead_letter_accepted", body: body, other: other,
	}
}

func requireDeadLetterSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "ds-" + strings.ReplaceAll(mode, "_", "")
	s := db.seedWork(t, p)
	mux := opMux(t, db, mutation.MountDeadLetter, db.createRole(t, grants), auditRole, mode, nil)
	before := db.auditReasons(t)

	scoped := requireReply(t, "keyless scope dead-letter", postAdmin(mux, deadLetterRoute, map[string]any{
		"scope_id": s.scope, "failure_class": "retry_exhausted", "operator_note": "scope note",
	}), http.StatusOK)
	if _, keyed := scoped.body["idempotency_key"]; keyed || scoped.number("count") != 4 {
		t.Fatalf("keyless scope dead-letter: %s, want 4 rows and no key fields", scoped.raw)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"dead_letter_accepted": 1})

	fresh, dup := requireHeaderKeyContract(t, db, mux, deadLetterCase(s), p+"-key")
	if fresh.number("count") != 1 || dup.number("count") != 1 {
		t.Fatalf("keyed dead-letter: fresh %s, duplicate %s, want 1 row each", fresh.raw, dup.raw)
	}

	// A second note on a dead-lettered row folds the first under prior_failure.
	requireReply(t, "second note", postAdmin(mux, deadLetterRoute, map[string]any{
		"work_item_ids": []string{s.projDead}, "operator_note": "second note",
	}), http.StatusOK)

	scopeNote := "dead_letter/retry_exhausted/-/scope note/dead_letter"
	want := map[string]string{
		s.projDead: "dead_letter/retry_exhausted/-/second note/dead_letter", s.redImage: scopeNote, s.redPackage: scopeNote,
		s.projStale: scopeNote, s.redFailed: "dead_letter/operator_dead_letter/-/" + proofNote + "/failed",
		s.unsafe: "dead_letter/" + s.unsafeClass + "/-/-/-", s.claimed: "claimed/-/w/-/-", s.succWorkload: "succeeded/-/-/-/-",
	}
	if got := db.workItemStates(t, slices.Collect(maps.Keys(want))); !maps.Equal(got, want) {
		t.Fatalf("work items = %v, want %v", got, want)
	}
}
