// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package localsupervisor runs the local Eshu service: it takes ownership of a
// workspace, starts embedded Postgres, supervises the ingester and reducer as
// child processes against Neo4j in the authoritative profile, serves MCP
// sessions (a loopback session eshu-api against Neo4j plus the satellite
// eshu-mcp-server with a stdio-to-HTTP bridge), implements the cross-repo
// local-host/v1 wire protocol (WriteHandshake, RunSession, RunBootstrapIndex),
// and tears all of it down again on exit.
//
// The local-host/v1 protocol keeps Postgres DSNs and graph credentials confined
// inside core: WriteHandshake announces protocol "local-host/v1" (version 1)
// and commands ["handshake","session","bootstrap-index"]; RunSession attaches
// to a healthy local owner or starts one (defaulting ESHU_GRAPH_BACKEND=neo4j
// when unset), validates profile and Neo4j compatibility, spawns a one-shot
// loopback eshu-api with owner-derived ChildEnv and forced file logs, writes
// ONE redacted compact JSON SessionDiscoveryRecord to stdout (zero DSNs,
// passwords, tokens, or raw env vars), and blocks until signal cancellation or
// stdin EOF before stopping the one-shot eshu-api (and the owner only if
// RunSession started it); RunBootstrapIndex attaches fail-closed to a healthy
// running owner, builds ChildEnv internally, and runs eshu-bootstrap-index with
// forwarded arguments, streaming stdio and propagating child exit status.
//
// One process owns one workspace at a time. RunOwnedHostWithLayout holds the
// workspace owner lock for its whole run and writes an owner record naming the
// pids, ports, and credentials it manages, so a second `eshu graph start` or
// `eshu mcp start` attaches to the running owner instead of starting a
// competing one. Every resource the owner starts is unwound in reverse on the
// way out, including when startup fails part-way, so a crashed or interrupted
// run does not leave an embedded Postgres or a child service behind. A stale
// record left by a killed owner is reclaimed under that same lock, never by
// signalling a pid that may have been reused.
//
// Two profiles. local_lightweight runs Postgres and the ingester only.
// local_authoritative targets Neo4j (the only supported graph backend), resets
// per-run Postgres and repo-cache state, applies the Neo4j graph schema, and
// runs the reducer plus two one-shot finalizers that wait for the first queue
// drain (deferred content-search indexes, which count expected projectors via
// the stdlib-only internal/fsrepodiscovery package so localsupervisor stays
// decoupled from internal/collector, and IaC reachability materialization).
// Eshu does not embed or spawn a managed graph binary; operators run Neo4j
// externally (for example via Docker Compose) or use local_lightweight.
//
// This package holds no cobra wiring. Callers pass an io.Writer, receive the
// schema-bootstrap lines and the start-up warnings on it, and read the results
// the functions return; go/cmd/eshu's graph.go, local_host.go, and service.go
// are the cobra wrappers that read flags, print, and own the exit-code contract.
// That split is mechanical: go/cmd/eshu is `package main`, so nothing can import
// it, and any symbol reading a flag has to stay there.
//
// Some writes bypass that io.Writer and reach a process stream directly:
//
//   - Terminal log mode hands os.Stdout/os.Stderr to a child exec.Cmd, because
//     that mode exists so the child's output reaches the terminal.
//   - The local progress display — the plain renderer and the Bubble Tea TUI
//     alike — writes to localHostProgressWriter in progress.go, which is
//     os.Stderr. It runs live on `eshu watch` and `eshu graph start`.
//   - Two paths log through slog: children.go records a child that exited
//     cleanly while the service stays up, and graph_bootstrap.go hands
//     slog.Default() to graph.EnsureSchemaWithBackend, which logs a record per
//     schema statement to os.Stderr via Go's default handler.
//
// The environment is this package's main configuration surface, in both
// directions. It READS ESHU_QUERY_PROFILE and ESHU_GRAPH_BACKEND (the owner
// profile and Neo4j backend), ESHU_LOCAL_PROGRESS_MODE, ESHU_LOCAL_LOG_MODE,
// ESHU_LOCAL_LOG_DIR (progress and child log wiring),
// ESHU_LOCAL_AUTHORITATIVE_DEFER_CONTENT_SEARCH_INDEXES, and the worker-count
// variables it will not overwrite (ESHU_REDUCER_WORKERS, ESHU_SNAPSHOT_WORKERS,
// ESHU_PARSE_WORKERS, ESHU_PROJECTOR_WORKERS). It WRITES store DSNs, listen
// addresses, watch and filesystem settings, and the ESHU_NEO4J_*/NEO4J_* graph
// connection variables into the child environments it builds. procexec.Environ
// is the seam it reads the parent environment through, and
// procexec.MergeEnvironment is how those child environments are layered; both
// live in go/internal/cli/procexec so the CLI wrapper and this package share
// one seam a test can stub.
package localsupervisor
