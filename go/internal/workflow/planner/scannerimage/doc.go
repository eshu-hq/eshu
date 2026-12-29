// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package scannerimage implements the derivedplanner.FamilyPlanner for
// running-image scanner discovery over workflow.v1 (eshu-hq/eshu#13294).
//
// It reads enabled producer instances and scanner registry_domains from
// workflow.v1 ListCollectorInstances (zero collector_instances SQL), proves
// canonical observations and local/hosted tenant-grant authority in core
// Postgres via storage/postgres/scannerimage, submits deterministic runs and
// work items over workflow.v1, and CAS-advances scanner_image_discovery_cursors
// strictly after claim-plane admission confirms every surviving scope.
package scannerimage
