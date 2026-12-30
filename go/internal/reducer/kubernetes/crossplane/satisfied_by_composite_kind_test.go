// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// rowsByClaimUID indexes extractor rows by claim_uid for order-free asserts.
func rowsByClaimUID(rows []map[string]any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		out[row["claim_uid"].(string)] = row
	}
	return out
}

// TestExtractCrossplaneSatisfiedByEdgeRowsResolvesDirectCompositeResource is
// the failing-first proof for issue #12641: a direct Composite Resource (XR)
// whose kind is the XRD's spec.names.kind must resolve to that XRD, both when
// the XRD declares no claimNames (a cluster-scoped-only XRD, the shape
// platform repos use for XIRSARole/XKarpenterNodeRole) and when it declares
// both. The Claim of the dual XRD still resolves through claimNames.kind, and
// each row names the join that produced it.
func TestExtractCrossplaneSatisfiedByEdgeRowsResolvesDirectCompositeResource(t *testing.T) {
	t.Parallel()

	compositeOnlyXRD := crossplaneContentEntityEnvelope("xrd:irsa", crossplaneEntityTypeXRD, map[string]any{
		"group":      "platform.example.com",
		"kind":       "XIRSARole",
		"claim_kind": "",
	})
	dualXRD := crossplaneContentEntityEnvelope("xrd:bucket", crossplaneEntityTypeXRD, map[string]any{
		"group":      "platform.example.com",
		"kind":       "XS3Bucket",
		"claim_kind": "S3Bucket",
	})
	irsaXR := crossplaneContentEntityEnvelope("k8s:xr-irsa", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "platform.example.com/v1alpha1",
		"kind":        "XIRSARole",
	})
	bucketXR := crossplaneContentEntityEnvelope("k8s:xr-bucket", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "platform.example.com/v1",
		"kind":        "XS3Bucket",
	})
	bucketClaim := crossplaneContentEntityEnvelope("k8s:claim-bucket", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "platform.example.com/v1",
		"kind":        "S3Bucket",
	})

	rows, tally, err := ExtractCrossplaneSatisfiedByEdgeRows([]facts.Envelope{
		compositeOnlyXRD, dualXRD, irsaXR, bucketXR, bucketClaim,
	})
	if err != nil {
		t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3: %#v", len(rows), rows)
	}
	want := map[string]struct{ xrd, mode, kind string }{
		"k8s:xr-irsa":      {"xrd:irsa", crossplaneSatisfiedByResolutionModeGroupCompositeKind, "XIRSARole"},
		"k8s:xr-bucket":    {"xrd:bucket", crossplaneSatisfiedByResolutionModeGroupCompositeKind, "XS3Bucket"},
		"k8s:claim-bucket": {"xrd:bucket", crossplaneSatisfiedByResolutionModeGroupClaimKind, "S3Bucket"},
	}
	byClaim := rowsByClaimUID(rows)
	for claimUID, expect := range want {
		row, ok := byClaim[claimUID]
		if !ok {
			t.Errorf("no row for %s: %#v", claimUID, rows)
			continue
		}
		if row["xrd_uid"] != expect.xrd || row["resolution_mode"] != expect.mode ||
			row["claim_kind"] != expect.kind || row["claim_group"] != "platform.example.com" ||
			row["rel_type"] != "SATISFIED_BY" {
			t.Errorf("row %s = %#v, want xrd %s mode %s kind %s", claimUID, row, expect.xrd, expect.mode, expect.kind)
		}
	}
	if got := tally.materialized[crossplaneSatisfiedByResolutionModeGroupCompositeKind]; got != 2 {
		t.Errorf("tally.materialized[group_composite_kind] = %d, want 2", got)
	}
	if got := tally.materialized[crossplaneSatisfiedByResolutionModeGroupClaimKind]; got != 1 {
		t.Errorf("tally.materialized[group_claim_kind] = %d, want 1", got)
	}
	if tally.ambiguousSkipped != 0 {
		t.Errorf("tally.ambiguousSkipped = %d, want 0", tally.ambiguousSkipped)
	}
}

// TestExtractCrossplaneSatisfiedByEdgeRowsCompositeKindNegativeCases proves
// a composite-kind join needs the exact (group, kind): the XR kind under a
// different group, a different kind under the XRD's group, and an XRD that
// carries neither a composite kind nor a claim kind all resolve to nothing.
func TestExtractCrossplaneSatisfiedByEdgeRowsCompositeKindNegativeCases(t *testing.T) {
	t.Parallel()

	xrd := crossplaneContentEntityEnvelope("xrd:irsa", crossplaneEntityTypeXRD, map[string]any{
		"group":      "platform.example.com",
		"kind":       "XIRSARole",
		"claim_kind": "",
	})
	kindlessXRD := crossplaneContentEntityEnvelope("xrd:kindless", crossplaneEntityTypeXRD, map[string]any{
		"group":      "queue.example.com",
		"kind":       "",
		"claim_kind": "",
	})
	otherGroup := crossplaneContentEntityEnvelope("k8s:other-group", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "other.example.com/v1alpha1",
		"kind":        "XIRSARole",
	})
	otherKind := crossplaneContentEntityEnvelope("k8s:other-kind", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "platform.example.com/v1alpha1",
		"kind":        "XKarpenterNodeRole",
	})
	queueObject := crossplaneContentEntityEnvelope("k8s:queue", crossplaneEntityTypeK8sResource, map[string]any{
		"api_version": "queue.example.com/v1alpha1",
		"kind":        "XSQSEventBridge",
	})

	rows, tally, err := ExtractCrossplaneSatisfiedByEdgeRows([]facts.Envelope{
		xrd, kindlessXRD, otherGroup, otherKind, queueObject,
	})
	if err != nil {
		t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0: %#v", len(rows), rows)
	}
	if got := tally.totalMaterialized() + tally.ambiguousSkipped; got != 0 {
		t.Errorf("tally has %d entries, want 0", got)
	}
}

// TestExtractCrossplaneSatisfiedByEdgeRowsCompositeKindAmbiguity proves the
// fail-closed rule spans both joins: two XRDs declaring the same composite
// (group, kind), and one XRD whose claim kind equals another XRD's composite
// kind in the same group, each leave the candidate unresolved and counted
// ambiguous, never a picked representative.
func TestExtractCrossplaneSatisfiedByEdgeRowsCompositeKindAmbiguity(t *testing.T) {
	t.Parallel()

	cases := map[string][]facts.Envelope{
		"same composite kind twice": {
			crossplaneContentEntityEnvelope("xrd:queue-a", crossplaneEntityTypeXRD, map[string]any{
				"group": "platform.example.com", "kind": "XSQSEventBridge", "claim_kind": "",
			}),
			crossplaneContentEntityEnvelope("xrd:queue-b", crossplaneEntityTypeXRD, map[string]any{
				"group": "platform.example.com", "kind": "XSQSEventBridge", "claim_kind": "SQSEventBridge",
			}),
		},
		"claim kind of one equals composite kind of another": {
			crossplaneContentEntityEnvelope("xrd:claim-side", crossplaneEntityTypeXRD, map[string]any{
				"group": "platform.example.com", "kind": "XWrapper", "claim_kind": "XSQSEventBridge",
			}),
			crossplaneContentEntityEnvelope("xrd:composite-side", crossplaneEntityTypeXRD, map[string]any{
				"group": "platform.example.com", "kind": "XSQSEventBridge", "claim_kind": "",
			}),
		},
	}
	for name, xrds := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			candidate := crossplaneContentEntityEnvelope("k8s:queue", crossplaneEntityTypeK8sResource, map[string]any{
				"api_version": "platform.example.com/v1alpha1",
				"kind":        "XSQSEventBridge",
			})
			rows, tally, err := ExtractCrossplaneSatisfiedByEdgeRows(append([]facts.Envelope{candidate}, xrds...))
			if err != nil {
				t.Fatalf("ExtractCrossplaneSatisfiedByEdgeRows() error = %v, want nil", err)
			}
			if len(rows) != 0 {
				t.Fatalf("len(rows) = %d, want 0 (ambiguous match must not fabricate an edge): %#v", len(rows), rows)
			}
			if tally.ambiguousSkipped != 1 {
				t.Errorf("tally.ambiguousSkipped = %d, want 1", tally.ambiguousSkipped)
			}
		})
	}
}
