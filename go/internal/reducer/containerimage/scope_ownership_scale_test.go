// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"encoding/json"
	"fmt"
	"testing"
)

// TestContainerImageSupportCardinalityBoundedAtProductionFanOut measures the
// corpus-level support row and serialized payload byte reduction on a
// production-like 156-scope x 1,082-digest fan-out with 20 rotating-evidence
// warning-held prior copies per owned ref, verifying the 5-digest result stays
// well below the 256 MiB supply-chain impact per-intent evidence budget (#12152).
func TestContainerImageSupportCardinalityBoundedAtProductionFanOut(t *testing.T) {
	t.Parallel()

	const (
		scopeCount             = 156
		ownerCount             = 26
		digestCount            = 1082
		rotatingPriorCopies    = 20
		queryDigestCount       = 5
		supplyChainBudgetBytes = 256 << 20
	)

	decisions := make([]ContainerImageIdentityDecision, digestCount)
	queryDigests := make(map[string]struct{}, queryDigestCount)
	for i := range digestCount {
		ownerRepo := fmt.Sprintf("repository:r_owner_%03d", i%ownerCount)
		digest := fmt.Sprintf("sha256:%064x", i+1)
		if i < queryDigestCount {
			queryDigests[digest] = struct{}{}
		}
		decisions[i] = ContainerImageIdentityDecision{
			ImageRef:            fmt.Sprintf("ghcr.io/example-org/app-%03d@%s", i%ownerCount, digest),
			Digest:              digest,
			RepositoryID:        ownerRepo,
			IdentityStrength:    "exact_digest",
			Outcome:             "resolved",
			CanonicalWrites:     1,
			SourceRepositoryIDs: []string{ownerRepo},
			EvidenceFactIDs:     []string{fmt.Sprintf("fact-current-%04d", i)},
		}
	}

	var beforeTotalRows, afterTotalRows int
	var before5DigestRows, after5DigestRows int
	var before5DigestBytes, after5DigestBytes int64
	var unrelatedScopeAfterRows int

	for s := range scopeCount {
		var scopeID, ownerRepo string
		if s < ownerCount {
			ownerRepo = fmt.Sprintf("repository:r_owner_%03d", s)
			scopeID = fmt.Sprintf("git:repo:r_owner_%03d", s)
		} else {
			ownerRepo = fmt.Sprintf("repository:r_unrelated_%03d", s)
			scopeID = fmt.Sprintf("git:repo:r_unrelated_%03d", s)
		}

		// Build 20 rotating-EvidenceFactIDs warning-held prior copies for owned refs.
		var prior []ContainerImageIdentityPriorSupport
		if s < ownerCount {
			for i := s; i < digestCount; i += ownerCount {
				d := decisions[i]
				baseRow, err := containerImageIdentitySupportFromDecision(d)
				if err != nil {
					t.Fatalf("supportFromDecision(%d): %v", i, err)
				}
				for copyIdx := range rotatingPriorCopies {
					prior = append(prior, ContainerImageIdentityPriorSupport{
						Digest:              baseRow.Digest,
						ImageRef:            baseRow.ImageRef,
						RepositoryID:        baseRow.RepositoryID,
						Outcome:             baseRow.Outcome,
						IdentityStrength:    baseRow.IdentityStrength,
						CanonicalWrites:     baseRow.CanonicalWrites,
						SourceRepositoryIDs: baseRow.SourceRepositoryIDs,
						SourceLayers:        baseRow.SourceLayers,
						EvidenceFactIDs:     []string{fmt.Sprintf("fact-held-%04d-%02d", i, copyIdx)},
					})
				}
			}
		}

		// Baseline (pre-#12152): every scope receives all corpus decisions plus all
		// rotating-EvidenceFactIDs prior rows without semantic dedup.
		beforeTotalRows += len(decisions) + len(prior)
		for _, d := range decisions {
			if _, hit := queryDigests[d.Digest]; hit {
				row, err := containerImageIdentitySupportFromDecision(d)
				if err != nil {
					t.Fatalf("baseline row: %v", err)
				}
				encoded, err := json.Marshal(row)
				if err != nil {
					t.Fatalf("marshal baseline row: %v", err)
				}
				before5DigestRows++
				before5DigestBytes += int64(len(encoded))
			}
		}
		for _, p := range prior {
			if _, hit := queryDigests[p.Digest]; hit {
				row, err := containerImageIdentitySupportFromPrior(p)
				if err != nil {
					t.Fatalf("baseline prior row: %v", err)
				}
				encoded, err := json.Marshal(row)
				if err != nil {
					t.Fatalf("marshal baseline prior: %v", err)
				}
				before5DigestRows++
				before5DigestBytes += int64(len(encoded))
			}
		}

		// Shipped (#12152): scope ownership filter (1B-i) + semantic prior dedup (1A-i).
		owned := filterContainerImageIdentityDecisionsForScope(scopeID, ownerRepo, nil, decisions)
		set, err := buildContainerImageIdentitySupportSet(ContainerImageIdentityWrite{
			ScopeID:   scopeID,
			Decisions: owned,
		}, prior)
		if err != nil {
			t.Fatalf("buildContainerImageIdentitySupportSet(%s): %v", scopeID, err)
		}
		afterTotalRows += len(set.Supports)
		if s >= ownerCount {
			unrelatedScopeAfterRows += len(set.Supports)
		}
		for _, row := range set.Supports {
			if _, hit := queryDigests[row.Digest]; hit {
				encoded, err := json.Marshal(row)
				if err != nil {
					t.Fatalf("marshal shipped row: %v", err)
				}
				after5DigestRows++
				after5DigestBytes += int64(len(encoded))
			}
		}
	}

	t.Logf(
		"scaled fan-out (%d scopes x %d digests + %dx held prior): total_rows before=%d after=%d (%.1fx); 5_digest_rows before=%d after=%d (%.1fx); 5_digest_bytes before=%d after=%d (budget=%d)",
		scopeCount, digestCount, rotatingPriorCopies,
		beforeTotalRows, afterTotalRows, float64(beforeTotalRows)/float64(afterTotalRows),
		before5DigestRows, after5DigestRows, float64(before5DigestRows)/float64(after5DigestRows),
		before5DigestBytes, after5DigestBytes, supplyChainBudgetBytes,
	)

	if afterTotalRows != digestCount {
		t.Fatalf("afterTotalRows = %d, want %d (baseline was %d)", afterTotalRows, digestCount, beforeTotalRows)
	}
	if unrelatedScopeAfterRows != 0 {
		t.Fatalf("unrelatedScopeAfterRows = %d, want 0", unrelatedScopeAfterRows)
	}
	if after5DigestRows != queryDigestCount {
		t.Fatalf("after5DigestRows = %d, want %d (baseline was %d)", after5DigestRows, queryDigestCount, before5DigestRows)
	}
	if after5DigestBytes >= supplyChainBudgetBytes {
		t.Fatalf("after5DigestBytes = %d, want << %d", after5DigestBytes, supplyChainBudgetBytes)
	}
}
