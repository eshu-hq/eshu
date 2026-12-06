// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package targeted owns the partition-scoped deferred relationship maintenance
// pass (#7584, updated in #11942 Stage 2B Option 2A). It discovers the owed
// partition closure under the current repository catalog, writes evidence in
// bounded repository batches, publishes readiness, stamps memos solely for
// contributing affected partitions, and reopens succeeded reducer work in one
// transaction (`deployable_unit_correlation`, `workload_materialization`,
// `service_catalog_correlation`, `container_image_identity`, and
// `aws_cloud_runtime_drift` via derived partition-scoped changed-evidence
// listings). It records maintenance reopen owed rows before it publishes any
// memo row and clears the ones its reopen replays (#11728). The parent supplies
// phase, queue, memo, and owed-row collaborators.
package targeted
