// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// BenchmarkDerivedScanPartitionTheory measures the existing mixed classifier
// against target-local calls to the same production classifier.
func BenchmarkDerivedScanPartitionTheory(b *testing.B) {
	const digest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	public := testutil.DerivedPartitionAdvisory("public", "vuln-intel://nvd/cve", "3.0.11-1~deb12u3")
	for _, targets := range []int{1, 2, 16} {
		partitioned := make([][]facts.Envelope, 0, targets)
		authorized := make([]evaluate.AuthorizedScanImpactEvidence, 0, targets)
		mixed := make([]facts.Envelope, 0, len(public)+2*targets)
		mixed = append(mixed, public...)
		for i := range targets {
			target := fmt.Sprintf("image://derived/%064x", i+1)
			input := append(slices.Clone(public), testutil.DerivedPartitionScan(
				fmt.Sprintf("bench-%d", i), target, "generation-bench", digest, "3.0.11-1~deb12u2",
			)...)
			partitioned = append(partitioned, input)
			authorized = append(authorized, evaluate.AuthorizedScanImpactEvidence{
				ScanTargetID: target, ScanGenerationID: "generation-bench",
				OSPackages: []facts.Envelope{input[len(public)]}, Analyses: []facts.Envelope{input[len(public)+1]},
				Advisories: public, AuthorityDependencies: []scfinding.AdvisoryAuthorityDependency{{
					Kind: "public_registration", ID: "registration-1", RevisionID: "revision-1",
					AdvisoryScopeID: public[0].ScopeID, AdvisoryGenerationID: public[0].GenerationID,
					ConfigFingerprint: "config-1", ProviderID: "debian", TrustedSourceClass: "debian",
					ContentProfile: "supply_chain_impact_v1",
				}}, Complete: true,
			})
			mixed = append(mixed, input[len(public):]...)
		}
		b.Run(fmt.Sprintf("mixed_%d", targets), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				_ = evaluate.BuildSupplyChainImpactFindings(mixed)
			}
		})
		b.Run(fmt.Sprintf("authorized_shared_%d", targets), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				if _, err := evaluate.BuildAuthorizedScanImpactFindings(nil, authorized); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("target_local_%d", targets), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				for _, input := range partitioned {
					_ = evaluate.BuildSupplyChainImpactFindings(input)
				}
			}
		})
	}
}

// BenchmarkDerivedScanSliceIdentityTheory measures a cache hit when the
// authorized loader reuses one immutable advisory slice for public evidence.
// A distinct slice must take the full-content fallback in production.
func BenchmarkDerivedScanSliceIdentityTheory(b *testing.B) {
	advisories := testutil.DerivedPartitionAdvisory("public", "vuln-intel://nvd/cve", "3.0.11-1~deb12u3")
	type sliceIdentity struct {
		first  *facts.Envelope
		length int
	}
	cache := map[sliceIdentity]struct{}{{first: &advisories[0], length: len(advisories)}: {}}
	b.Run("full_json_key", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := evaluate.AdvisoryIndexKey(advisories); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("same_slice_identity_hit", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, ok := cache[sliceIdentity{first: &advisories[0], length: len(advisories)}]; !ok {
				b.Fatal("same immutable advisory slice missed cache")
			}
		}
	})
}

// BenchmarkDerivedScanAdvisoryPreparationTheory measures the actual
// deduplication, ordering, and content key work for one shared public slice.
func BenchmarkDerivedScanAdvisoryPreparationTheory(b *testing.B) {
	advisories := testutil.DerivedPartitionAdvisory("public", "vuln-intel://nvd/cve", "3.0.11-1~deb12u3")
	type sliceIdentity struct {
		first  *facts.Envelope
		length int
	}
	prepare := func() {
		ordered, err := evaluate.DeduplicateScanImpactEnvelopes(advisories)
		if err != nil {
			b.Fatal(err)
		}
		sort.Slice(ordered, func(i, j int) bool {
			if ordered[i].ScopeID != ordered[j].ScopeID {
				return ordered[i].ScopeID < ordered[j].ScopeID
			}
			return ordered[i].FactID < ordered[j].FactID
		})
		if _, err := evaluate.AdvisoryIndexKey(ordered); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("full_preparation_16", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			for range 16 {
				prepare()
			}
		}
	})
	b.Run("same_immutable_slice_16", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			cache := make(map[sliceIdentity]struct{}, 1)
			for range 16 {
				key := sliceIdentity{first: &advisories[0], length: len(advisories)}
				if _, exists := cache[key]; exists {
					continue
				}
				prepare()
				cache[key] = struct{}{}
			}
		}
	})
}
