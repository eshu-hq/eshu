// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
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
// commits each tombstone before the fence runs, so a fence denial leaves
// the mark durable.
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
}

// requireStageDenials posts one request per stage denial over HTTP with a
// separate audit role and checks the answer, the audit rows and the durable
// state; then a correctly provisioned same-key re-post resumes the open
// tombstone (or, before any tombstone, fences afresh) to retiring. The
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
			requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_accepted": 1, "repository_retire_retiring": 1})
			requireRetired(t, db, s)
		})
	}
}

// requireConcurrentRetirement posts one key six times at once: no
// permission error and no deadlock may occur, every 202 names retiring,
// and the posts converge to one open fenced tombstone with nothing purged.
// A final same-key re-post then answers 202 retiring.
func requireConcurrentRetirement(t *testing.T, db *liveDatabase, grants []mutation.Grant) {
	t.Helper()
	s := db.seedRetirement(t, "rc")
	before := db.seededCounts(t, s)
	recorder := &sqlStateRecorder{}
	mux := tracedOpMux(t, db, mutation.MountRepositoryRetirements, db.createRole(t, grants), recorder)
	classes := map[string]int{}
	for _, r := range concurrentPosts(mux, retirementsRoute, retireBody("rc-key", s.name), 6) {
		class := http.StatusText(r.code)
		switch r.code {
		case http.StatusAccepted:
			class = retirementOutcomes(r)[s.repo]
			if class != "retiring" {
				t.Fatalf("concurrent post answered 202 with outcome %q: %s", class, r.raw)
			}
		case http.StatusConflict, http.StatusBadRequest, http.StatusInternalServerError:
		default:
			t.Fatalf("concurrent post answered %d: %s", r.code, r.raw)
		}
		classes[class]++
	}
	t.Logf("concurrent reply classes: %v", classes)
	if recorder.seen(sqlStateDenied, sqlStateDeadlock) {
		t.Fatalf("a concurrent post hit a permission error or a deadlock: %v", recorder.states)
	}
	if classes["retiring"] == 0 {
		t.Fatalf("no concurrent post reached retiring: %v", classes)
	}
	requireCompleted(t, "converge same key", postAdmin(mux, retirementsRoute, retireBody("rc-key", s.name)), true, s)
	requireFencedRetiring(t, db, s, before)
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
// counter at 0 (conflict precedes acceptance), and a same-key re-POST resumes
// to retiring.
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
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_accepted": 1, "repository_retire_retiring": 1})
	requireRetired(t, db, s)
}
