// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package gcp defines the host-owned GCP scope vocabulary the coordinator
// uses to plan and claim Cloud Asset Inventory work: parent scope kinds,
// stable scope-id derivation, and the bounded asset-family and location
// normalizers shared by the freshness trigger contract, the GCP planner,
// and freshness storage.
//
// The package is host-owned scheduling state (coordinator area): it carries
// no collector, scanner, or provider-client code, so the coordinator keeps
// scheduling GCP work after the in-tree collector tree is deleted. The
// satellite collector meets the host through the versioned intake contract
// and the factschema schemas, never through a Go import.
package gcp
