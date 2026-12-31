// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package advisory owns the Postgres read stores and online fill driver for
// vulnerability-intelligence advisory targets, cross-scope OS-package and SSM
// host application fact envelopes, OSV delta changed-name reads, stored
// advisory package-name lookups, and the known_exploited supports fill.
//
// [Store] reads active installed OS-package and attached SBOM-component
// advisory targets (rotated by fact_id), drains narrowed OS-package fact
// envelopes inside one read-only repeatable-read snapshot (failing closed when
// marked inside a protected impact static snapshot), loads active SSM host
// application fact envelopes through facts/ssmhost, reads distinct active
// vulnerability.changed_name facts verbatim, and chunks active
// vulnerability.affected_package name lookups by advisory_id.
//
// [SupplyChainImpactKnownExploitedFill] and [SupplyChainImpactKnownExploitedReady]
// drive and probe the resumable, conflict-domain-locked online backfill of
// supply_chain_impact_finding_supports.known_exploited with sliced
// disagreement-0 verification before stamping completion.
//
// This package is a storage leaf: it imports only Postgres leaf packages
// (array, db, facts/ssmhost, internal/pgshared, ownedpackage), contracts,
// facts, workflow, and telemetry, and never imports the parent
// storage/postgres package.
package advisory
