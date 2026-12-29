// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package intake owns core's authenticated, versioned webhook intake
// API (#9377) and direct workflow.v1 freshness submission (#13293). The
// extracted webhook listener verifies provider signatures, normalizes
// payloads, and submits normalized triggers here over HTTP. Repository
// triggers persist to core Postgres via RepositoryStore for collector-git;
// AWS, GCP, incident (PagerDuty/Jira), and GitHub Actions triggers submit
// directly to eshu-workflow through WorkflowSubmitter over workflow.v1
// (ListCollectorInstances, ListRuns, CreateRun, EnqueueWorkItems) without
// writing to retired core Postgres trigger tables.
//
// Wire compatibility: the path carries the major version (/api/v1/...)
// and every request body carries api_version. Absent api_version means the
// oldest v1 client; any other value fails closed with
// unsupported_api_version. Unknown JSON fields are ignored so a newer
// client still submits to this server.
//
// Failure modes: errors wrapping ErrClaimPlaneUnavailable map to HTTP 503
// (workflow_unavailable) so the webhook satellite retains deliveries for
// redelivery; other durable-store errors map to HTTP 500.
//
// Telemetry: ServerConfig.Instruments makes each route emit the
// eshu_dp_webhook_* request-path series and, on the AWS and GCP routes, the
// freshness action counters (#9811, #9814). ServerConfig.Tracer makes each route
// emit a webhook.handle span with a webhook.store child around the durable
// write or workflow.v1 submission, under bounded attributes only (#9815). Both
// are nil-safe.
package intake
