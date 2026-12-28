// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package crossplane materializes the crossplane_satisfied_by_materialization
// reducer domain: Crossplane Claim/XR -> XRD SATISFIED_BY edges and
// CrossplaneComposition -> XRD IMPLEMENTS edges between a K8sResource or
// CrossplaneComposition node and the CrossplaneXRD node it resolved against
// (issues #5347, #12641, #13461).
//
// [CrossplaneSatisfiedByMaterializationHandler] loads the intent's own scope
// generation's active Claim candidates (K8sResource) and CrossplaneComposition
// candidates plus the cross-scope active CrossplaneXRD facts, skips test
// fixture and Kustomize patch paths via crossplanepath.IsExcludedPath,
// resolves each Claim/XR's (group, kind) against exactly one XRD's
// (spec.group, spec.claimNames.kind) — resolution mode group_claim_kind — or
// (spec.group, spec.names.kind) — resolution mode group_composite_kind — and
// resolves each Composition's (composite_api_version group, composite_kind)
// exclusively against one XRD's composite identity (spec.group,
// spec.names.kind) — IMPLEMENTS with resolution mode
// composition_composite_ref — through [ExtractCrossplaneSatisfiedByEdgeRows],
// and hands the resulting batch to [CrossplaneSatisfiedByEdgeWriter]. Zero-match
// candidates and ambiguous (2+ distinct XRD) candidates produce no edge.
//
// After a successful write, the handler confirms which SATISFIED_BY rows
// actually committed (issue #5476 P1-b; Composition IMPLEMENTS rows are
// excluded from the redrive ledger) and records only the confirmed subset into
// [CrossplaneRedriveTargetLedgerWriter].
package crossplane
