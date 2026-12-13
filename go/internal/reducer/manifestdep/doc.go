// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package manifestdep resolves first-party package manifest dependencies
// (package.json, pom.xml, composer.json, pyproject.toml) to repository-to-
// repository DEPENDS_ON projection intents using an in-tree manifest owner
// index (issue #12707, part of #12639).
//
// Correctness invariants:
//   - Owner identity comes from active in-tree manifests across indexed
//     repositories; no external package-registry collector is required.
//   - Multi-repository ownership collisions for the same (ecosystem,
//     normalized_package_name) fail closed: the key is marked ambiguous and
//     emits zero edges.
//   - Self-dependencies (consumer == owner) emit zero edges.
//   - External public packages with no in-tree owner emit zero edges.
//   - Consumers with no resolved manifest-dependency edges emit a retract-only
//     refresh intent under EvidenceSource so removed dependencies or newly
//     ambiguous owners retract prior projection/manifest-dependencies edges
//     without disturbing edges from other evidence sources.
package manifestdep
