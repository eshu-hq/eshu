// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"fmt"
	"reflect"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestSupplyChainImpactCrossScopeInterestModesAndCaps(t *testing.T) {
	t.Parallel()

	intent := reducercontract.Intent{IntentID: "sci-1", Domain: reducercontract.DomainSupplyChainImpact}

	// Pure vulnerability_intelligence full pass: bounded and not producer-relevant.
	pure := SupplyChainImpactCrossScopeInterest(intent, SupplyChainImpactLoadedEvidence{})
	if pure.Mode != reducercontract.CrossScopeInterestModeReplace || pure.Unbounded || pure.ProducerRelevant {
		t.Fatalf("pure vuln pass interest = %+v, want replace bounded ProducerRelevant=false", pure)
	}

	// Full complete pass with digests/image_refs/repos.
	full := SupplyChainImpactCrossScopeInterest(intent, SupplyChainImpactLoadedEvidence{
		Filter: SupplyChainImpactFactFilter{
			SubjectDigests: []string{" SHA256:AAA "},
			ImageRefs:      []string{"GHCR.io/Org/App:v1"},
			RepositoryIDs:  []string{"repository:github.com/org/app", "github.com/org/app"},
		},
	})
	if full.Mode != reducercontract.CrossScopeInterestModeReplace || full.Unbounded || !full.ProducerRelevant {
		t.Fatalf("full pass interest = %+v", full)
	}
	if !reflect.DeepEqual(full.Digests, []string{"sha256:aaa"}) ||
		!reflect.DeepEqual(full.ImageRefs, []string{"ghcr.io/org/app:v1"}) ||
		!reflect.DeepEqual(full.RepositoryIDs, []string{"github.com/org/app"}) {
		t.Fatalf("full pass normalized keys = %+v", full)
	}

	// #9779 scoped pass emits Union mode.
	scoped := SupplyChainImpactCrossScopeInterest(intent, SupplyChainImpactLoadedEvidence{
		Scoped: &ScopedSupplyChainImpactScope{Cves: []string{"CVE-2026-0001"}},
		Filter: SupplyChainImpactFactFilter{SubjectDigests: []string{"sha256:bbb"}},
	})
	if scoped.Mode != reducercontract.CrossScopeInterestModeUnion || scoped.Unbounded || !scoped.ProducerRelevant {
		t.Fatalf("scoped pass interest = %+v, want union bounded relevant", scoped)
	}

	// Partial pass fails open to unbounded with empty arrays.
	partial := SupplyChainImpactCrossScopeInterest(intent, SupplyChainImpactLoadedEvidence{
		Truncation: SupplyChainImpactTruncation{Budget: true},
		Filter:     SupplyChainImpactFactFilter{SubjectDigests: []string{"sha256:ccc"}},
	})
	if !partial.Unbounded || !partial.ProducerRelevant || len(partial.Digests) != 0 {
		t.Fatalf("partial pass interest = %+v, want unbounded empty arrays", partial)
	}

	// Over-cap pass fails open to unbounded.
	many := make([]string, reducercontract.MaxCrossScopeTargetingKeys+1)
	for i := range many {
		many[i] = fmt.Sprintf("sha256:%064d", i)
	}
	overCap := SupplyChainImpactCrossScopeInterest(intent, SupplyChainImpactLoadedEvidence{
		Filter: SupplyChainImpactFactFilter{SubjectDigests: many},
	})
	if !overCap.Unbounded || !overCap.ProducerRelevant || len(overCap.Digests) != 0 {
		t.Fatalf("over-cap interest = %+v, want unbounded empty arrays", overCap)
	}
}
