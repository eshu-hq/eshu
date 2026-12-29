// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package derivedplanner hosts core's derived-target workflow planning engine.
//
// Core owns derived-target planning for collector families whose target sets
// depend on core PostgreSQL state (fact records, rolling cursors, NVD baseline
// checkpoints/controls, slot progress, and delta replan queues). Claim tables,
// leases, heartbeats, fencing, and reaping live exclusively in the
// eshu-workflow satellite (ADR-0001: Protocol, not shared tables); this package
// reads durable instances and non-terminal runs and submits planned runs and
// work items strictly through the versioned workflow.v1 ClaimPlane interface.
//
// Family planners register into Registry keyed by scope.CollectorKind. Each
// tick of Service.ReconcileOnce lists enabled claim-enabled instances, loads a
// bounded OpenRunIndex across non-terminal run statuses (failing closed on
// transport errors or page-cap overflow), executes each registered family
// independently so one failing family never blocks peers, enforces the
// open-run scope guard before calling CreateRun and EnqueueWorkItemsAdmission,
// and invokes post-admission commit callbacks strictly after claim-plane
// admission succeeds.
package derivedplanner
