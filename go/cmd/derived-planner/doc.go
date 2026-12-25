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
// Registered derived families: vulnerability_intelligence (Phase 1) and
// scanner_worker Go reachability component activations (Phase 2).
// Self-hosted deployments without hosted tenant-grant stamping are supported;
// startup fails closed if any hosted tenant-boundary or egress policy
// environment variable is configured.
package main
