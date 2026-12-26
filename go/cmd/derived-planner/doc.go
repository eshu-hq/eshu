// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-derived-planner binary, core's thin
// derived-target workflow planner over the versioned workflow.v1 claim plane.
//
// It connects to core PostgreSQL (fact records, rolling cursors, NVD baseline
// checkpoints/controls/plan rows/trip latches/core-only drain probes, refresh
// progress, slot progress, OSV delta replan queues, and Go module repository
// pages) and submits derived-target runs and work items to eshu-workflow over
// ESHU_WORKFLOW_CLAIM_PLANE_URL without touching workflow claim tables
// directly (ADR-0001).
//
// Registered derived families: vulnerability_intelligence (Phase 1),
// scanner_worker Go reachability component activations (Phase 2), and
// package_registry, terraform_state, generic component_extension activations,
// opt-in security_alert org-scoped planning (--enable-security-alert-org),
// and opt-in scanner_image running-image discovery
// (--scanner-image-discovery-mode=local|hosted) (Phase 3).
// Startup fails closed if any hosted egress policy environment variable is
// configured, or if ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON is set
// without --scanner-image-discovery-mode=hosted.
package main
