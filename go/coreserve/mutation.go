// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// Admin mutation surface (v0.3.0, widened in v0.4.0 and v0.5.0): the
// per-operation mount inputs, the least-privilege manifest types, and the
// operation registry over internal/core/admin/mutation. Identity aliases
// only. Naming rule: core X is AdminMutation<X>, and core Mount<X> is
// MountAdmin<X>.
type (
	// AdminMutationDeps carries what one admin mutation mount needs. Every
	// field is optional. DB is the operation's own writer pool, connected
	// as a role that holds the operation's manifest; a nil DB still mounts
	// the route, and each mount's godoc names the 503 a shared principal
	// then gets. Audit must be a literal nil or a working appender built
	// with NewGovernanceAuditAppender over NewGovernanceAuditStore: nil
	// turns audit off, and a typed-nil pointer panics at request time.
	// MountAdminRefinalize ignores Audit. Instruments carries core's
	// existing counters to the host's meter provider; build it with
	// NewInstruments.
	AdminMutationDeps = mutation.Deps
	// AdminMutationGrant is one privilege on one database object, the
	// unit a least-privilege role is built from. Its Statement method
	// renders the row as one GRANT statement to a role and runs no SQL. A
	// table row names its columns, except a DELETE row, which names none
	// and renders a table-level GRANT DELETE; Statement refuses a DELETE
	// row with columns and a column privilege without them. Render every
	// row through Statement; do not assume a table row has columns.
	// RetiredBy names the migration whose application makes the row
	// unnecessary; the row still renders.
	AdminMutationGrant = mutation.Grant
	// AdminMutationPrivilege is the PostgreSQL privilege keyword a grant
	// row carries.
	AdminMutationPrivilege = mutation.Privilege
	// AdminMutationObjectKind is the kind of object a grant row targets.
	AdminMutationObjectKind = mutation.ObjectKind
	// AdminMutationOperation describes one admin mutation route (ID,
	// Method, Path, Audits) and the complete grant manifest of its writer
	// role.
	AdminMutationOperation = mutation.Operation
	// AdminMutationOperationID names one admin mutation operation. Each
	// value equals the eshu-api operation name, so one string keys the
	// host's pool configuration and the manifest.
	AdminMutationOperationID = mutation.OperationID
)

// AdminMutationPrivilege values the current manifests use. USAGE is
// schema-level, SELECT, INSERT and UPDATE are column-level, and DELETE is
// table-level.
const (
	// AdminMutationPrivilegeUsage is schema USAGE.
	AdminMutationPrivilegeUsage = mutation.PrivilegeUsage
	// AdminMutationPrivilegeSelect is column-level SELECT.
	AdminMutationPrivilegeSelect = mutation.PrivilegeSelect
	// AdminMutationPrivilegeInsert is column-level INSERT.
	AdminMutationPrivilegeInsert = mutation.PrivilegeInsert
	// AdminMutationPrivilegeUpdate is column-level UPDATE.
	AdminMutationPrivilegeUpdate = mutation.PrivilegeUpdate
	// AdminMutationPrivilegeDelete is table-level DELETE (v0.4.0), the one
	// privilege PostgreSQL has no column form of. A DELETE row names no
	// columns. Only the refinalize, recover_generations and
	// repository_retirements (v0.5.0) manifests carry it.
	AdminMutationPrivilegeDelete = mutation.PrivilegeDelete
	// AdminMutationPrivilegeExecute is function EXECUTE (v0.8.0), the one
	// privilege a function row grants and the only privilege it applies
	// to. Only the CodeContentReadGrants manifest carries it.
	AdminMutationPrivilegeExecute = mutation.PrivilegeExecute
)

// AdminMutationObjectKind values a grant row may target.
const (
	// AdminMutationObjectSchema targets a schema; the row names no table
	// and no columns.
	AdminMutationObjectSchema = mutation.ObjectSchema
	// AdminMutationObjectTable targets a table and names its columns,
	// except in a DELETE row, which names none.
	AdminMutationObjectTable = mutation.ObjectTable
	// AdminMutationObjectSequence targets a sequence (v0.5.0); the row
	// carries the sequence name in Table, grants only USAGE, and names no
	// columns.
	AdminMutationObjectSequence = mutation.ObjectSequence
	// AdminMutationObjectFunction targets one function signature (v0.8.0);
	// the row carries the function name in Table, grants only EXECUTE,
	// and carries the argument type names in Columns, in order (empty for
	// a zero-argument function). Only the CodeContentReadGrants manifest
	// carries it.
	AdminMutationObjectFunction = mutation.ObjectFunction
)

// AdminMutationOperationID values, in registry order.
const (
	// AdminMutationWorkflowRetireUnclaimed is the never-claimed workflow
	// work item retirement (eshu-hq/eshu-api#336), POST
	// /api/v0/admin/workflow-retire-unclaimed.
	AdminMutationWorkflowRetireUnclaimed = mutation.WorkflowRetireUnclaimed
	// AdminMutationCollectorFailuresAcknowledge is the operator
	// acknowledgement of a collector terminal failure
	// (eshu-hq/eshu-api#320), POST
	// /api/v0/admin/collector-failures/acknowledge.
	AdminMutationCollectorFailuresAcknowledge = mutation.CollectorFailuresAcknowledge
	// AdminMutationReplay is the terminal fact work item replay
	// (eshu-hq/eshu-api#331), POST /api/v0/admin/replay.
	AdminMutationReplay = mutation.Replay
	// AdminMutationReopen is the completed reducer and shared-projection
	// work reopen (eshu-hq/eshu-api#330), POST /api/v0/admin/reopen.
	AdminMutationReopen = mutation.Reopen
	// AdminMutationRefinalize is the scope projection re-enqueue and
	// rebuild reset (eshu-hq/eshu-api#328), POST /api/v0/admin/refinalize
	// (v0.4.0).
	AdminMutationRefinalize = mutation.Refinalize
	// AdminMutationRecoverGenerations is the wedged-generation recovery
	// (eshu-hq/eshu-api#327), POST /api/v0/admin/recover-generations
	// (v0.4.0).
	AdminMutationRecoverGenerations = mutation.RecoverGenerations
	// AdminMutationBackfill is the operator backfill request
	// (eshu-hq/eshu-api#318), POST /api/v0/admin/backfill (v0.4.0).
	AdminMutationBackfill = mutation.Backfill
	// AdminMutationDeadLetter is the terminal fact work item dead-letter
	// (eshu-hq/eshu-api#323), POST /api/v0/admin/dead-letter (v0.4.0).
	AdminMutationDeadLetter = mutation.DeadLetter
	// AdminMutationSkip is the repository work item skip
	// (eshu-hq/eshu-api#334), POST /api/v0/admin/skip (v0.4.0).
	AdminMutationSkip = mutation.Skip
	// AdminMutationReindex is the fleet and repository reindex request
	// (eshu-hq/eshu-api#329), POST /api/v0/admin/reindex (v0.4.0).
	AdminMutationReindex = mutation.Reindex
	// AdminMutationRepositoryRetirements is the operator repository
	// retirement purge (eshu-hq/eshu-api#333), POST
	// /api/v0/admin/repository-retirements (v0.5.0). The tombstone is its
	// own idempotency record: the manifest holds no admin_replay_requests
	// row, and a re-POST with the same idempotency_key resumes the open
	// tombstone.
	AdminMutationRepositoryRetirements = mutation.RepositoryRetirements
	// AdminMutationScopeRetirements is the operator standalone
	// non-repository collector scope retirement (eshu-hq/eshu#12770),
	// POST /api/v0/admin/scope-retirements (v0.9.24). The tombstone is
	// its own idempotency record: a re-POST with the same
	// idempotency_key resumes the open tombstone.
	AdminMutationScopeRetirements = mutation.ScopeRetirements
	// AdminMutationNVDBaselineTripClose is the operator close route for
	// the durable NVD baseline trip latch (eshu-hq/eshu#11135), POST
	// /api/v0/admin/nvd-baseline-trip/close (v0.9.26). Close uses the
	// latch's revision compare-and-swap rather than
	// admin_replay_requests.
	AdminMutationNVDBaselineTripClose = mutation.NVDBaselineTripClose
)

// AdminMutationOperations returns every admin mutation operation whose
// manifest has a live least-privilege proof, in stable order. v0.9.26 lists
// thirteen rows: AdminMutationWorkflowRetireUnclaimed,
// AdminMutationCollectorFailuresAcknowledge, AdminMutationReplay,
// AdminMutationReopen, AdminMutationRefinalize,
// AdminMutationRecoverGenerations, AdminMutationBackfill,
// AdminMutationDeadLetter, AdminMutationSkip, AdminMutationReindex,
// AdminMutationRepositoryRetirements, AdminMutationScopeRetirements, and
// AdminMutationNVDBaselineTripClose, in that order, which is the eshu-api
// adminwrite order. Every row but AdminMutationRefinalize audits. The result
// is a deep copy.
func AdminMutationOperations() []AdminMutationOperation {
	return mutation.Operations()
}

// GovernanceAuditAppendGrants returns the manifest of the governance audit
// role, which is separate from every operation role: the pool behind
// NewGovernanceAuditStore connects as it. Add AdminMutationSchemaProbeGrants
// to probe that role. The result is a deep copy.
func GovernanceAuditAppendGrants() []AdminMutationGrant {
	return mutation.AuditAppendGrants()
}

// MountAdminWorkflowRetireUnclaimed registers core's own POST
// /api/v0/admin/workflow-retire-unclaimed route on mux, behind core's
// shared-principal guard and backed by core's Postgres admin store over
// deps.DB. It adds no SQL, auth, or telemetry of its own.
//
// The guard answers 503 when the request context carries no auth context
// (the host did not wire authentication) and 403 for any principal other
// than the shared admin principal, which a host sets with
// ContextWithSharedAuthContext after it authenticates the shared token. A
// nil mux is an error and registers nothing. Mounting twice on one mux
// panics in http.ServeMux.
func MountAdminWorkflowRetireUnclaimed(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountWorkflowRetireUnclaimed(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminCollectorFailuresAcknowledge registers core's own POST
// /api/v0/admin/collector-failures/acknowledge route on mux, behind core's
// shared-principal guard. Core builds the projected acknowledgement store
// and the idempotency ledger over deps.DB, as one role, so the role never
// reads collector_instances.configuration. The two acknowledgement reads
// are not mounted; see NewCollectorFailureReader. It adds no SQL, auth, or
// telemetry of its own.
//
// The guard answers as for MountAdminWorkflowRetireUnclaimed. A nil
// deps.DB still mounts the route, and a shared principal then gets 503
// "collector terminal failure acknowledgement is not configured". A nil
// mux is an error and registers nothing. Mounting twice on one mux panics
// in http.ServeMux.
func MountAdminCollectorFailuresAcknowledge(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountCollectorFailuresAcknowledge(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminReplay registers core's own POST /api/v0/admin/replay route on
// mux, behind core's shared-principal guard and backed by core's Postgres
// admin store over deps.DB. deps.Instruments reaches the handler and the
// store, as in core. It adds no SQL, auth, or telemetry of its own.
//
// Replay shares the admin_replay_requests idempotency ledger with reopen,
// recover-generations, and every keyed backfill, dead-letter, skip and
// reindex request: a key one of them used answers 409 on another. The guard
// answers as for MountAdminWorkflowRetireUnclaimed. A nil deps.DB still
// mounts the route, and a shared principal then gets 503 "admin store not
// configured". A nil mux is an error and registers nothing. Mounting twice
// on one mux panics in http.ServeMux.
func MountAdminReplay(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountReplay(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminReopen registers core's own POST /api/v0/admin/reopen route on
// mux, behind core's shared-principal guard and backed by core's Postgres
// admin store over deps.DB. deps.Instruments reaches the handler and the
// store, as in core. It adds no SQL, auth, or telemetry of its own.
//
// Reopen shares the admin_replay_requests idempotency ledger with replay.
// The guard and the nil-DB and nil-mux answers are those of
// MountAdminReplay. Mounting twice on one mux panics in http.ServeMux.
func MountAdminReopen(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountReopen(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminRefinalize registers core's own POST /api/v0/admin/refinalize
// route on mux, behind core's shared-principal guard and backed by core's
// recovery port over deps.DB. deps.Instruments reaches the handler and the
// store, as in core. The handler appends no audit event, so deps.Audit is
// ignored. It adds no SQL, auth, or telemetry of its own.
//
// The guard answers as for MountAdminWorkflowRetireUnclaimed. Core validates
// the body first: a body without scope_ids answers 400. A nil deps.DB still
// mounts the route, and a shared principal with a valid body then gets 503
// "recovery handler not configured". Core logs each completed run to
// slog.Default, at WARN when it skipped a scope or re-enqueued one through a
// delta generation. A nil mux is an error and registers nothing. Mounting
// twice on one mux panics in http.ServeMux.
func MountAdminRefinalize(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountRefinalize(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminRecoverGenerations registers core's own POST
// /api/v0/admin/recover-generations route on mux, behind core's
// shared-principal guard and backed by core's recovery port and Postgres
// admin store, both over deps.DB. deps.Audit and deps.Instruments reach the
// handler and the stores, as in core. It adds no SQL, auth, or telemetry of
// its own.
//
// The handler claims the body idempotency_key on the admin_replay_requests
// ledger it shares with replay, reopen, and every keyed backfill,
// dead-letter, skip and reindex request, so a key one of them used answers
// 409. The guard answers as for MountAdminWorkflowRetireUnclaimed. A nil
// deps.DB still mounts the route, and a shared principal then gets 503
// "recovery handler not configured". Core logs each completed run to
// slog.Default, at WARN when it skipped a scope or re-enqueued one through a
// delta generation. A nil mux is an error and registers nothing. Mounting
// twice on one mux panics in http.ServeMux.
func MountAdminRecoverGenerations(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountRecoverGenerations(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminBackfill registers core's own POST /api/v0/admin/backfill route
// on mux, behind core's shared-principal guard and backed by core's Postgres
// admin store over deps.DB. The handler records one fact_backfill_requests
// row per accepted request; a same-key retry answers the recorded row. It adds no SQL, auth, or telemetry of its own.
//
// With the optional Idempotency-Key header the handler claims the key on the
// shared admin_replay_requests ledger first, so a key another ledger
// operation used answers 409. The guard answers as for
// MountAdminWorkflowRetireUnclaimed. A nil deps.DB still mounts the route,
// and a shared principal then gets 503 "admin store not configured". A nil
// mux is an error and registers nothing. Mounting twice on one mux panics in
// http.ServeMux.
func MountAdminBackfill(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountBackfill(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminDeadLetter registers core's own POST /api/v0/admin/dead-letter
// route on mux, behind core's shared-principal guard and backed by core's
// Postgres admin store over deps.DB. It adds no SQL, auth, or telemetry of
// its own.
//
// The optional Idempotency-Key header shares the admin_replay_requests
// ledger, as for MountAdminBackfill. The guard and the nil-DB answers are those
// of MountAdminBackfill, and a nil mux is refused with core's error. Mounting
// twice on one mux panics in http.ServeMux.
func MountAdminDeadLetter(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountDeadLetter(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminSkip registers core's own POST /api/v0/admin/skip route on mux,
// behind core's shared-principal guard and backed by core's Postgres admin
// store over deps.DB. It adds no SQL, auth, or telemetry of its own.
//
// With the optional Idempotency-Key header the handler resolves the selector
// first, so an ambiguous selector leaves the key unconsumed, then claims the
// key on the shared admin_replay_requests ledger. The guard and the nil-DB
// answers are those of MountAdminBackfill, and a nil mux is refused with
// core's error. Mounting twice on one mux panics in http.ServeMux.
func MountAdminSkip(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountSkip(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminReindex registers core's own POST /api/v0/admin/reindex route on
// mux, behind core's shared-principal guard, with the fleet reindexer, the
// repository catalog matcher, the per-repository reindexer, and the Postgres
// admin store core builds, all over deps.DB. It adds no SQL, auth, or
// telemetry of its own, and does not mount the reindex progress read.
//
// Core decodes the body strictly: an unknown field answers 400. The optional
// Idempotency-Key header shares the admin_replay_requests ledger, as for
// MountAdminBackfill. The guard answers as for
// MountAdminWorkflowRetireUnclaimed. A nil deps.DB still mounts the route: a
// workspace request then answers 503 "reindex handler not configured" and a
// repository request "repository reindex handler not configured", after core
// validates the body. A nil mux is an error and registers nothing. Mounting
// twice on one mux panics in http.ServeMux.
func MountAdminReindex(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountReindex(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminRepositoryRetirements registers core's own POST
// /api/v0/admin/repository-retirements route on mux, behind core's
// shared-principal guard and backed by the handler core itself builds over
// deps.DB: the repository catalog matcher, the tombstone mark, the phase-1
// fence and the per-repository purge. deps.Audit receives the
// admin_retirement_action events and deps.Instruments the trigger outcome
// counter, as in core. It adds no SQL, auth, or telemetry of its own, and
// no fence or purge budget: core's defaults apply.
//
// The route runs several transactions: the mark commits each tombstone on
// its own, the fence commits in one transaction, and the purge commits one
// transaction per repository. A step that fails leaves the earlier steps
// durable, and a re-POST with the same idempotency_key resumes the open
// tombstone instead of starting over.
//
// The guard answers as for MountAdminWorkflowRetireUnclaimed. A nil deps.DB
// still mounts the route, which then answers core's 503 "repository
// retirement handler not configured" before it reads the body. A nil mux is
// an error and registers nothing. Mounting twice on one mux, or on a mux
// that also carries core's full admin Mount, panics in http.ServeMux.
func MountAdminRepositoryRetirements(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountRepositoryRetirements(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}

// MountAdminScopeRetirements registers core's own POST
// /api/v0/admin/scope-retirements and GET
// /api/v0/admin/scope-retirements/{id} routes on mux, behind core's
// shared-principal guard and backed by the handler core itself builds
// over deps.DB. deps.Audit receives the scope retirement audit events,
// as in core. It adds no SQL, auth, or telemetry of its own.
//
// The API process never writes to the graph: a dry-run preview answers
// Postgres counts, and a confirmed (dry_run=false) request marks and
// fences tombstones in Postgres for the reducer lease runner to retract
// and purge asynchronously, so AdminMutationDeps carries no graph
// handle.
//
// The guard answers as for MountAdminWorkflowRetireUnclaimed. A nil
// deps.DB still mounts the routes, which then answer core's 503
// "scope retirement handler not configured" before they read the body.
// A nil mux is an error and registers nothing. Mounting twice on one
// mux, or on a mux that also carries core's full admin Mount, panics in
// http.ServeMux.
func MountAdminScopeRetirements(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountScopeRetirements(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged (#13073).
}

// MountAdminNVDBaselineTripClose registers core's own POST
// /api/v0/admin/nvd-baseline-trip/close route on mux, behind core's
// shared-principal guard and backed by core's Postgres admin store over
// deps.DB. The handler enforces the six-quiet-hour re-enable gate,
// persists the cleared latch via compare-and-swap on revision, records
// governance audit events through deps.Audit, and emits the closed /
// close_refused transition counter through deps.Instruments. It adds no
// SQL, auth, or telemetry of its own.
//
// The guard answers as for MountAdminWorkflowRetireUnclaimed. A nil
// deps.DB still mounts the route, which then answers core's 503
// "admin store not configured" before it reads the body. A nil mux is
// an error and registers nothing. Mounting twice on one mux, or on a
// mux that also carries core's full admin Mount, panics in
// http.ServeMux.
func MountAdminNVDBaselineTripClose(mux *http.ServeMux, deps AdminMutationDeps) error {
	return mutation.MountNVDBaselineTripClose(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged (#11135).
}
