// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// retirementStageDenial removes one unit that a given stage of the route
// needs, and names what the denied request must leave behind.
type retirementStageDenial struct {
	name      string
	table     string
	privilege mutation.Privilege
	column    string
	stage     string
	audits    map[string]int
}

// retirementStageDenials is one representative denial per stage. The mark
// commits each tombstone before the fence runs, and the fence commits before
// the purge, so a later denial leaves the earlier steps durable.
var retirementStageDenials = []retirementStageDenial{
	{name: "catalog", table: "ingestion_scopes", privilege: mutation.PrivilegeSelect, column: "payload", stage: "catalog or mark", audits: map[string]int{}},
	{
		name: "mark", table: "repository_retirements", privilege: mutation.PrivilegeInsert, column: "reason_hash",
		stage: "catalog or mark", audits: map[string]int{},
	},
	{
		name: "fence", table: epochSequence, privilege: mutation.PrivilegeUsage, stage: "fence",
		audits: map[string]int{"repository_retire_accepted": 1, "repository_retire_refused": 1},
	},
	{
		name: "purge statement", table: "content_files", privilege: mutation.PrivilegeDelete, stage: "purge",
		audits: map[string]int{"repository_retire_accepted": 1, "repository_retire_failed": 1},
	},
	{
		name: "purge commit", table: "config_artifact_content_versions", privilege: mutation.PrivilegeInsert, column: "version",
		stage: "purge", audits: map[string]int{"repository_retire_accepted": 1, "repository_retire_failed": 1},
	},
}

// requireStageDenials posts one request per stage denial over HTTP with a
// separate audit role and checks the answer, the audit rows and the durable
// state; then a correctly provisioned same-key re-post resumes the open
// tombstone (or, before any tombstone, retires afresh) to completion. The
// fence case also shows that a different key against the open tombstone
// answers 409.
func requireStageDenials(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole string) {
	t.Helper()
	full := opMux(t, db, mutation.MountRepositoryRetirements, db.createRole(t, grants), auditRole, minimalityMode, nil)
	for i, d := range retirementStageDenials {
		t.Run(d.name, func(t *testing.T) {
			s := db.seedRetirement(t, "rd"+string(rune('a'+i)))
			seeded := db.seededCounts(t, s)
			short := withoutUnit(grants, findUnit(t, grants, d.table, d.privilege, d.column))
			mux := opMux(t, db, mutation.MountRepositoryRetirements, db.createRole(t, short), auditRole, minimalityMode, nil)
			key := "rd-" + d.name
			before := db.auditReasons(t)
			reply := requireReply(t, "denied "+d.name, postAdmin(mux, retirementsRoute, retireBody(key, s.name)), http.StatusInternalServerError)
			requireAuditDelta(t, before, db.auditReasons(t), d.audits)
			requireNothingPurged(t, db, s, seeded)
			if got := db.retirementStage(t, s); got != d.stage {
				t.Fatalf("denied %s left the repository at stage %q (%s), want %q", d.name, got, reply.raw, d.stage)
			}
			if d.stage != "catalog or mark" {
				before = db.auditReasons(t)
				requireReply(t, "different key against the open tombstone",
					postAdmin(full, retirementsRoute, retireBody(key+"-other", s.name)), http.StatusConflict)
				requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_refused": 1})
			}
			before = db.auditReasons(t)
			requireCompleted(t, "resume after "+d.name, postAdmin(full, retirementsRoute, retireBody(key, s.name)),
				d.stage != "catalog or mark", s)
			requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_accepted": 1, "repository_retire_completed": 1})
			requireRetired(t, db, s)
		})
	}
}

// requireConcurrentRetirement posts one key six times at once and checks
// invariants only, because three reply classes are legitimate: 202 completed
// for the request that purges, 202 blocked with blocked_reason
// scope_lock_busy for one whose NOWAIT scope lock lost, and 400 or 500 for
// one whose catalog match or fence ran after the purge committed. A blocked
// entry with any other reason fails: a loser of a same-key race meets the
// scope lock before the derive locks, and the generations are already
// superseded by the fence. No permission error and no deadlock may occur,
// exactly one tombstone ends complete, and the scopes are purged once.
func requireConcurrentRetirement(t *testing.T, db *liveDatabase, grants []mutation.Grant) {
	t.Helper()
	s := db.seedRetirement(t, "rc")
	recorder := &sqlStateRecorder{}
	mux := tracedOpMux(t, db, mutation.MountRepositoryRetirements, db.createRole(t, grants), recorder)
	classes := map[string]int{}
	for _, r := range concurrentPosts(mux, retirementsRoute, retireBody("rc-key", s.name), 6) {
		class := http.StatusText(r.code)
		switch r.code {
		case http.StatusAccepted:
			class = retirementOutcomes(r)[s.repo]
			if class != "completed" && class != "blocked" {
				t.Fatalf("concurrent post answered 202 with outcome %q: %s", class, r.raw)
			}
			if class == "blocked" {
				if reason := retirementBlockedReason(r, s.repo); reason != "scope_lock_busy" {
					t.Fatalf("concurrent post blocked with %q, want scope_lock_busy: %s", reason, r.raw)
				}
				class = "blocked/scope_lock_busy"
			}
		case http.StatusBadRequest, http.StatusInternalServerError:
		default:
			t.Fatalf("concurrent post answered %d: %s", r.code, r.raw)
		}
		classes[class]++
	}
	t.Logf("concurrent reply classes: %v", classes)
	if recorder.seen(sqlStateDenied, sqlStateDeadlock) {
		t.Fatalf("a concurrent post hit a permission error or a deadlock: %v", recorder.states)
	}
	if classes["completed"] == 0 {
		t.Fatalf("no concurrent post completed the retirement: %v", classes)
	}
	requireRetired(t, db, s)
	if got := db.ledger(t, s)["ingestion_scopes"]; got != 2 {
		t.Fatalf("ledger ingestion_scopes = %d, want the two scopes purged once", got)
	}
}
