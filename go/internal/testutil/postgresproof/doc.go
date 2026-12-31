// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package postgresproof creates isolated PostgreSQL databases for destructive
// live tests.
//
// OpenDisposableDatabase requires an explicit opt-in and a connection to the
// administrative postgres database. It creates a random database from template0
// with a public search path for one test,
// rejects application database DSNs before connecting, and force-drops only
// the generated database during cleanup.
//
// OpenDisposableBootstrapDatabase opens a disposable database the way
// OpenDisposableDatabase does and runs the caller's apply (usually the
// production bootstrap) on it before returning, so migrations with
// public-qualified SECURITY DEFINER bodies install into public. The caller
// passes the administrative DSN and the explicit opt-in; neither is derived.
//
// WithDatabase retargets a family DSN at another database (the postgres
// maintenance database for the administrative session, or a generated
// disposable database learned from current_database()) without
// string-splicing: every other setting carries over in the DSN's own form.
//
// OpenIsolatedSchema gives one test its own schema in the database its DSN
// names: it installs pg_trgm in public under TrigramExtensionLockKey, creates
// prefix_<unix nanos>, runs the caller's schema setup on a pool whose
// search_path puts that schema first, and drops it under a bounded 2-minute
// timeout when the test ends. It supports subset DDL as well as non-authority
// full-bootstrap callers that run postgres.ApplyBootstrap* under the test-only
// PublicOnly skip (which omits database-global #9299 authority migrations when
// current_schema() != "public" and logs each skip loudly). Callers that need
// #9299 authority tables or public-qualified SECURITY DEFINER bodies must use
// OpenDisposableBootstrapDatabase (or OpenBootstrapTemplateClone) against a
// disposable database's public schema instead. It does not validate the DSN or
// require an opt-in; the live-postgres-readiness runner checks the proof DSNs
// it passes.
//
// `OpenBootstrapTemplate` builds one template database per (proof server,
// flavour) per test process with the caller's apply and caches it, so
// `OpenBootstrapTemplateClone` can clone a fresh disposable database per
// caller instead of applying the bootstrap per test. The template is
// process-scoped and dropped by `DiscardBootstrapTemplates`, which the
// owning test package calls from `TestMain`. `OpenIsolatedBootstrapTemplate`
// is the isolated-flavour counterpart: the production bootstrap applied in
// a fixed-name schema first on the search path with pg_trgm in public, for
// callers that used to bootstrap a per-test schema in the shared database.
// DeferredPartitionProofDSN reads the DSN the deferred-partition and
// activation-obligation proofs share, or skips.
//
// ListSchemaObjects returns the sorted definition-level inventory of one
// schema, shared by the isolated-schema guards so their fingerprints cannot
// drift apart; FirstSchemaObjects caps a failure listing.
//
// WaitAllVisible vacuums one proof table until pg_class reports every heap
// page all-visible, bounded by VisibilityWaitTimeout, so a proof can require
// an index-only scan with Heap Fetches: 0. One VACUUM is not a guarantee. In
// CI (#12618) the plan matched a heap VACUUM could not mark all-visible;
// holding a same-database snapshot reproduces that locally, but the CI cause
// was not captured. The wait, and the report it fails with, let the next
// failure name its cause. VisibilityDiagnostics returns the same report for a
// failing assertion to log: the pg_class coverage and the possible horizon
// holders. WaitClearXmin waits until no other backend in the current database
// holds a backend_xmin snapshot and no autovacuum worker remains attached,
// failing loudly if the proof role lacks pg_read_all_stats or on timeout.
//
// RaisePoolForConcurrentClaimers sizes a proof pool so concurrent claim
// loops never serialize behind one connection: one pinned connection per
// claimer plus spare connections for seeding, assertions, and cleanup,
// kept idle at the same count; it returns the limit it set.
//
// OpenDisposableDatabase and OpenBootstrapTemplateClone accept OpenOption
// values that adjust the returned handle's connections; without one the DSN's
// pgx settings apply unchanged. WithClientReceiveBuffer wraps the handle's
// dialer, sets SO_RCVBUF on each TCP connection, and logs the requested size,
// the reported size, and net.core.rmem_max once per handle. A set or read-back
// error fails the dial. On Linux under -race a buffer capped by
// net.core.rmem_max fails the dial as well, naming the sysctl that raises it.
package postgresproof
