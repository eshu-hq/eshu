// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

func TestTerraformStateTracksStateEdgePartsWithSummaryAllSkipReasons(t *testing.T) {
	t.Parallel()

	t.Run("all_rows_emit_zero_skips", func(t *testing.T) {
		t.Parallel()
		mat := canonical.CanonicalMaterialization{
			ScopeID:      "state_snapshot:s3:hash-ok",
			GenerationID: "gen-1",
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{
					UID:              "uid-1",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-ok",
					OwningRepoID:     "repo-a",
					OwningBackendUID: "backend-uid-a",
					OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
				},
				{
					UID:              "uid-2",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-ok",
					OwningRepoID:     "repo-a",
					OwningBackendUID: "backend-uid-a",
					OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
				},
			},
		}
		parts, summary := TerraformStateTracksStateEdgePartsWithSummary(mat, 500, true, true)
		if len(parts) != 1 {
			t.Fatalf("parts = %d, want 1", len(parts))
		}
		if summary.Total() != 0 {
			t.Fatalf("summary.Total() = %d, want 0 (%+v)", summary.Total(), summary)
		}
		if got := summary.NonZeroCounts(); len(got) != 0 {
			t.Fatalf("summary.NonZeroCounts() = %+v, want empty", got)
		}
		if summary.HasActionableSkips() {
			t.Fatalf("summary.HasActionableSkips() = true, want false")
		}
	})

	t.Run("no_ownership_resolver_wired", func(t *testing.T) {
		t.Parallel()
		mat := canonical.CanonicalMaterialization{
			ScopeID:      "state_snapshot:s3:hash-unwired",
			GenerationID: "gen-1",
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{UID: "uid-1", BackendKind: "s3", ScopeLocatorHash: "hash-unwired"},
				{UID: "uid-2", BackendKind: "s3", ScopeLocatorHash: "hash-unwired"},
			},
		}
		parts, summary := TerraformStateTracksStateEdgePartsWithSummary(mat, 500, false, false)
		if len(parts) != 0 {
			t.Fatalf("parts = %d, want 0", len(parts))
		}
		want := []TracksStateSkipCount{{Reason: TracksStateSkipReasonResolverNotWired, Count: 2}}
		if got := summary.NonZeroCounts(); !reflect.DeepEqual(got, want) {
			t.Fatalf("NonZeroCounts() = %+v, want %+v", got, want)
		}
		if !summary.HasActionableSkips() {
			t.Fatalf("HasActionableSkips() = false, want true")
		}
	})

	t.Run("narrow_ownership_resolver_without_backend_extension", func(t *testing.T) {
		t.Parallel()
		mat := canonical.CanonicalMaterialization{
			ScopeID:      "state_snapshot:s3:hash-narrow",
			GenerationID: "gen-1",
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{
					UID:              "uid-1",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-narrow",
					OwningRepoID:     "repo-a",
					OwningBackendUID: "",
					OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
				},
			},
		}
		parts, summary := TerraformStateTracksStateEdgePartsWithSummary(mat, 500, true, false)
		if len(parts) != 0 {
			t.Fatalf("parts = %d, want 0", len(parts))
		}
		want := []TracksStateSkipCount{{Reason: TracksStateSkipReasonResolverNotWired, Count: 1}}
		if got := summary.NonZeroCounts(); !reflect.DeepEqual(got, want) {
			t.Fatalf("NonZeroCounts() = %+v, want %+v", got, want)
		}
		if !summary.HasActionableSkips() {
			t.Fatalf("HasActionableSkips() = false, want true")
		}
	})

	t.Run("all_wired_resolver_drop_reasons", func(t *testing.T) {
		t.Parallel()
		mat := canonical.CanonicalMaterialization{
			ScopeID:      "state_snapshot:s3:hash-mixed",
			GenerationID: "gen-1",
			TerraformStateResources: []canonical.TerraformStateResourceRow{
				{
					UID:              "uid-emitted",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-ok",
					OwningRepoID:     "repo-a",
					OwningBackendUID: "backend-uid-1",
					OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
				},
				{
					UID:              "uid-blank-backend-uid",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-dup",
					OwningRepoID:     "repo-a",
					OwningBackendUID: "",
					OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
				},
				{
					UID:              "uid-no-owner",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-none",
					OwnershipOutcome: canonical.TerraformStateOwnershipNoOwner,
				},
				{
					UID:              "uid-ambiguous",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-ambig",
					OwnershipOutcome: canonical.TerraformStateOwnershipAmbiguousOwner,
				},
				{
					UID:              "uid-blank-identity-kind",
					BackendKind:      "",
					ScopeLocatorHash: "hash-x",
					OwnershipOutcome: canonical.TerraformStateOwnershipTransientFailure,
				},
				{
					UID:              "uid-blank-identity-hash",
					BackendKind:      "s3",
					ScopeLocatorHash: "",
					LocatorHash:      "",
					OwnershipOutcome: canonical.TerraformStateOwnershipTransientFailure,
				},
				{
					UID:              "uid-transient",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-timeout",
					OwnershipOutcome: canonical.TerraformStateOwnershipTransientFailure,
				},
				{
					UID:              "uid-unresolved-ownership",
					BackendKind:      "s3",
					ScopeLocatorHash: "hash-empty-repo",
					OwningRepoID:     "",
					OwningBackendUID: "backend-uid-2",
					OwnershipOutcome: canonical.TerraformStateOwnershipResolved,
				},
			},
		}
		parts, summary := TerraformStateTracksStateEdgePartsWithSummary(mat, 500, true, true)
		if len(parts) != 1 {
			t.Fatalf("parts = %d, want 1", len(parts))
		}
		emitted := parts[0].Parameters["rows"].([]map[string]any)
		if len(emitted) != 1 || emitted[0]["uid"] != "uid-emitted" {
			t.Fatalf("emitted rows = %#v, want only uid-emitted", emitted)
		}
		want := []TracksStateSkipCount{
			{Reason: TracksStateSkipReasonBlankBackendUID, Count: 1},
			{Reason: TracksStateSkipReasonNoOwner, Count: 1},
			{Reason: TracksStateSkipReasonAmbiguousOwner, Count: 1},
			{Reason: TracksStateSkipReasonBlankBackendIdentity, Count: 2},
			{Reason: TracksStateSkipReasonTransientFailure, Count: 1},
			{Reason: TracksStateSkipReasonUnresolvedOwnership, Count: 1},
		}
		if got := summary.NonZeroCounts(); !reflect.DeepEqual(got, want) {
			t.Fatalf("NonZeroCounts() = %+v, want %+v", got, want)
		}
		if summary.Total() != 7 {
			t.Fatalf("summary.Total() = %d, want 7", summary.Total())
		}
		if !summary.HasActionableSkips() {
			t.Fatalf("HasActionableSkips() = false, want true")
		}
	})

	t.Run("non_actionable_only_skips", func(t *testing.T) {
		t.Parallel()
		summary := SummarizeTerraformStateTracksStateSkips([]canonical.TerraformStateResourceRow{
			{UID: "u1", BackendKind: "s3", ScopeLocatorHash: "h1", OwnershipOutcome: canonical.TerraformStateOwnershipNoOwner},
			{UID: "u2", BackendKind: "s3", ScopeLocatorHash: "h2", OwnershipOutcome: canonical.TerraformStateOwnershipAmbiguousOwner},
			{UID: "u3", BackendKind: "", ScopeLocatorHash: "", OwnershipOutcome: canonical.TerraformStateOwnershipTransientFailure},
		}, true, true)
		if summary.Total() != 3 {
			t.Fatalf("summary.Total() = %d, want 3", summary.Total())
		}
		if summary.HasActionableSkips() {
			t.Fatalf("HasActionableSkips() = true, want false for non-actionable skips")
		}
	})
}

// TestTerraformPartHasNoRetiredDrainFields pins that terraform.Part keeps
// IsRetract without the retired NornicDB Drain/DrainVar fields.
func TestTerraformPartHasNoRetiredDrainFields(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeFor[Part]()
	if _, ok := typ.FieldByName("IsRetract"); !ok {
		t.Fatal("terraform.Part missing IsRetract field")
	}
	for _, retired := range []string{"Drain", "DrainVar"} {
		if _, ok := typ.FieldByName(retired); ok {
			t.Fatalf("terraform.Part still has retired field %s", retired)
		}
	}
}
