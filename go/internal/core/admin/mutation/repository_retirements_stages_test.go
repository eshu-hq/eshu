// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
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

func boundedOpMux(t *testing.T, db *liveDatabase, opRole, auditRole string, inst *telemetry.Instruments) *http.ServeMux {
	t.Helper()
	auditStore := query.CoreGovernanceAuditStore(db.boundedRolePool(t, auditRole, minimalityMode), nil, nil)
	mux := http.NewServeMux()
	deps := mutation.Deps{DB: db.boundedRolePool(t, opRole, minimalityMode), Audit: query.CoreGovernanceAuditAppender(auditStore), Instruments: inst}
	if err := mutation.MountRepositoryRetirements(mux, deps); err != nil {
		t.Fatalf("mount bounded retirement: %v", err)
	}
	return mux
}

// requireBoundedConnectorConflictAndResume proves #11949 against live
// PostgreSQL over a boundederr-wrapped pool: a different-key POST against an
// open tombstone answers 409 with the designed conflict detail, writes a
// repository_retire_refused audit event, and leaves the retirement funnel
// counter at 0 (conflict precedes acceptance), a same-key re-POST resumes
// and completes, and a NOWAIT scope-lock block resumes cleanly on retry.
func requireBoundedConnectorConflictAndResume(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole string) {
	t.Helper()
	inst, reader := meteredInstruments(t)
	full := boundedOpMux(t, db, db.createRole(t, grants), auditRole, inst)
	short := withoutUnit(grants, findUnit(t, grants, epochSequence, mutation.PrivilegeUsage, ""))
	shortMux := boundedOpMux(t, db, db.createRole(t, short), auditRole, inst)

	s := db.seedRetirement(t, "rb")
	seeded := db.seededCounts(t, s)
	key := "rb-key"

	before := db.auditReasons(t)
	requireReply(t, "bounded denied fence", postAdmin(shortMux, retirementsRoute, retireBody(key, s.name)), http.StatusInternalServerError)
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_accepted": 1, "repository_retire_refused": 1})
	requireNothingPurged(t, db, s, seeded)
	if got := db.retirementStage(t, s); got != "fence" {
		t.Fatalf("bounded denied fence left stage %q, want fence", got)
	}

	const wantConflictDetail = "repository retirement refused: a retirement is already open for this repository under a different idempotency key"
	before = db.auditReasons(t)
	refusedBefore := counterTotal(t, reader, retirementCounter, "outcome", "refused")
	conflict := requireReply(t, "bounded different key against open tombstone",
		postAdmin(full, retirementsRoute, retireBody(key+"-other", s.name)), http.StatusConflict)
	if gotDetail, _ := conflict.body["detail"].(string); gotDetail != wantConflictDetail {
		t.Fatalf("conflict detail = %q, want %q (raw: %s)", gotDetail, wantConflictDetail, conflict.raw)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_refused": 1})
	if got := counterTotal(t, reader, retirementCounter, "outcome", "refused"); got != refusedBefore {
		t.Fatalf("refused counter = %d, want %d (unmarked conflict keeps accepted == terminals funnel)", got, refusedBefore)
	}

	before = db.auditReasons(t)
	requireCompleted(t, "bounded same-key resume", postAdmin(full, retirementsRoute, retireBody(key, s.name)), true, s)
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_accepted": 1, "repository_retire_completed": 1})
	requireRetired(t, db, s)

	// Blocked-resume under bounded connector: fence sBlocked through bounded HTTP
	// (stopped at purge), confirm NOWAIT scope_lock_busy blocks purge while scope
	// row is locked, release the lock, then resume via bounded HTTP to 202.
	sBlocked := db.seedRetirement(t, "rblk")
	shortPurge := withoutUnit(grants, findUnit(t, grants, "content_files", mutation.PrivilegeDelete, ""))
	shortPurgeMux := boundedOpMux(t, db, db.createRole(t, shortPurge), auditRole, inst)
	requireReply(t, "bounded fence before block",
		postAdmin(shortPurgeMux, retirementsRoute, retireBody("rblk-key", sBlocked.name)), http.StatusInternalServerError)

	tx, err := db.admin.BeginTx(db.ctx, nil)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	if _, err := tx.ExecContext(db.ctx, `SELECT scope_id FROM ingestion_scopes WHERE scope_id = $1 FOR UPDATE`, sBlocked.scope); err != nil {
		_ = tx.Rollback()
		t.Fatalf("lock scope row: %v", err)
	}
	boundedPurgeHandle := storagepostgres.SQLDB{DB: db.boundedRolePool(t, db.createRole(t, grants), minimalityMode)}
	purgeRes, purgeErr := storagepostgres.NewRetirementPurger(boundedPurgeHandle, boundedPurgeHandle).PurgeRetired(
		db.ctx, storagepostgres.PurgeRequest{RepoIDs: []string{sBlocked.repo}},
	)
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback lock tx: %v", err)
	}
	if purgeErr != nil {
		t.Fatalf("bounded PurgeRetired under scope lock err = %v, want designed blocked exit", purgeErr)
	}
	if len(purgeRes.Blocked) != 1 || purgeRes.Blocked[0].Reason != storagepostgres.PurgeReasonScopeLockBusy {
		t.Fatalf("bounded PurgeRetired under scope lock = %+v, want scope_lock_busy", purgeRes)
	}
	requireCompleted(t, "bounded resume after block",
		postAdmin(full, retirementsRoute, retireBody("rblk-key", sBlocked.name)), true, sBlocked)
	requireRetired(t, db, sBlocked)
}
