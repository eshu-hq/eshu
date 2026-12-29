// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
)

// A loaded Kubernetes correlation decision names the digest a live workload
// runs. The follow-up filter must ask for that digest's image identity, SBOM
// attachment, and OCI evidence, and for its image reference, so a
// runtime-first pass reaches the vulnerable components of what is running.
func TestSupplyChainImpactFilterCarriesKubernetesRuntimeDigestAndImageRef(t *testing.T) {
	t.Parallel()

	const digest = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	filter := SupplyChainImpactFilter([]facts.Envelope{{
		FactID:   "k8s-1",
		FactKind: kubernetescorrelation.KubernetesCorrelationFactKind,
		Payload: map[string]any{
			"source_digest":   digest,
			"image_ref":       "registry.example/api@" + digest,
			"outcome":         "exact",
			"join_mode":       "digest",
			"provenance_only": false,
		},
	}})

	if !slices.Contains(filter.SubjectDigests, digest) {
		t.Fatalf("SubjectDigests = %v, want %s", filter.SubjectDigests, digest)
	}
	if !slices.Contains(filter.ImageRefs, "registry.example/api@"+digest) {
		t.Fatalf("ImageRefs = %v, want the live image reference", filter.ImageRefs)
	}
}

// A decision that cannot prove runtime (tag-derived, stale, provenance-only)
// can never change a finding, so it must not widen the evidence load.
func TestSupplyChainImpactFilterSkipsNonPromotableKubernetesDecisions(t *testing.T) {
	t.Parallel()

	const digest = "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	decision := func(outcome, joinMode string, provenanceOnly bool) facts.Envelope {
		return facts.Envelope{
			FactID:   "k8s-" + outcome + "-" + joinMode,
			FactKind: kubernetescorrelation.KubernetesCorrelationFactKind,
			Payload: map[string]any{
				"source_digest":   digest,
				"image_ref":       "registry.example/api:latest",
				"outcome":         outcome,
				"join_mode":       joinMode,
				"provenance_only": provenanceOnly,
			},
		}
	}
	filter := SupplyChainImpactFilter([]facts.Envelope{
		decision("derived", "repository_tag", true),
		decision("stale", "", true),
		decision("exact", "digest", true),
	})

	if len(filter.SubjectDigests) != 0 || len(filter.ImageRefs) != 0 {
		t.Fatalf("SubjectDigests=%v ImageRefs=%v, want none from non-promotable decisions", filter.SubjectDigests, filter.ImageRefs)
	}
}
