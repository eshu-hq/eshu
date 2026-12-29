// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package workload owns workload candidate extraction, environment signal
// parsing, projection row building, workload identity and dependency
// reconciliation, ECS binding resolution, workload-to-cloud relationship
// materialization, and the canonical WorkloadMaterializer graph writer.
//
// This package depends only on leaf reducer contracts and reducer/cloud,
// keeping the reducer dependency graph strictly acyclic.
package workload
