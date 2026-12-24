// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package mutation owns the per-operation mounts and least-privilege grant
// manifests for admin mutations served outside core-api (eshu-hq/eshu#11666).
// A host such as the eshu-api satellite mounts one operation at a time over
// that operation's own writer pool, and builds the pool's PostgreSQL role
// from the operation's manifest.
//
// Operations returns every operation whose manifest has a live
// least-privilege proof, and nothing else. Today that is
// WorkflowRetireUnclaimed, mounted by MountWorkflowRetireUnclaimed;
// CollectorFailuresAcknowledge, mounted by
// MountCollectorFailuresAcknowledge; Replay, mounted by MountReplay;
// Reopen, mounted by MountReopen; Refinalize, mounted by MountRefinalize;
// RecoverGenerations, mounted by MountRecoverGenerations; Backfill, mounted
// by MountBackfill; DeadLetter, mounted by MountDeadLetter; Skip, mounted by
// MountSkip; Reindex, mounted by MountReindex; RepositoryRetirements,
// mounted by MountRepositoryRetirements; ScopeRetirements, mounted by
// MountScopeRetirements; and NVDBaselineTripClose, mounted by
// MountNVDBaselineTripClose. Replay, Reopen and
// RecoverGenerations claim the mandatory body idempotency_key on the shared
// admin_replay_requests ledger. Backfill, DeadLetter, Skip and Reindex take
// an optional Idempotency-Key header and claim it on the same ledger only
// when a request sends it. All seven manifests carry the ledger rows, and a
// key one request used answers 409 on any other. Refinalize and
// RecoverGenerations run core's one refinalize transaction; Refinalize
// claims no key and appends no audit event. RepositoryRetirements holds no
// ledger row: its mandatory body idempotency_key keys core's
// repository_retirements tombstone, and the route commits the mark, the
// fence and one purge per repository in separate transactions, so a later
// failure leaves the earlier steps durable for a same-key re-post to resume.
// That manifest needs PostgreSQL 18 or later: its scope delete cascades into
// fact_records, whose SECURITY INVOKER AFTER DELETE trigger fires as the
// table owner only from PostgreSQL 18, and before 18 the role would also
// need rows on package_manifest_consumption_key_dirty_scopes that ProbeSchema
// cannot detect missing. ScopeRetirements also holds no ledger row and no
// DELETE grant: its dry-run preview reads Postgres counts, confirmed requests
// mark and fence scope_retirements tombstones, and the reducer performs
// retraction and purge asynchronously. NVDBaselineTripClose holds no ledger
// row, no INSERT grant, and no DELETE grant: it reads
// vulnerability_nvd_baseline_trip_latches and closes an eligible open trip via
// a revision-and-time guarded UPDATE (absent or shut rows answer
// nothing_to_close without writing).
// AuditAppendGrants is the manifest of the separate audit role that appends
// governance audit events; no operation role holds anything on the audit
// table, and the audit role holds nothing else except SchemaProbeGrants.
//
// The acknowledge mount and NewCollectorFailureReader, the read-only store
// of the two collector-failure reads, both use
// storage/postgres.NewProjectedTerminalFailureAckStore, which takes each
// instance's window and hosted flag from the migration 367 projection, so
// neither role reads collector_instances.configuration. An enabled instance
// whose projection is not current fails closed with a 500. The acknowledge
// role can read the reason and actor_id_hash it writes, because the upsert's
// ON CONFLICT DO UPDATE reads every EXCLUDED column; the reader role, whose
// manifest is CollectorFailureReadGrants, cannot read actor_id_hash.
//
// A Grant is one privilege on one object. Table rows are column-level and
// must name columns, except a PrivilegeDelete row, which must name none
// because PostgreSQL grants DELETE only on a whole table; schema rows grant
// USAGE only, and so do ObjectSequence rows, which a trigger's nextval needs.
// ObjectFunction rows grant EXECUTE only, carry the argument type names, and
// name no Trigger; no operation manifest carries one yet, the kind exists so
// a reader manifest can name the SQL function its statements call.
// Core's refinalize and the retirement fence lock target fact_work_items rows
// with ordered FOR NO KEY UPDATE row locks (#12919), which require only the
// existing column SELECT and UPDATE privileges rather than a table-level lock.
// Grant.Statement renders a
// row as GRANT text with quoted identifiers. The package runs no GRANT, no
// DDL and no write, and creates no role: the host's role provisioning
// applies the statements. Its only SQL is the schema probe's small set of
// fixed read-only statements.
//
// A manifest covers more than the operation's own statements. PostgreSQL
// checks privileges for SECURITY INVOKER trigger functions as the calling
// role, so every INSERT or UPDATE trigger on a table the operation writes
// adds the rows its body needs, and so does every DELETE trigger on a table
// it deletes from; Grant.Trigger names that trigger. A write
// trigger that needs no privilege carries no row: a SECURITY DEFINER
// function, an UPDATE OF list the manifest cannot update, a WHEN clause the
// operation cannot satisfy, or a body that only assigns NEW. The live proof
// checks each such claim against the catalog. A generic plan of a
// trigger expression keeps subqueries a custom plan folds away, so some rows
// are needed only once plan_cache_mode reaches a generic plan. The manifest
// carries those rows, and the live proof checks necessity under
// force_generic_plan.
//
// Grant.RetiredBy names the migration file whose application makes a row
// unnecessary. The row stays and renders unchanged, because a host whose
// database has not applied the migration still needs it. On a database that
// has applied it, the live proof requires the operation to succeed without
// the row.
//
// Mounts compose core's admin handler and guard unchanged. A nil mux is an
// error. A nil Deps.DB still mounts the route, which then answers 503 to a
// shared principal ("admin store not configured", "recovery handler not
// configured" on the two refinalize routes, and "reindex handler not
// configured" or "repository reindex handler not configured" on the reindex
// route, after core validates the body, and "repository retirement handler
// not configured" before the body is read); a missing or non-shared auth
// context is refused by the
// guard before any SQL or audit append. A nil Deps.Audit turns audit off, as
// in core; a typed-nil appender pointer panics at request time. A missing
// grant at request time surfaces as core's 500. The retire then changes no
// row and appends no audit event; what an acknowledgement leaves depends on
// the failed stage (README.md). Mounting one route twice on a mux panics in
// http.ServeMux. Statements name tables unqualified, so every pool keeps
// search_path at public.
//
// ProbeSchema is the boot-time schema gate. Run as an operation's own
// writer role with that operation's manifest, it reports whether the
// database fits: every schema, table, column and column type the rows name
// matches the expected shape generated from a bootstrapped schema
// (shapes_generated.go), the role holds every privilege the rows grant
// plus SchemaProbeGrants, each table an INSERT row names accepts an insert
// of only those columns, and the migration ledger holds every migration
// the library embeds. It runs in one read-only, repeatable-read
// transaction that it rolls back, uses only the OID forms of
// has_schema_privilege, has_column_privilege, has_table_privilege (for
// DELETE rows), has_sequence_privilege (for sequence rows, in a statement
// that runs only when a row names a sequence) and has_function_privilege
// (for function rows, keyed by to_regprocedure once per named signature),
// and reads the ledger only when the catalog shows the role can.
// SchemaReport.Verdict is SchemaIncompatible for any missing or wrong
// object, privilege, or embedded migration (only ledger variants "full" and
// "deferred" satisfy applied receipts), or any explicit incompatible_floor
// marker row naming a path the library does not embed; SchemaUnknown when an
// embedded migration's recorded full checksum differs or a ledger row carries
// an unrecognized variant outside {"full", "deferred", "incompatible_floor"};
// and SchemaCompatible otherwise (newer additive migrations applied under
// "full" or "deferred" beyond the embedded floor remain compatible). Unknown
// is not fatal here; the host chooses its policy. Breaking DDL that omits an
// incompatible_floor marker without altering probed shapes or variants relies
// on expand-and-contract migration discipline and is not mechanically
// detectable from the ledger alone. Every probed role, the audit role
// included, holds SchemaProbeGrants on top of its manifest.
//
// No-observability-change: the package adds no metric, span, or log key.
// ProbeSchema logs nothing and returns its report as data.
// The stores' existing counters and log lines (the retire counter, the
// acknowledgement outcome counter, the reducer requeue counter, the
// recovery delta-active counter) and the handlers' superseded-generation
// fence, recovery skipped-scope, and NVD baseline trip transition counters,
// and the retirement trigger's outcome counter, reach the host through
// Deps.Instruments.
package mutation
