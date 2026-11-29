// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package coreserve is the versioned shared auth serving library
// (eshu-hq/eshu#11618): the serving seam of package query
// (CoreServeDeps, CoreAuthWiring, NewCoreServeMux) re-exported under
// module github.com/eshu-hq/eshu/go/coreserve so exactly one binary
// computes a given auth family while eshu-api and core-api converge on
// the same pinned implementation during the transition.
//
// Every exported name is a type alias (identity-preserving, no conversion
// layer, no copied query tree), a constant re-declared from core, a
// one-line forwarder, or, for ErrAdminMutationSchemaProbeInput, core's own
// sentinel error value re-declared by identity, with no logic of its own:
// fixture Store implementations written against this package satisfy the
// underlying query interfaces directly. NewCoreServeMux delegates to
// query.NewCoreServeMux; this package adds no middleware, no routes, and
// no runtime path of its own. The four admin mutation mounts
// (MountAdminWorkflowRetireUnclaimed, MountAdminCollectorFailuresAcknowledge,
// MountAdminReplay, MountAdminReopen) each register core's own route on the
// caller's mux.
//
// The surface splits across nine files: coreserve.go carries the serving
// seam (CoreServeDeps, CoreAuthWiring, NewCoreServeMux), types.go carries
// the provider, field, and value-type aliases an external binary needs to
// populate the seam without importing package query (v0.2.0 adds AuthMode
// and its constants for AuthContext.Mode), handlers.go carries
// the auth-family handler aliases naming every CoreAuthWiring field,
// cookie.go (v0.2.0) carries the cookie-secure constants and
// ValidateCookieSecureMode, and auth.go (v0.2.0) carries the builders that let an external binary mount
// the authed routes without forking handlers: BuildAuthWiring,
// BuildScopedTokenAuth, NewBrowserSessionResolver, NewOIDCRateLimiter,
// LoadAuthBootstrapMode, NewGovernanceAuditStore,
// NewGovernanceAuditAppender, NewInstruments, and GovernanceStatusConfigFromEnv. The builders forward to
// go/internal/core/auth, the one implementation core-api also runs.
// postgres.go (v0.3.0) carries NewBoundedConnector, a one-line forwarder
// over core's bounded Postgres connector (internal/storage/postgres/boundederr),
// the same wrapper core's writer pool uses: inner must yield pgx stdlib
// connections, a nil logger uses slog.Default, and the driver error stays
// behind Unwrap while the caller sees one fixed text per failure class.
// The caller owns DSN parsing and pool sizing.
//
// Admin mutation surface (v0.3.0, tag pending): mutation.go carries the
// per-operation mount inputs and manifests over
// go/internal/core/admin/mutation (AdminMutationDeps, AdminMutationGrant,
// AdminMutationPrivilege, AdminMutationObjectKind, AdminMutationOperation,
// AdminMutationOperationID and their constants, AdminMutationOperations,
// GovernanceAuditAppendGrants) and the four operations in registry order:
// AdminMutationWorkflowRetireUnclaimed with
// MountAdminWorkflowRetireUnclaimed (eshu-hq/eshu-api#336),
// AdminMutationCollectorFailuresAcknowledge with
// MountAdminCollectorFailuresAcknowledge (#320), AdminMutationReplay with
// MountAdminReplay (#331), and AdminMutationReopen with MountAdminReopen
// (#330). reader.go carries NewCollectorFailureReader, the read-only store
// behind the two collector-failure reads (#321, #322), and
// CollectorFailureReadGrants, its role's manifest; the store carries core's
// bounded failure-class vocabulary, so a host keeps no copy of it. probe.go
// carries the read-only schema probe (ProbeAdminMutationSchema,
// AdminMutationSchemaProbeGrants, AdminMutationSchemaReport,
// AdminMutationSchemaFinding, AdminMutationSchemaVerdict,
// AdminMutationSchemaFindingKind and their constants, and
// ErrAdminMutationSchemaProbeInput). auth.go adds
// ContextWithSharedAuthContext and AuthContextFromContext. A host builds
// AdminMutationDeps from this package alone: DB through NewBoundedConnector,
// Audit through NewGovernanceAuditAppender over NewGovernanceAuditStore,
// and Instruments through NewInstruments.
//
// Roles and pools: each mount takes that operation's own pool, connected as
// a role holding that operation's manifest; the reader and the audit
// appender each take their own role's pool too. Every pool keeps
// search_path at public. Run ProbeAdminMutationSchema at boot for each role
// with its manifest: a misprovisioned role can fail after a durable write
// and leave its idempotency key in progress, so a retry answers 409. Replay
// and reopen share the admin_replay_requests idempotency ledger, so a key
// one of them used answers 409 on the other. The host owns any standby
// check for the reader.
//
// Shared principal: ContextWithSharedAuthContext grants the all-scope
// shared admin principal and checks nothing itself. The host must
// authenticate the shared token before it calls it, or the admin routes
// the guard protects are open. ContextWithAuthContext stays unexported, so
// a host cannot inject an arbitrary principal.
//
// Probe and pin: ProbeAdminMutationSchema compares the database with the
// migrations embedded at the pinned parent commit. A database bootstrapped
// by a newer core probes unknown, and one behind the pin probes
// incompatible.
//
// Governance posture: consumers must derive CoreServeDeps.Governance from
// GovernanceStatusConfigFromEnv, as core-api does, and not leave it zero. The
// zero value selects the permissive all-scope admission policy, so a binary
// that omits it admits tenant-bound all-scope bearers in a multi-tenant mode
// where core-api refuses them.
//
// Secret boundary: no secretcrypto type appears in the exported surface.
// The provider-config keyring is resolved inside go/internal/core/auth
// from AuthWiringDeps.Getenv (the module links secretcrypto
// transitively). An unset or malformed DEK fails BuildAuthWiring, the
// same startup failure core-api has.
//
// Surface limits: component.Policy, status.AnswerNarrationStatus,
// APIRouter, and the ExtraMounts hook are deliberately NOT re-exported.
// External callers leave ComponentPolicy, NarrationPosture, and
// ExtraMounts zero (nil/empty), which the underlying mux already treats
// as safe no-op defaults. The first-admin seed, the OIDC session refresh
// worker, and every bootstrap or migration function are not exported
// either: exactly one binary, core-api, runs startup writes and the
// background refresh. Widening the surface needs a follow-up version, not
// a local fork. The exported name list is pinned by a test, so a tag
// changes it on purpose.
//
// Per-process behavior: the OIDC rate limiter keeps one budget per
// binary, and traces use the otel global tracer, so the caller's global
// TracerProvider applies. NewInstruments registers under the same meter
// scope core uses, so both binaries produce identical eshu_dp_* series.
//
// Module discipline: this directory is its own module
// (github.com/eshu-hq/eshu/go/coreserve) with no replace directives; the
// parent require pins the pseudo-version of main commit f0b5ae9a3661, which
// carries every exported operation and the reader (no parent go/v* tag is
// ever cut), and consumers pin the go/coreserve/vX.Y.Z tag, never a
// pseudo-versioned fork. The parent module resolves go/apilib through a
// replace that dependents never see, so this module requires the go/apilib
// version the pinned parent commit's go.mod requires, as a direct require
// because NewCollectorFailureReader returns an apilib/admin type; minimal
// version selection carries that floor to every consumer.
//
// Observability: pure delegation. This package defines no new metric,
// span, log, status field, env var, queue, worker, lease, batch, runtime
// knob, or graph query. Operators keep diagnosing the auth family through
// the existing core-api query handler spans and /readyz probe. A pool
// opened over NewBoundedConnector emits core's existing
// postgres.store.error record, once per bounded failure, on the logger
// the caller passes, except a caller-canceled request, which logs
// nothing. Timeouts and SQLSTATE class 22 and 23 errors log at WARN; the
// rest log at ERROR. That record keeps the driver detail the client text
// drops. Core's existing admin mutation counters reach the host's meter
// provider through AdminMutationDeps.Instruments:
// eshu_dp_workflow_unclaimed_retired_total (retire),
// eshu_dp_collector_terminal_failure_acknowledgements_total (acknowledge),
// eshu_dp_reducer_requeue_total (replay and reopen), and
// eshu_dp_superseded_generation_fence_total (replay). Core's retire,
// acknowledgement, replay and reopen log lines go to slog.Default, so the host owns the
// process default logger.
package coreserve
