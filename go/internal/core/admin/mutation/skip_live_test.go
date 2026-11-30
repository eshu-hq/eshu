// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin skip manifest: the manifest is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role, keyless and keyed, and a keyless skip reads no generation; every column unit is necessary under force_generic_plan through the production store; statements outside it, including a table lock on fact_work_items, are denied; every write trigger on the tables it writes is accounted for against pg_trigger; ledger rows serve only the keyed path; a missing operation grant or a missing finalize grant answers 500 and strands the key in_progress; eight concurrent posts of one key apply it once; disposable bootstrapped database per test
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

// TestSkipLeastPrivilegeLive proves the #334 manifest against the
// production schema: enough to skip through the mounted route in every plan
// mode, keyless and keyed, nothing in it removable, nothing outside it
// usable, and every write trigger on the tables it writes accounted for.
func TestSkipLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.Skip)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, deadLetterSkipTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireSkipSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("skip manifest: %d rows, %d units", len(grants), len(units))
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			prefix := fmt.Sprintf("kn%02d", i)
			s := db.seedSkip(t, prefix)
			store := query.NewPostgresAdminStore(db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode), nil)
			key := prefix + "-key"
			// A keyed skip resolves the selector before it claims the key.
			steps := []storeStep{{name: "resolve", run: func() error {
				_, _, err := store.ResolveReopenTarget(db.ctx, s.scope)
				return err
			}}}
			steps = append(steps, ledgerClaimSteps(db, store, key)...)
			steps = append(steps, storeStep{name: "skip", run: func() error {
				_, err := store.SkipRepositoryWorkItems(db.ctx, s.scope, proofNote)
				return err
			}, unchanged: func(t *testing.T) {
				requireSkipUntouched(t, db, s)
				requireKeyInProgress(t, db, key)
			}}, ledgerCompleteStep(db, store, key))
			requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, steps)
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT source_key, active_generation_id FROM ingestion_scopes LIMIT 1`); err != nil {
			t.Fatalf("skip role cannot read a granted column: %v", err)
		}
		requireDenied(t, db, opPool, "skip role", append(slices.Clone(factWorkItemsMutationDenied),
			`SELECT admission_wait_attempts FROM fact_work_items`,
			`SELECT payload FROM ingestion_scopes`,
			`UPDATE ingestion_scopes SET active_generation_id = NULL`,
			`SELECT status FROM scope_generations`,
		))
		requireLockDenied(t, db, opPool, "skip role", "fact_work_items")
	})

	t.Run("keyless skip reads no generation", func(t *testing.T) {
		short := withoutUnit(grants, findUnit(t, grants, "scope_generations", mutation.PrivilegeSelect, "ingested_at"))
		mux := opMux(t, db, mutation.MountSkip, db.createRole(t, short), auditRole, minimalityMode, nil)
		keyless := db.seedSkip(t, "kg")
		reply := requireReply(t, "keyless skip without SELECT(ingested_at)", postAdmin(mux, skipRoute, skipCase(keyless.scope).body), http.StatusOK)
		if reply.number("count") != len(keyless.eligible()) {
			t.Fatalf("keyless skip: %s, want %d rows", reply.raw, len(keyless.eligible()))
		}
		keyed := db.seedSkip(t, "kk")
		requireReply(t, "keyed skip without SELECT(ingested_at)", postKeyed(mux, skipRoute, "kk-key", skipCase(keyed.scope).body),
			http.StatusInternalServerError)
		// The resolve runs before the claim: the key is not consumed.
		if got := db.ledgerStatus(t, "kk-key"); len(got) != 0 {
			t.Fatalf("denied resolve left ledger rows %v", got)
		}
		requireSkipUntouched(t, db, keyed)
	})

	t.Run("ledger rows serve only the keyed path", func(t *testing.T) {
		s := db.seedSkip(t, "kl")
		requireLedgerOnlyForKeyed(t, db, mutation.MountSkip, grants, skipCase(s.scope), auditRole, "kl-key")
	})

	t.Run("missing skip grant over HTTP", func(t *testing.T) {
		s := db.seedSkip(t, "kh")
		short := withoutUnit(grants, findUnit(t, grants, "fact_work_items", mutation.PrivilegeUpdate, "failure_details"))
		mux := opMux(t, db, mutation.MountSkip, db.createRole(t, short), auditRole, minimalityMode, nil)
		requireStrandedKey(t, db, mux, skipRoute, "kh-key", skipCase(s.scope).body)
		requireSkipUntouched(t, db, s)
	})

	t.Run("missing finalize grant over HTTP", func(t *testing.T) {
		s := db.seedSkip(t, "kf")
		short := withoutUnit(grants, findUnit(t, grants, replayLedgerTable, mutation.PrivilegeUpdate, "completed_at"))
		mux := opMux(t, db, mutation.MountSkip, db.createRole(t, short), auditRole, minimalityMode, nil)
		requireStrandedKey(t, db, mux, skipRoute, "kf-key", skipCase(s.scope).body)
		// The UPDATE committed before the finalize failed.
		requireStates(t, "skipped row", db.workStatus(t, s.eligible()), s.eligible(), "dead_letter")
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		s := db.seedSkip(t, "kc")
		mux := opMux(t, db, mutation.MountSkip, db.createRole(t, grants), auditRole, minimalityMode, nil)
		winner := requireOneFreshWinner(t, concurrentKeyedPosts(mux, skipRoute, "kc-key", skipCase(s.scope).body, 8))
		if winner.number("count") != len(s.eligible()) {
			t.Fatalf("winner skipped %s, want %d rows", winner.raw, len(s.eligible()))
		}
		requireStates(t, "ledger", db.ledgerStatus(t, "kc-key"), []string{"kc-key"}, admin.ReplayRequestStatusCompleted)
	})
}

// skipCase skips one repository selector; other changes only the note.
func skipCase(selector string) headerKeyCase {
	body := map[string]any{"repository_id": selector, "operator_note": proofNote}
	other := maps.Clone(body)
	other["operator_note"] = "another note"
	return headerKeyCase{reason: "skip", route: skipRoute, success: http.StatusOK, accepted: "skip_accepted", body: body, other: other}
}

// requireSkipUntouched fails unless every row a skip takes kept its seeded
// status.
func requireSkipUntouched(t *testing.T, db *liveDatabase, s skipSeed) {
	t.Helper()
	want := map[string]string{s.redFailed: "failed", s.pendingImage: "pending", s.retryingPackage: "retrying", s.pendingWorkload: "pending"}
	if got := db.workStatus(t, s.eligible()); !maps.Equal(got, want) {
		t.Fatalf("skip-eligible rows = %v, want them untouched %v", got, want)
	}
}

func requireSkipSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "ks-" + strings.ReplaceAll(mode, "_", "")
	s := db.seedSkip(t, p)
	mux := opMux(t, db, mutation.MountSkip, db.createRole(t, grants), auditRole, mode, nil)
	before := db.auditReasons(t)

	bySource := requireReply(t, "keyless skip by source key", postAdmin(mux, skipRoute, map[string]any{
		"repository_id": s.sourceKey, "operator_note": "skip note",
	}), http.StatusOK)
	if _, keyed := bySource.body["idempotency_key"]; keyed || bySource.number("count") != len(s.eligible()) {
		t.Fatalf("keyless skip: %s, want %d rows and no key fields", bySource.raw, len(s.eligible()))
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"skip_accepted": 1})
	// Claimed, succeeded and dead-lettered rows are left alone.
	skipped := "dead_letter/operator_skipped/-/skip note/-"
	want := map[string]string{
		s.redFailed: "dead_letter/operator_skipped/-/skip note/failed", s.pendingImage: skipped, s.retryingPackage: skipped,
		s.pendingWorkload: skipped, s.projDead: "dead_letter/retry_exhausted/-/-/-", s.claimed: "claimed/-/w/-/-",
		s.succWorkload: "succeeded/-/-/-/-",
	}
	if got := db.workItemStates(t, slices.Collect(maps.Keys(want))); !maps.Equal(got, want) {
		t.Fatalf("work items = %v, want %v", got, want)
	}

	keyed := db.seedSkip(t, p+"k")
	fresh, dup := requireHeaderKeyContract(t, db, mux, skipCase(keyed.scope), p+"-key")
	if fresh.number("count") != len(keyed.eligible()) || dup.number("count") != len(keyed.eligible()) {
		t.Fatalf("keyed skip: fresh %s, duplicate %s, want %d rows each", fresh.raw, dup.raw, len(keyed.eligible()))
	}

	// An unknown or generation-less selector skips nothing, keyless or
	// keyed; an ambiguous one is refused before the claim.
	before = db.auditReasons(t)
	db.plantScope(t, p+"-nogen", p+"-nogen-source", false)
	db.plantScope(t, p+"-amb", p+"-amb-source", true)
	db.plantScope(t, p+"-amb-other", p+"-amb", true)
	for _, r := range []struct{ what, selector, key string }{
		{"unknown keyless", p + "-nope", ""},
		{"unknown keyed", p + "-nope", p + "-nope-key"},
		{"generation-less keyed", p + "-nogen", p + "-nogen-key"},
	} {
		if got := requireReply(t, r.what, postKeyed(mux, skipRoute, r.key, skipCase(r.selector).body), http.StatusOK); got.number("count") != 0 {
			t.Fatalf("%s: %s, want count 0", r.what, got.raw)
		}
	}
	requireReply(t, "ambiguous keyed", postKeyed(mux, skipRoute, p+"-amb-key", skipCase(p+"-amb").body), http.StatusConflict)
	requireReply(t, "ambiguous keyless", postAdmin(mux, skipRoute, skipCase(p+"-amb").body), http.StatusConflict)
	done := admin.ReplayRequestStatusCompleted
	ledger := db.ledgerStatus(t, p+"-nope-key", p+"-nogen-key", p+"-amb-key")
	if want := map[string]string{p + "-nope-key": done, p + "-nogen-key": done}; !maps.Equal(ledger, want) {
		t.Fatalf("ledger = %v, want %v (an ambiguous selector never consumes a key)", ledger, want)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"skip_accepted": 3, "skip_refused_ambiguous_scope": 2})
}
