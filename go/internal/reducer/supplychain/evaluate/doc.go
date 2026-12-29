// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package evaluate builds the in-memory supply-chain correlation index and
// derives SupplyChainImpactFinding sets from loaded vulnerability, manifest,
// SBOM, container-image, host-platform, runtime, and security-alert facts.
//
// BuildSupplyChainImpactFindings performs pure, deterministic correlation over
// a fact batch (grouping OS upstream and alias advisories, joining owned
// repositories, images, and SSM hosts, classifying version and reachability
// truth, and scoring priority). BuildAuthorizedScanImpactFindings merges
// server-authorized static scanner snapshots with legacy findings while
// failing closed on incomplete or unverified target authority.
package evaluate
