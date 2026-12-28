// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-reducer binary, the long-running runtime that
// drains the reducer fact-work queue, executes domain handlers, materializes
// cross-domain truth, and writes shared edges into the configured graph
// backend. It also wires the shared admission-decision Postgres adapter for
// mapped reducer domains that publish explainable admission outcomes beside
// their existing canonical graph or fact writers.
//
// When invoked with --version or -v, it prints the embedded application
// version and exits before runtime setup. Otherwise the binary boots OTEL
// telemetry, opens Postgres (plus an optional bounded read-only standby pool
// via runtime/postgres.OpenStandbyGaugeReaderOrPrimary for background
// QueueObserverStore gauge refreshes, falling back to primary otherwise) and
// the graph backend.
//
// Service wiring connects the core queue and maintenance consumers:
// shared-projection, code-call, repo-dependency, graph-projection-phase
// repair, activation-obligation, and producer-activation consumers; the
// stateless sharded relationship backstop; generation-retention cleanup
// (including post-prune search index orphan/superseded sweeps, per-partition
// size census, and automated bounded online PK REINDEX INDEX CONCURRENTLY);
// graph orphan sweep; value-flow stale-evidence cleanup; opt-in local
// search-vector build runners; and the canonical edge writer used by direct
// CODEOWNERS ownership materialization.
//
// Domain-specific writers and adapters wired at startup include:
//   - Terraform config-vs-state drift via PostgresTerraformBackendQuery and
//     PostgresDriftEvidenceLoader. The loader sets PriorConfigDepth from
//     ESHU_DRIFT_PRIOR_CONFIG_DEPTH via parsePriorConfigDepth (default 10, 0
//     means use default, invalid input falls back to 0 with a WARN log),
//     receives the runtime tracer so its four-input join surfaces as one
//     SpanReducerDriftEvidenceLoad span over InstrumentedDB children, and
//     receives *telemetry.Instruments so the module-aware join increments
//     eshu_dp_drift_unresolved_module_calls_total when a module call resolves
//     to a registry, git URL, archive, or cross-repo path.
//   - Durable fact writers for AWS runtime drift, SBOM/attestation
//     digest-subject attachments, and supply-chain vulnerability impact
//     (which publishes reducer-owned impact facts without graph writes).
//   - Graph projectors for WorkItem nodes and incident TRACKED_BY bridges,
//     DocumentationDocument nodes and AlertRule DOCUMENTED_IN bridges, EC2 and
//     S3 internet-exposure properties (exposed/not_exposed/unknown on existing
//     CloudResource nodes), managed Azure ARM relationships (projected only
//     after Azure CloudResource endpoint readiness), and post-summary
//     value-flow fixpoint TAINT_FLOWS_TO evidence (including graph-backed
//     cloud sink targets, with durable component-result reuse).
//
// The reducer is hosted through app.NewHostedWithStatusServer so it exposes
// the shared `/healthz`, `/readyz`, `/metrics`, and `/admin/status` admin
// surface. Reducer workers default to min(NumCPU, 4) unless configured via
// ESHU_REDUCER_WORKERS, and SQL relationship writes retain grouped transaction
// dispatch on Neo4j. Shared-projection and code-call partition lease owners
// append hostname, PID, and a boot nonce to their configured label prefixes so
// a new reducer process cannot renew or release the prior process's active
// lease.
//
// SIGINT and SIGTERM trigger clean shutdown through the hosted runtime drain.
// Shutdown cancels and waits for background maintenance loops—including the
// content search index finalizer (content_search_index_finalize), secret-lines
// repair, and the lock-session maintenance loops whose BEGIN, COMMIT, and
// ROLLBACK a cancel does not interrupt—before closing Postgres;
// background-maintenance.md states what bounds that wait.
//
// When ESHU_PPROF_ADDR is set, the binary also exposes an opt-in
// net/http/pprof endpoint via runtime.NewPprofServer, bound to 127.0.0.1
// for port-only inputs so the default does not reach beyond the local host.
//
// At startup the binary applies the container-derived Go memory limit (an
// explicit GOMEMLIMIT wins), like the other data-plane runtimes. Its /metrics
// carries eshu_dp_gomemlimit_bytes and the Go runtime and process memory
// series registered by telemetry.NewProviders.
package main
