// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-ingester binary, the long-running runtime that
// owns repository sync, parsing, fact emission, and source-local projection
// into the configured graph backend.
//
// When invoked with --version or -v, it prints the embedded application
// version and exits before runtime setup. --role=collect|project|all (or
// ESHU_INGESTER_ROLE) selects which runners start: collect replaces the
// retired eshu-collector-git binary, project replaces eshu-projector, and
// all (the default) runs both; an unknown role value refuses to start. Otherwise the binary boots OTEL
// telemetry, opens Postgres and (for projector roles only; collect never
// opens Neo4j) the canonical graph writer, registers queue
// observable gauges (routed to a bounded read-only standby pool via
// runtime/postgres.OpenStandbyGaugeReaderOrPrimary when ESHU_POSTGRES_READ_DSN
// names a distinct standby and falling back to primary otherwise, while
// admission backpressure remains on the primary writer handle), runs
// collector and projector through compositeRunner, and
// hosts the service through app.NewHostedWithStatusServer so it exposes the
// shared `/healthz`, `/readyz`, `/metrics`, and `/admin/status` admin
// surface together with the `/admin/replay`, `/admin/refinalize`, and
// `/admin/replay-collector-generations` routes. Collector commit failures
// before projector work exists are recorded through the shared collector
// generation dead-letter sink. Projector workers default to min(NumCPU, 8)
// unless explicitly configured via ESHU_PROJECTOR_WORKERS, and canonical Neo4j
// writes fold entity containment into row-scoped batched entity upserts.
// If ESHU_WEBHOOK_TRIGGER_HANDOFF_ENABLED is true, the repository selector
// checks queued GitHub, GitLab, and Bitbucket webhook refresh triggers before
// scheduled polling, marks unsupported providers failed, and still sends
// selected repositories through the same Git sync and snapshot path. Only the
// native selector records repository selection observations, through a
// membership.Observer, on complete githubOrg and gitlabGroup listings and
// explicit repository lists. The selector receives the ingester runtime logger
// so clone/fetch start, progress, completion, and failure records are visible
// during hosted startup before snapshot workers begin. It is the only
// long-running runtime that mounts the workspace PVC in Kubernetes, runs as a
// StatefulSet, and shuts down cleanly on SIGINT or SIGTERM.
//
// When both ESHU_WEBHOOK_INTAKE_LISTEN and ESHU_WEBHOOK_INTAKE_TOKEN
// are set, the binary also serves the authenticated webhook intake API
// (POST /api/v1/webhook/intake/{repository,incident,aws,gcp,actions}
// plus unauthenticated GET /healthz) on that dedicated address (the
// retired go/cmd/webhook-intake host): repository triggers persist to
// webhook_triggers (EnsureSchema owned here) and the other families
// submit to the workflow claim plane. Both unset keeps the lane dark;
// exactly one set fails startup before any work is claimed.
//
// When ESHU_COMMIT_LISTEN is set, the binary also serves the satellite
// CommitClaimFacts intake (POST /workflow.v1/CommitClaimFacts) on that
// address (retired go/cmd/core-api's :8089 lane): the claim-plane-fenced
// IngestionStore over the primary Postgres pool, gated by the
// ESHU_COMMIT_MANIFEST_PATH / ESHU_COMMIT_GRANTS_PATH /
// ESHU_COMMIT_CLAIM_PLANE_URL / ESHU_COMMIT_SOURCE_SYSTEM /
// ESHU_COMMIT_SCOPE_KIND / ESHU_COMMIT_INSTANCE_ID contract. With
// ESHU_COMMIT_ROUTES_PATH set instead, one strict JSON routes file
// carries those fields per collector instance: extensionhost's
// CommitRouter dispatches on the result echo's claim.instance_id and
// fails closed on any instance the file does not name. That mode
// requires ESHU_COMMIT_CLAIM_PLANE_URL and refuses any legacy
// single-instance variable beside it. Unset keeps the lane dark; a
// set-but-incomplete contract fails startup before any collector or
// projector work is claimed. The listener drains on SIGTERM under
// ESHU_API_SHUTDOWN_TIMEOUT (30s default).
//
// When ESHU_PPROF_ADDR is set, the binary also exposes an opt-in
// net/http/pprof endpoint via runtime.NewPprofServer, bound to 127.0.0.1
// for port-only inputs so the default does not reach beyond the local host.
package main
