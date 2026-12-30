// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package satisfaction builds the
// crossplane_satisfied_by_materialization reducer intent from one immutable
// scope generation. The trigger fires on the earliest content_entity fact
// whose entity_kind (falling back to entity_type) is K8sResource,
// CrossplaneXRD, or CrossplaneComposition — the three candidate types
// crossplane.ExtractCrossplaneSatisfiedByEdgeRows classifies (issues
// #5347, #13461). K8sResource facts under excluded fixture, example, or patch
// paths (crossplanepath.IsExcludedPath) still trigger the intent (#13587) so
// an excluded-only K8sResource generation runs the reducer and retracts
// prior-generation SATISFIED_BY edges while the extractor writes zero new
// edges for those paths; CrossplaneXRD and CrossplaneComposition entities at
// excluded paths are already dropped upstream by materializeEntities (and the
// git collector). Only envelope-level fields and the
// two payload keys are read; the reducer's
// DomainCrossplaneSatisfiedByMaterialization handler owns the cross-scope
// join against active CrossplaneXRD facts and the SATISFIED_BY graph write.
// The intent's source-system label is the shared two-tier
// projectorintent.SourceSystem fallback (trimmed SourceRef.SourceSystem,
// else trimmed CollectorKind) — the pre-extraction local helper had the
// identical body, so this is a behavior-preserving substitution, not a
// change. Root projector assembly owns lookup construction and lifetime,
// invocation order, queue writes, retries, and telemetry.
package satisfaction
