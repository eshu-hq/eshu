// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-reducer binary, the long-running runtime that
// drains the reducer fact-work queue, executes domain handlers, materializes
// cross-domain truth, and writes shared edges into the configured graph
// backend.
// It also wires the shared admission-decision postgres adapter for mapped
// reducer domains that publish explainable admission outcomes beside their
// existing canonical graph or fact writers.
//
// When invoked with --version or -v, it prints the embedded application
// version and exits before runtime setup. Otherwise the binary boots OTEL
// telemetry, opens Postgres (plus an optional bounded read-only standby pool
// via runtime/postgres.OpenStandbyGaugeReaderOrPrimary for background Family 16
// QueueObserverStore gauge refreshes, falling back to primary otherwise,
// #11233) and the graph backend,
// wires the reducer service with shared-projection, code-call,
// repo-dependency, graph-projection-phase repair, activation-obligation and
// producer-activation consumers, the stateless sharded relationship backstop,
// generation-retention cleanup (including post-prune search index
// orphan/superseded sweeps, per-partition size census, and automated bounded
// online PK REINDEX INDEX CONCURRENTLY),
// graph orphan sweep, value-flow stale-evidence cleanup, and opt-in local
// search-vector build runners and the canonical edge writer used by direct
// CODEOWNERS ownership materialization (plus the
// Terraform config-vs-state drift handler wired with the
// PostgresTerraformBackendQuery and PostgresDriftEvidenceLoader adapters;
// the loader's PriorConfigDepth field is set from ESHU_DRIFT_PRIOR_CONFIG_DEPTH
// via parsePriorConfigDepth (default 10, 0 means use default, invalid input
// falls back to 0 with a WARN log); the loader receives the runtime tracer
// so its four-input join surfaces as one SpanReducerDriftEvidenceLoad span
// over InstrumentedDB children, plus the runtime *telemetry.Instruments
// handle so the module-aware join in issue #169 can increment
// eshu_dp_drift_unresolved_module_calls_total when a module call's source
// resolves to a registry, git URL, archive, or cross-repo path; the AWS runtime
// drift durable fact writer is wired for issue #39, the SBOM/attestation
// attachment writer publishes digest-subject attachment facts, and the
// supply-chain impact writer publishes reducer-owned vulnerability impact
// facts without graph writes, the work item graph projector writes WorkItem
// nodes, their edges, and the incident TRACKED_BY bridge, the documentation
// graph projector writes DocumentationDocument nodes and the AlertRule
// DOCUMENTED_IN bridge, the EC2 internet-exposure writer sets
// reducer-owned exposed/not_exposed/unknown properties on existing EC2
// CloudResource nodes, and the S3 internet-exposure writer sets the same
// bounded property family on existing S3 CloudResource nodes, while the Azure
// relationship edge writer projects managed ARM relationships only after Azure
// CloudResource endpoint readiness, and the value-flow fixpoint projector writes
// post-summary TAINT_FLOWS_TO evidence, including graph-backed cloud sink
// targets, under its own evidence source with durable component-result reuse),
// and hosts it
// through app.NewHostedWithStatusServer so it exposes the shared `/healthz`,
// `/readyz`, `/metrics`, and `/admin/status` admin surface. NornicDB reducer
// workers default to NumCPU, while Neo4j remains capped lower by default; the
// local-authoritative NornicDB profile also wires a reducer graph-drain gate for
// code-call projection so graph write lanes do not compete unnecessarily.
// NornicDB SQL relationship writes use one-statement autocommit because its
// managed-transaction path can acknowledge UNWIND/MATCH/MERGE without
// persisting the relationship; Neo4j retains grouped transaction dispatch.
// Shared-projection and code-call partition lease owners append hostname, PID,
// and a boot nonce to their configured label prefixes so a new reducer process
// cannot renew or release the prior process's active lease.
// SIGINT and SIGTERM trigger clean shutdown through the hosted runtime drain.
// Shutdown cancels and waits for background maintenance loops—including the
// content search index finalizer (content_search_index_finalize, #9964),
// secret-lines repair, and the lock-session maintenance loops whose BEGIN,
// COMMIT and ROLLBACK a cancel does not interrupt—before closing Postgres;
// background-maintenance.md states what bounds that wait.
//
// When ESHU_PPROF_ADDR is set, the binary also exposes an opt-in
// net/http/pprof endpoint via runtime.NewPprofServer, bound to 127.0.0.1
// for port-only inputs so the default does not reach beyond the local host.
//
// At startup the binary applies the container-derived Go memory limit (an
// explicit GOMEMLIMIT wins), like the other data-plane runtimes. Its /metrics
// carries eshu_dp_gomemlimit_bytes and the Go runtime and process memory
// series, which telemetry.NewProviders registers for every runtime (#9567).
package main
