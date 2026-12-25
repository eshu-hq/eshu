// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-derived-planner binary, core's thin
// derived-target workflow planner over the versioned workflow.v1 claim plane.
//
// It connects to core PostgreSQL (fact records, rolling cursors, NVD baseline
// checkpoints/controls/plan rows/trip latches/core-only drain probes, refresh
// progress, slot progress, and OSV delta replan queues) and submits
// derived-target runs and work items to eshu-workflow over
// ESHU_WORKFLOW_CLAIM_PLANE_URL without touching workflow claim tables
// directly (ADR-0001).
//
// Phase 1 targets self-hosted deployments without hosted tenant-grant
// stamping; startup fails closed if any hosted tenant-boundary or egress
// policy environment variable is configured.
package main
