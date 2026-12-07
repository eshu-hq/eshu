// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import "github.com/eshu-hq/eshu/go/internal/projector/canonical"

// TerraformStateTracksStateEdgeCypher links the uniquely owning config-declared
// TerraformBackend node to every TerraformStateResource node projected from its
// resolved remote or local state snapshot. Both endpoints are indexed by their
// uid uniqueness constraints (`TerraformBackend(uid)` and
// `TerraformStateResource(uid)`), preventing monorepo fan-out even when a repo
// contains multiple TerraformBackend blocks across roots.
const TerraformStateTracksStateEdgeCypher = `UNWIND $rows AS row
MATCH (b:TerraformBackend {uid: row.backend_uid})
MATCH (s:TerraformStateResource {uid: row.uid})
MERGE (b)-[e:TRACKS_STATE]->(s)
SET e.evidence_source = 'projector/tfstate',
    e.scope_id = row.scope_id,
    e.generation_id = row.generation_id`

// Closed skip reasons for TerraformStateResource rows that do not emit a
// TRACKS_STATE edge (#12220). Used as bounded low-cardinality labels on
// eshu_dp_canonical_terraform_tracks_state_skipped_total and as keys in the
// per-batch summary log.
const (
	// TracksStateSkipReasonResolverNotWired marks rows skipped because no
	// TerraformStateOwnershipResolver was wired, or the wired resolver does
	// not implement TerraformStateBackendOwnershipResolver.
	TracksStateSkipReasonResolverNotWired = "resolver_not_wired"
	// TracksStateSkipReasonBlankBackendUID marks rows whose owning repo
	// resolved uniquely (TerraformStateOwnershipResolved) with a wired
	// backend resolver, but OwningBackendUID was blank (e.g., duplicate
	// winning TerraformBackend blocks or missing path/line).
	TracksStateSkipReasonBlankBackendUID = "blank_backend_uid"
	// TracksStateSkipReasonNoOwner marks rows whose ownership resolution
	// authoritatively found no owning config repository.
	TracksStateSkipReasonNoOwner = "no_owner"
	// TracksStateSkipReasonAmbiguousOwner marks rows whose ownership
	// resolution authoritatively found multiple competing config repositories.
	TracksStateSkipReasonAmbiguousOwner = "ambiguous_owner"
	// TracksStateSkipReasonBlankBackendIdentity marks rows missing
	// BackendKind or both ScopeLocatorHash and LocatorHash.
	TracksStateSkipReasonBlankBackendIdentity = "blank_backend_identity"
	// TracksStateSkipReasonTransientFailure marks rows whose ownership lookup
	// failed transiently (e.g., Postgres error) when a resolver was wired and
	// backend identity was present.
	TracksStateSkipReasonTransientFailure = "transient_failure"
	// TracksStateSkipReasonUnresolvedOwnership marks rows carrying
	// TerraformStateOwnershipResolved with an empty OwningRepoID.
	TracksStateSkipReasonUnresolvedOwnership = "unresolved_ownership"
)

// TracksStateSkipCount pairs one closed skip reason with the number of skipped
// rows in a batch.
type TracksStateSkipCount struct {
	Reason string
	Count  int
}

// TracksStateSkipSummary aggregates TerraformStateResource rows skipped by
// TRACKS_STATE edge emission in one materialization batch.
type TracksStateSkipSummary struct {
	ResolverNotWired     int
	BlankBackendUID      int
	NoOwner              int
	AmbiguousOwner       int
	BlankBackendIdentity int
	TransientFailure     int
	UnresolvedOwnership  int
}

// Total returns the total number of skipped rows across all reasons.
func (s TracksStateSkipSummary) Total() int {
	return s.ResolverNotWired +
		s.BlankBackendUID +
		s.NoOwner +
		s.AmbiguousOwner +
		s.BlankBackendIdentity +
		s.TransientFailure +
		s.UnresolvedOwnership
}

// HasActionableSkips reports whether the batch contains any skip reason that
// indicates missing resolver wiring, unresolvable backend UID, transient
// resolver failure, or invariant violation (logged at WARN instead of INFO).
func (s TracksStateSkipSummary) HasActionableSkips() bool {
	return s.ResolverNotWired > 0 ||
		s.BlankBackendUID > 0 ||
		s.TransientFailure > 0 ||
		s.UnresolvedOwnership > 0
}

// NonZeroCounts returns non-zero (reason, count) pairs in deterministic order.
func (s TracksStateSkipSummary) NonZeroCounts() []TracksStateSkipCount {
	if s.Total() == 0 {
		return nil
	}
	all := [...]TracksStateSkipCount{
		{Reason: TracksStateSkipReasonResolverNotWired, Count: s.ResolverNotWired},
		{Reason: TracksStateSkipReasonBlankBackendUID, Count: s.BlankBackendUID},
		{Reason: TracksStateSkipReasonNoOwner, Count: s.NoOwner},
		{Reason: TracksStateSkipReasonAmbiguousOwner, Count: s.AmbiguousOwner},
		{Reason: TracksStateSkipReasonBlankBackendIdentity, Count: s.BlankBackendIdentity},
		{Reason: TracksStateSkipReasonTransientFailure, Count: s.TransientFailure},
		{Reason: TracksStateSkipReasonUnresolvedOwnership, Count: s.UnresolvedOwnership},
	}
	out := make([]TracksStateSkipCount, 0, len(all))
	for _, entry := range all {
		if entry.Count > 0 {
			out = append(out, entry)
		}
	}
	return out
}

func (s *TracksStateSkipSummary) add(reason string) {
	switch reason {
	case TracksStateSkipReasonResolverNotWired:
		s.ResolverNotWired++
	case TracksStateSkipReasonBlankBackendUID:
		s.BlankBackendUID++
	case TracksStateSkipReasonNoOwner:
		s.NoOwner++
	case TracksStateSkipReasonAmbiguousOwner:
		s.AmbiguousOwner++
	case TracksStateSkipReasonBlankBackendIdentity:
		s.BlankBackendIdentity++
	case TracksStateSkipReasonTransientFailure:
		s.TransientFailure++
	case TracksStateSkipReasonUnresolvedOwnership:
		s.UnresolvedOwnership++
	}
}

// ClassifyTracksStateRowSkip returns the closed skip reason for row when it
// cannot emit a TRACKS_STATE edge, or "" when the row is eligible to emit one.
// ownershipResolverWired and backendResolverWired distinguish an unwired
// resolver (or narrow resolver missing TerraformStateBackendOwnershipResolver)
// from blank backend identity, transient lookup failure, or a blank
// OwningBackendUID returned by a wired backend resolver.
func ClassifyTracksStateRowSkip(
	row canonical.TerraformStateResourceRow,
	ownershipResolverWired bool,
	backendResolverWired bool,
) string {
	if row.OwnershipOutcome == canonical.TerraformStateOwnershipResolved &&
		row.OwningRepoID != "" &&
		row.OwningBackendUID != "" {
		return ""
	}
	switch row.OwnershipOutcome {
	case canonical.TerraformStateOwnershipNoOwner:
		return TracksStateSkipReasonNoOwner
	case canonical.TerraformStateOwnershipAmbiguousOwner:
		return TracksStateSkipReasonAmbiguousOwner
	case canonical.TerraformStateOwnershipResolved:
		if row.OwningRepoID == "" {
			return TracksStateSkipReasonUnresolvedOwnership
		}
		if !backendResolverWired {
			return TracksStateSkipReasonResolverNotWired
		}
		return TracksStateSkipReasonBlankBackendUID
	default: // canonical.TerraformStateOwnershipTransientFailure (zero value)
		if !ownershipResolverWired {
			return TracksStateSkipReasonResolverNotWired
		}
		locatorHash := row.ScopeLocatorHash
		if locatorHash == "" {
			locatorHash = row.LocatorHash
		}
		if row.BackendKind == "" || locatorHash == "" {
			return TracksStateSkipReasonBlankBackendIdentity
		}
		return TracksStateSkipReasonTransientFailure
	}
}

// SummarizeTerraformStateTracksStateSkips classifies every row in rows using
// ClassifyTracksStateRowSkip and returns the bounded per-reason skip summary.
func SummarizeTerraformStateTracksStateSkips(
	rows []canonical.TerraformStateResourceRow,
	ownershipResolverWired bool,
	backendResolverWired bool,
) TracksStateSkipSummary {
	var summary TracksStateSkipSummary
	for _, row := range rows {
		if reason := ClassifyTracksStateRowSkip(row, ownershipResolverWired, backendResolverWired); reason != "" {
			summary.add(reason)
		}
	}
	return summary
}

// TerraformStateTracksStateEdgePartsWithSummary builds the batched TRACKS_STATE
// edge write for eligible rows and returns the bounded per-reason summary of
// skipped rows using ClassifyTracksStateRowSkip.
func TerraformStateTracksStateEdgePartsWithSummary(
	mat canonical.CanonicalMaterialization,
	batchSize int,
	ownershipResolverWired bool,
	backendResolverWired bool,
) ([]Part, TracksStateSkipSummary) {
	rows := make([]map[string]any, 0, len(mat.TerraformStateResources))
	var skipped TracksStateSkipSummary
	for _, row := range mat.TerraformStateResources {
		if reason := ClassifyTracksStateRowSkip(row, ownershipResolverWired, backendResolverWired); reason != "" {
			skipped.add(reason)
			continue
		}
		rows = append(rows, map[string]any{
			"uid":           row.UID,
			"backend_uid":   row.OwningBackendUID,
			"scope_id":      mat.ScopeID,
			"generation_id": mat.GenerationID,
		})
	}
	if len(rows) == 0 {
		return nil, skipped
	}
	return BatchedParts(
		TerraformStateTracksStateEdgeCypher,
		rows,
		batchSize,
		"TRACKS_STATE",
		mat,
	), skipped
}

// TerraformStateTracksStateEdgeParts builds the batched TRACKS_STATE edge write
// for state resources whose backend ownership resolved uniquely
// (OwnershipOutcome == TerraformStateOwnershipResolved) to an identifiable
// TerraformBackend node UID (OwningBackendUID != ""). Fails closed on
// ambiguous/unowned backends and duplicate matching backend declarations.
func TerraformStateTracksStateEdgeParts(mat canonical.CanonicalMaterialization, batchSize int) []Part {
	parts, _ := TerraformStateTracksStateEdgePartsWithSummary(mat, batchSize, true, true)
	return parts
}
