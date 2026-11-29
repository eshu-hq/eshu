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
// WorkflowRetireUnclaimed, mounted by MountWorkflowRetireUnclaimed.
// AuditAppendGrants is the manifest of the separate audit role that appends
// governance audit events; no operation role holds anything on the audit
// table, and the audit role holds nothing else.
//
// A Grant is one privilege on one object. Table rows are column-level and
// must name columns; schema rows grant USAGE only. Grant.Statement renders a
// row as GRANT text with quoted identifiers. The package runs no GRANT,
// creates no role, and executes no SQL of its own: the host's role
// provisioning applies the statements.
//
// A manifest covers more than the operation's own statements. PostgreSQL
// checks privileges for SECURITY INVOKER trigger functions as the calling
// role, so every UPDATE trigger on a table the operation updates adds the
// rows its body needs; Grant.Trigger names that trigger. A generic plan of a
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
// shared principal; a missing or non-shared auth context is refused by the
// guard before any SQL or audit append. A nil Deps.Audit turns audit off, as
// in core; a typed-nil appender pointer panics at request time. A missing
// grant at request time surfaces as core's 500 with no row changed and no
// audit event. Mounting one route twice on a mux panics in http.ServeMux.
//
// No-observability-change: the package adds no metric, span, or log key.
// The store's existing retire counter and log line reach the host through
// Deps.Instruments.
package mutation
