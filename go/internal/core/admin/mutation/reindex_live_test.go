// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin reindex manifest: the manifest is sufficient through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role, for the fleet and the repository watermark, keyless and keyed; every column unit is necessary under force_generic_plan through the production store; statements outside it are denied; no write trigger on the tables it writes; ledger rows serve only the keyed path; a denied reindex leaves the fleet watermark unmoved; a missing operation grant or a missing finalize grant answers 500 and strands the key in_progress; eight concurrent posts of one key apply it once; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/runtime"
)

// TestReindexLeastPrivilegeLive proves the #329 manifest against the
// production schema: enough to record fleet and repository reindex
// watermarks through the mounted route in every plan mode, keyless and
// keyed, nothing in it removable, nothing outside it usable, and no write
// trigger on the tables it writes. The fleet watermark is one row shared by
// every subtest, so the proof compares it only as non-decreasing or
// unchanged.
func TestReindexLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.Reindex)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, noTriggerExemptions)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireReindexSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("reindex manifest: %d rows, %d units", len(grants), len(units))
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			requireReindexUnitNecessary(t, db, grants, unit, fmt.Sprintf("xn%02d", i))
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		// Owner decision O3: the catalog matcher reads the whole payload of
		// every scope.
		if _, err := opPool.ExecContext(db.ctx, `SELECT payload FROM ingestion_scopes LIMIT 1`); err != nil {
			t.Fatalf("reindex role cannot read a granted column: %v", err)
		}
		requireDenied(t, db, opPool, "reindex role", []string{
			`SELECT scan_request_status FROM runtime_ingester_control`,
			`SELECT reindex_request_status FROM runtime_ingester_control`,
			`UPDATE runtime_ingester_control SET scan_request_status = 'pending'`,
			`DELETE FROM runtime_ingester_control`,
			`SELECT source_key FROM ingestion_scopes`,
			`UPDATE ingestion_scopes SET payload = '{}'::jsonb`,
			`DELETE FROM repository_reindex_requests`,
			`UPDATE repository_reindex_requests SET scope_id = 'denied'`,
			`SELECT work_item_id FROM fact_work_items`,
			`SELECT completed_at FROM admin_replay_requests`,
			`DELETE FROM admin_replay_requests`,
			`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
		})
	})

	t.Run("ledger rows serve only the keyed path", func(t *testing.T) {
		requireLedgerOnlyForKeyed(t, db, mutation.MountReindex, grants, workspaceReindexCase(db.seedReindex(t, "xl")), auditRole, "xl-key")
	})

	t.Run("missing reindex grant over HTTP", func(t *testing.T) {
		s := db.seedReindex(t, "xh")
		short := withoutUnit(grants, findUnit(t, grants, "runtime_ingester_control", mutation.PrivilegeUpdate, "reindex_request_error"))
		mux := opMux(t, db, mutation.MountReindex, db.createRole(t, short), auditRole, minimalityMode, nil)
		before := db.fleetWatermark(t)
		requireStrandedKey(t, db, mux, reindexRoute, "xh-key", workspaceReindexCase(s).body)
		if after := db.fleetWatermark(t); !after.Equal(before) {
			t.Fatalf("denied reindex moved the fleet watermark from %v to %v", before, after)
		}
	})

	t.Run("missing finalize grant over HTTP", func(t *testing.T) {
		s := db.seedReindex(t, "xf")
		short := withoutUnit(grants, findUnit(t, grants, replayLedgerTable, mutation.PrivilegeUpdate, "completed_at"))
		mux := opMux(t, db, mutation.MountReindex, db.createRole(t, short), auditRole, minimalityMode, nil)
		requireStrandedKey(t, db, mux, reindexRoute, "xf-key", repositoryReindexCase(s).body)
		// The upsert committed before the finalize failed.
		if got := db.repositoryWatermarks(t, s.gitScope); len(got) != 1 {
			t.Fatalf("repository watermarks = %v, want the one recorded before the finalize failed", got)
		}
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		s := db.seedReindex(t, "xc")
		mux := opMux(t, db, mutation.MountReindex, db.createRole(t, grants), auditRole, minimalityMode, nil)
		requireOneFreshWinnerAt(t, concurrentKeyedPosts(mux, reindexRoute, "xc-key", workspaceReindexCase(s).body, 8), http.StatusAccepted)
		requireStates(t, "ledger", db.ledgerStatus(t, "xc-key"), []string{"xc-key"}, admin.ReplayRequestStatusCompleted)
	})
}

func repositoryReindexBody(selectors ...string) map[string]any {
	return map[string]any{"scope": "repository", "repositories": selectors}
}

// workspaceReindexCase records the fleet watermark; other is a repository
// request under the same key.
func workspaceReindexCase(s reindexSeed) headerKeyCase {
	return headerKeyCase{
		reason: "reindex", route: reindexRoute, success: http.StatusAccepted, accepted: "reindex_accepted",
		body: map[string]any{}, other: repositoryReindexBody(s.name),
	}
}

// repositoryReindexCase records s's repository watermark; other is a
// workspace request under the same key.
func repositoryReindexCase(s reindexSeed) headerKeyCase {
	return headerKeyCase{
		reason: "reindex", route: reindexRoute, success: http.StatusAccepted, accepted: "repository_reindex_accepted",
		body: repositoryReindexBody(s.name), other: map[string]any{},
	}
}

func requestedAt(t *testing.T, r adminReply) time.Time {
	t.Helper()
	raw, _ := r.body["requested_at"].(string)
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatalf("requested_at of %s: %v", r.raw, err)
	}
	return at
}

// repositoryEntries returns "scope_id@requested_at" for each repository of
// a repository-scope answer.
func repositoryEntries(r adminReply) []string {
	repos, _ := r.body["repositories"].([]any)
	out := make([]string, 0, len(repos))
	for _, raw := range repos {
		entry, _ := raw.(map[string]any)
		out = append(out, fmt.Sprintf("%v@%v", entry["scope_id"], entry["requested_at"]))
	}
	return out
}

func requireReindexSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "xs-" + strings.ReplaceAll(mode, "_", "")
	s := db.seedReindex(t, p)
	mux := opMux(t, db, mutation.MountReindex, db.createRole(t, grants), auditRole, mode, nil)
	before := db.auditReasons(t)

	first := requestedAt(t, requireReply(t, "keyless workspace reindex", postAdmin(mux, reindexRoute, map[string]any{}), http.StatusAccepted))
	second := requestedAt(t, requireReply(t, "second workspace reindex", postAdmin(mux, reindexRoute, map[string]any{}), http.StatusAccepted))
	if second.Before(first) {
		t.Fatalf("fleet watermark went back from %v to %v", first, second)
	}
	if stored := db.fleetWatermark(t); !stored.Equal(second) {
		t.Fatalf("stored fleet watermark %v, want the answered %v", stored, second)
	}
	keyless := requireReply(t, "keyless repository reindex", postAdmin(mux, reindexRoute, repositoryReindexBody(s.name)), http.StatusAccepted)
	if got := repositoryEntries(keyless); len(got) != 1 || !strings.HasPrefix(got[0], s.gitScope+"@") {
		t.Fatalf("keyless repository reindex: %s, want one entry for %s", keyless.raw, s.gitScope)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"reindex_accepted": 2, "repository_reindex_accepted": 1})

	fresh, dup := requireHeaderKeyContract(t, db, mux, workspaceReindexCase(s), p+"-fleet")
	if !requestedAt(t, dup).Equal(requestedAt(t, fresh)) {
		t.Fatalf("duplicate answered %s, want the recorded watermark of %s", dup.raw, fresh.raw)
	}
	fresh, dup = requireHeaderKeyContract(t, db, mux, repositoryReindexCase(s), p+"-repo")
	if got, want := repositoryEntries(dup), repositoryEntries(fresh); len(want) != 1 || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("repository duplicate answered %v, want the recorded %v", got, want)
	}

	// Every selector must resolve to one git default-branch scope, or
	// nothing is recorded and the key is not consumed.
	before = db.auditReasons(t)
	marks := db.repositoryWatermarks(t, s.gitScope, s.plainScope)
	for _, selectors := range [][]string{{s.name, s.plainName}, {s.name, p + "-nope"}} {
		requireReply(t, "unresolved selectors", postKeyed(mux, reindexRoute, p+"-unresolved", repositoryReindexBody(selectors...)),
			http.StatusBadRequest)
	}
	if got := db.repositoryWatermarks(t, s.gitScope, s.plainScope); !maps.Equal(got, marks) {
		t.Fatalf("refused reindex changed watermarks from %v to %v", marks, got)
	}
	if got := db.ledgerStatus(t, p+"-unresolved"); len(got) != 0 {
		t.Fatalf("refused reindex consumed its key: %v", got)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_reindex_refused_unresolved_selectors": 2})
}

// requireReindexUnitNecessary removes one unit and runs the handler's port
// and store calls in handler order under force_generic_plan: the catalog
// match, the claim, the fleet and repository upserts, and the finalize.
func requireReindexUnitNecessary(t *testing.T, db *liveDatabase, grants []mutation.Grant, unit grantUnit, prefix string) {
	t.Helper()
	s := db.seedReindex(t, prefix)
	pool := db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode)
	store := query.NewPostgresAdminStore(pool, nil)
	fleet, err := query.NewCoreAdminReindexer(pool)
	if err != nil {
		t.Fatalf("NewCoreAdminReindexer: %v", err)
	}
	repos := query.NewCoreAdminRepositoryReindexer(pool)
	catalog := query.NewContentReader(pool)
	key := prefix + "-key"
	fleetBefore := db.fleetWatermark(t)
	steps := []storeStep{{name: "catalog match", run: func() error {
		_, err := catalog.MatchRepositories(db.ctx, s.name)
		return err
	}}}
	steps = append(steps, ledgerClaimSteps(db, store, key)...)
	steps = append(steps,
		storeStep{name: "fleet reindex", run: func() error {
			_, err := fleet.RequestReindex(db.ctx, runtime.ReindexIngesterRepository)
			return err
		}, unchanged: func(t *testing.T) {
			if after := db.fleetWatermark(t); !after.Equal(fleetBefore) {
				t.Fatalf("denied fleet reindex moved the watermark from %v to %v", fleetBefore, after)
			}
		}},
		storeStep{name: "repository reindex", run: func() error {
			_, err := repos.RequestRepositoryReindex(db.ctx, []string{s.gitScope})
			return err
		}, unchanged: func(t *testing.T) {
			if got := db.repositoryWatermarks(t, s.gitScope); len(got) != 0 {
				t.Fatalf("denied repository reindex recorded %v", got)
			}
		}},
		ledgerCompleteStep(db, store, key),
	)
	requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, steps)
}
