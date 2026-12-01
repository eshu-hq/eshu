// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCrossScopeTargetingNormalizationAndCaps(t *testing.T) {
	t.Parallel()

	gotKeys := NormalizeCrossScopeKeys([]string{" SHA256:BBB ", "sha256:aaa", "", "sha256:bbb"})
	wantKeys := []string{"sha256:aaa", "sha256:bbb"}
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("NormalizeCrossScopeKeys() = %v, want %v", gotKeys, wantKeys)
	}
	if empty := NormalizeCrossScopeKeys(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("NormalizeCrossScopeKeys(nil) = %#v, want non-nil empty slice", empty)
	}

	gotRepos := NormalizeCrossScopeRepositoryIDs([]string{
		" Repository:GitHub.com/Org/App ",
		"github.com/org/app",
		"oci-registry://GHCR.io/Org/Img",
		" ",
	})
	wantRepos := []string{"github.com/org/app", "oci-registry://ghcr.io/org/img"}
	if !reflect.DeepEqual(gotRepos, wantRepos) {
		t.Fatalf("NormalizeCrossScopeRepositoryIDs() = %v, want %v", gotRepos, wantRepos)
	}

	overCap := make([]string, MaxCrossScopeTargetingKeys+1)
	for i := range overCap {
		overCap[i] = fmt.Sprintf("sha256:%064d", i)
	}
	changed := BuildCrossScopeChangedKeys(overCap, nil, nil, false)
	if !changed.Unbounded || len(changed.Digests) != 0 {
		t.Fatalf("over-cap changed keys = %+v, want unbounded with empty arrays", changed)
	}

	merged := MergeCrossScopeChangedKeys([]*CrossScopeChangedKeys{
		BuildCrossScopeChangedKeys([]string{"SHA256:1"}, nil, []string{"repository:org/a"}, false),
		BuildCrossScopeChangedKeys([]string{"sha256:2"}, []string{"GHCR.io/a:1"}, []string{"ORG/A"}, false),
	})
	if merged.Unbounded ||
		!reflect.DeepEqual(merged.Digests, []string{"sha256:1", "sha256:2"}) ||
		!reflect.DeepEqual(merged.ImageRefs, []string{"ghcr.io/a:1"}) ||
		!reflect.DeepEqual(merged.RepositoryIDs, []string{"org/a"}) {
		t.Fatalf("MergeCrossScopeChangedKeys() = %+v", merged)
	}

	mergedNil := MergeCrossScopeChangedKeys([]*CrossScopeChangedKeys{
		BuildCrossScopeChangedKeys([]string{"sha256:1"}, nil, nil, false),
		nil,
	})
	if !mergedNil.Unbounded || len(mergedNil.Digests) != 0 {
		t.Fatalf("MergeCrossScopeChangedKeys(with nil) = %+v, want unbounded", mergedNil)
	}

	irrelevant := BuildCrossScopeInterest(CrossScopeInterestModeReplace, nil, nil, nil, false)
	if irrelevant.Unbounded || irrelevant.ProducerRelevant || irrelevant.Mode != CrossScopeInterestModeReplace {
		t.Fatalf("empty interest = %+v, want bounded ProducerRelevant=false", irrelevant)
	}
	partial := BuildCrossScopeInterest(CrossScopeInterestModeUnion, []string{"sha256:1"}, nil, nil, true)
	if !partial.Unbounded || !partial.ProducerRelevant || partial.Mode != CrossScopeInterestModeUnion || len(partial.Digests) != 0 {
		t.Fatalf("unbounded interest = %+v, want unbounded ProducerRelevant=true empty arrays", partial)
	}
	if !strings.Contains(CrossScopeCompletionMergeKeysSQL, "targeting_merge_epoch = cross_scope_completion_events.targeting_merge_epoch + 1") {
		t.Fatalf("CrossScopeCompletionMergeKeysSQL missing targeting_merge_epoch increment:\n%s", CrossScopeCompletionMergeKeysSQL)
	}
}
