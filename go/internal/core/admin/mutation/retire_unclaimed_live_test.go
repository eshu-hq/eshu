// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the workflow retire-unclaimed manifest: the manifest is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto; every column unit is necessary under force_generic_plan, except a unit whose RetiredBy migration the ledger records as applied, which the retire must not need and which the 260 unscoped trigger needs again; statements outside it are denied; the trigger set it covers matches pg_trigger; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
)

const (
	retireRoute    = "/api/v0/admin/workflow-retire-unclaimed"
	attemptTrigger = "workflow_scanner_image_attempt_state"

	completionGuardTrigger       = "scanner_public_advisory_completion_guard"
	completionGuardTriggerHead   = "CREATE OR REPLACE TRIGGER " + completionGuardTrigger + "\n"
	completionGuardBaseMigration = "260_scanner_public_advisory_completion_guard.sql"
)

// TestWorkflowRetireUnclaimedLeastPrivilegeLive proves the #336 manifest
// against the production schema: enough to retire through the mounted
// route in every plan mode, nothing in it removable, nothing outside it
// usable, and every invoker-rights UPDATE trigger it must cover accounted for.
// A unit whose RetiredBy migration is applied is proven unneeded instead,
// and proven needed again once the trigger it covers is put back to its
// pre-migration form.
func TestWorkflowRetireUnclaimedLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.WorkflowRetireUnclaimed)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) { requireTriggerAccounting(t, db, grants) })

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireRetireSufficient(t, db, grants, auditRole, mode)
		})
	}

	for i, unit := range columnUnits(grants) {
		prefix := fmt.Sprintf("m%02d", i)
		if migration := grants[unit.row].RetiredBy; migration != "" && db.migrationApplied(t, migration) {
			t.Run("retired/"+unit.label(grants), func(t *testing.T) {
				requireRetireUnitRetired(t, db, grants, unit, prefix)
			})
			continue
		}
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			requireRetireUnitNecessary(t, db, grants, unit, prefix)
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		auditPool := db.rolePool(t, auditRole, minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT status, scope_id FROM workflow_work_items LIMIT 1`); err != nil {
			t.Fatalf("operation role cannot read a granted column: %v", err)
		}
		for _, stmt := range []string{
			`SELECT last_failure_message FROM workflow_work_items`,
			`SELECT last_failure_status_code FROM workflow_work_items`,
			`SELECT * FROM workflow_work_items`,
			`SELECT configuration FROM collector_instances`,
			`UPDATE workflow_work_items SET attempt_count = 1`,
			`DELETE FROM workflow_work_items`,
			`INSERT INTO workflow_work_items (work_item_id) VALUES ('denied')`,
			`SELECT 1 FROM fact_work_items`,
			`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
		} {
			_, err := opPool.ExecContext(db.ctx, stmt)
			if got := sqlState(err); got != sqlStateDenied {
				t.Fatalf("operation role %q: SQLSTATE %q (err %v), want %s", stmt, got, err, sqlStateDenied)
			}
		}
		if _, err := auditPool.ExecContext(db.ctx, `SELECT work_item_id FROM workflow_work_items`); sqlState(err) != sqlStateDenied {
			t.Fatalf("audit role read workflow_work_items: err %v, want SQLSTATE %s", err, sqlStateDenied)
		}
	})

	t.Run("missing grant over HTTP", func(t *testing.T) {
		seed := db.seedRetire(t, "h")
		short := withoutUnit(grants, findUnit(t, grants, "workflow_work_items", mutation.PrivilegeUpdate, "last_failure_message"))
		mux := retireMux(t, db, db.createRole(t, short), auditRole, minimalityMode)
		before := db.auditReasons(t)
		code, body := postRetire(t, mux, "git", seed.gitInstance)
		if code != http.StatusInternalServerError {
			t.Fatalf("missing grant answered %d (%s), want 500", code, body)
		}
		requireStates(t, "work item", db.itemStatuses(t, seed.gitRetirable), seed.gitRetirable, "pending")
		if after := db.auditReasons(t); !maps.Equal(before, after) {
			t.Fatalf("store failure appended audit rows: before %v after %v", before, after)
		}
	})

	// Last, because it swaps the trigger back to 260's unscoped form for the
	// length of the subtest: a database that has not applied 372 still needs
	// every unit 372 retires, which is why the manifest keeps the row.
	t.Run("retired units needed under the "+completionGuardBaseMigration+" trigger", func(t *testing.T) {
		db.applyCompletionGuardTrigger(t, completionGuardBaseMigration, false)
		t.Cleanup(func() { db.applyCompletionGuardTrigger(t, completionGuardWhenMigration, true) })
		var proved int
		for i, unit := range columnUnits(grants) {
			if grants[unit.row].RetiredBy != completionGuardWhenMigration {
				continue
			}
			proved++
			t.Run(unit.label(grants), func(t *testing.T) {
				requireRetireUnitNecessary(t, db, grants, unit, fmt.Sprintf("c%02d", i))
			})
		}
		if proved == 0 {
			t.Fatalf("no manifest unit is retired by %s", completionGuardWhenMigration)
		}
	})
}

// requireRetireUnitRetired removes a unit whose RetiredBy migration the
// database has applied and requires both retires to succeed under
// force_generic_plan: the migration made the unit unneeded. Every seeded
// retirable row and scanner attempt must reach failed_terminal, so a retire
// that touched nothing cannot pass.
func requireRetireUnitRetired(t *testing.T, db *liveDatabase, grants []mutation.Grant, unit grantUnit, prefix string) {
	t.Helper()
	seed := db.seedRetire(t, prefix)
	pool := db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode)
	store := query.NewPostgresAdminStore(pool, nil)
	for _, c := range []struct {
		kind, instance string
		rows           []string
	}{
		{"git", seed.gitInstance, seed.gitRetirable},
		{"scanner_worker", seed.scanInstance, seed.scanRetirable},
	} {
		items, err := store.RetireUnclaimedWorkflowItems(db.ctx, c.kind, c.instance, "")
		if err != nil {
			t.Fatalf("%s retire without %s, retired by %s: %v", c.kind, unit.label(grants), grants[unit.row].RetiredBy, err)
		}
		if len(items) != len(c.rows) {
			t.Fatalf("%s retire without %s retired %d rows, want %d", c.kind, unit.label(grants), len(items), len(c.rows))
		}
		requireStates(t, c.kind+" item", db.itemStatuses(t, c.rows), c.rows, "failed_terminal")
	}
	requireStates(t, "scanner attempt", db.attemptStates(t, seed.scanRetirable), seed.scanRetirable, "failed_terminal/true")
}

// applyCompletionGuardTrigger runs the completion guard's CREATE OR REPLACE
// TRIGGER statement from the named embedded migration (the shipped bytes,
// never a copy) and requires the trigger to carry a WHEN clause exactly when
// wantWhen is set.
func (db *liveDatabase) applyCompletionGuardTrigger(t *testing.T, file string, wantWhen bool) {
	t.Helper()
	text := embeddedMigration(t, file).SQL
	start := strings.LastIndex(text, completionGuardTriggerHead)
	if start < 0 {
		t.Fatalf("%s has no %q statement", file, strings.TrimSpace(completionGuardTriggerHead))
	}
	if _, err := db.admin.ExecContext(db.ctx, text[start:]); err != nil {
		t.Fatalf("apply the %s trigger statement: %v", file, err)
	}
	var scoped bool
	if err := db.admin.QueryRowContext(db.ctx, `SELECT t.tgqual IS NOT NULL FROM pg_trigger AS t
JOIN pg_class AS c ON c.oid = t.tgrelid JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relname = 'workflow_work_items' AND t.tgname = $1`, completionGuardTrigger).Scan(&scoped); err != nil {
		t.Fatalf("read the %s trigger: %v", completionGuardTrigger, err)
	}
	if scoped != wantWhen {
		t.Fatalf("after %s the %s trigger has a WHEN clause = %t, want %t", file, completionGuardTrigger, scoped, wantWhen)
	}
}

// requireTriggerAccounting fails unless the non-internal INSERT triggers on
// every table the manifest inserts into, and the UPDATE triggers on every
// table it updates, are exactly the manifest's Trigger set.
func requireTriggerAccounting(t *testing.T, db *liveDatabase, grants []mutation.Grant) {
	t.Helper()
	var declared, found []string
	for _, g := range grants {
		if g.Trigger != "" && !slices.Contains(declared, g.Trigger) {
			declared = append(declared, g.Trigger)
		}
		// pg_trigger.tgtype: bit 4 fires on INSERT, bit 16 on UPDATE.
		var event int
		switch g.Privilege {
		case mutation.PrivilegeInsert:
			event = 4
		case mutation.PrivilegeUpdate:
			event = 16
		default:
			continue
		}
		rows, err := db.admin.QueryContext(db.ctx, `SELECT t.tgname FROM pg_trigger AS t
JOIN pg_class AS c ON c.oid = t.tgrelid JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2 AND NOT t.tgisinternal AND (t.tgtype & $3) <> 0`, g.Schema, g.Table, event)
		if err != nil {
			t.Fatalf("list triggers on %s: %v", g.Table, err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatalf("scan trigger: %v", err)
			}
			if !slices.Contains(found, name) {
				found = append(found, name)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("list triggers on %s: %v", g.Table, err)
		}
		_ = rows.Close()
	}
	slices.Sort(declared)
	slices.Sort(found)
	if !slices.Equal(declared, found) {
		t.Fatalf("INSERT and UPDATE triggers %v, manifest covers %v: reassess the manifest under a generic plan", found, declared)
	}
}

func requireRetireSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	seed := db.seedRetire(t, "s-"+strings.ReplaceAll(mode, "_", ""))
	mux := retireMux(t, db, db.createRole(t, grants), auditRole, mode)
	before := db.auditReasons(t)
	for _, c := range []struct {
		kind, instance string
		status, count  int
	}{
		{"git", seed.gitInstance, http.StatusOK, len(seed.gitRetirable)},
		{"scanner_worker", seed.scanInstance, http.StatusOK, len(seed.scanRetirable)},
		{"git", seed.liveInstance, http.StatusConflict, 0},
		{"git", "unknown-" + seed.gitInstance, http.StatusNotFound, 0},
	} {
		code, body := postRetire(t, mux, c.kind, c.instance)
		if code != c.status {
			t.Fatalf("%s %s: status %d (%s), want %d", c.kind, c.instance, code, body, c.status)
		}
		if code != http.StatusOK {
			continue
		}
		var payload struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal([]byte(body), &payload); err != nil || payload.Count != c.count {
			t.Fatalf("%s %s: body %s, want count %d (decode err %v)", c.kind, c.instance, body, c.count, err)
		}
	}
	requireStates(t, "retired git item", db.itemStatuses(t, seed.gitRetirable), seed.gitRetirable, "failed_terminal")
	requireStates(t, "retired scanner item", db.itemStatuses(t, seed.scanRetirable), seed.scanRetirable, "failed_terminal")
	requireStates(t, "scanner attempt", db.attemptStates(t, seed.scanRetirable), seed.scanRetirable, "failed_terminal/true")
	requireStates(t, "active-instance item", db.itemStatuses(t, seed.liveRows), seed.liveRows, "pending")
	requireStates(t, "claimed item", db.itemStatuses(t, []string{seed.gitClaimed}), []string{seed.gitClaimed}, "claimed")
	requireStates(t, "attempted item", db.itemStatuses(t, []string{seed.gitRetried}), []string{seed.gitRetried}, "pending")

	after := db.auditReasons(t)
	for reason, want := range map[string]int{
		"retire_unclaimed_accepted":                 2,
		"retire_unclaimed_refused_instance_active":  1,
		"retire_unclaimed_refused_unknown_instance": 1,
	} {
		if got := after[reason] - before[reason]; got != want {
			t.Fatalf("audit rows for %s grew by %d, want %d", reason, got, want)
		}
	}
}

// requireRetireUnitNecessary removes one unit and requires the retire to be
// denied, with no row changed, for each kind that needs the unit. A unit
// only the scanner attempt trigger needs must leave the git retire working.
func requireRetireUnitNecessary(t *testing.T, db *liveDatabase, grants []mutation.Grant, unit grantUnit, prefix string) {
	t.Helper()
	seed := db.seedRetire(t, prefix)
	pool := db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode)
	store := query.NewPostgresAdminStore(pool, nil)
	scannerOnly := grants[unit.row].Trigger == attemptTrigger
	for _, c := range []struct {
		kind, instance string
		rows           []string
		denied         bool
	}{
		{"git", seed.gitInstance, seed.gitRetirable, !scannerOnly},
		{"scanner_worker", seed.scanInstance, seed.scanRetirable, true},
	} {
		_, err := store.RetireUnclaimedWorkflowItems(db.ctx, c.kind, c.instance, "")
		if !c.denied {
			if err != nil {
				t.Fatalf("%s retire failed without a unit only the scanner trigger needs: %v", c.kind, err)
			}
			continue
		}
		got := sqlState(err)
		if got != sqlStateDenied && (got != sqlStateUndefinedTable || grants[unit.row].Kind != mutation.ObjectSchema) {
			t.Fatalf("%s retire without %s: SQLSTATE %q (err %v), want %s: the unit is not needed",
				c.kind, unit.label(grants), got, err, sqlStateDenied)
		}
		requireStates(t, c.kind+" item", db.itemStatuses(t, c.rows), c.rows, "pending")
	}
	requireStates(t, "scanner attempt", db.attemptStates(t, seed.scanRetirable), seed.scanRetirable, "pending/false")
}

// retireMux mounts the operation over a pool running as opRole and an audit
// appender over a pool running as auditRole.
func retireMux(t *testing.T, db *liveDatabase, opRole, auditRole, mode string) *http.ServeMux {
	t.Helper()
	auditStore := query.CoreGovernanceAuditStore(db.rolePool(t, auditRole, mode), nil, nil)
	mux := http.NewServeMux()
	deps := mutation.Deps{DB: db.rolePool(t, opRole, mode), Audit: query.CoreGovernanceAuditAppender(auditStore)}
	if err := mutation.MountWorkflowRetireUnclaimed(mux, deps); err != nil {
		t.Fatalf("mount: %v", err)
	}
	return mux
}

func postRetire(t *testing.T, mux *http.ServeMux, kind, instance string) (int, string) {
	t.Helper()
	body := fmt.Sprintf(`{"collector_kind":%q,"collector_instance_id":%q,"operator_note":"least-privilege proof"}`, kind, instance)
	req := httptest.NewRequest(http.MethodPost, retireRoute, strings.NewReader(body))
	req = req.WithContext(query.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}
