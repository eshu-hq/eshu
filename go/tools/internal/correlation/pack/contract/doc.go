// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package contract statically discovers and validates declarative
// correlation-pack/v1 YAML/JSON packs against Eshu's core contracts:
//
//   - Fact-kind registry: every input fact_kind must exist in the registry and
//     every declared input schema_version must be compatible with the core
//     supported schema version (same major, minor/patch not ahead, never set on
//     an admission-exempt kind).
//   - JSON Schema payload field paths: every attributes.<path> reference and
//     for_each/aggregate element reference in extract_key, when, group_by,
//     derive outputs, explain fields, and retraction.key must resolve against
//     the checked-in eshu-sdk/factschema JSON Schema for that input's fact_kind.
//   - Graph schema & truth ceilings: every emitted node and labelled
//     node_properties label must satisfy graph.IsRegisteredLabel, its identity
//     keys (defaulting to ["uid"] when omitted) must match one complete key
//     group from graph.IdentityKeyGroupsForLabel, every emitted edge type must
//     satisfy edgetype.IsRegistered, and the pack's truth_ceiling and output
//     truth_level values must respect both pack.CoreTruthCeiling and every
//     input's registered truth_profile.
//   - Retractable surface extraction: enumerates the sorted, deduplicated graph
//     node labels and edge types emitted by discovered packs so
//     fact-kind-registry and replay-depth parity checks stay in lockstep.
//
// All checks fail closed and accumulate structured violations naming the pack
// path, rule/output location, and offending contract token.
package contract
