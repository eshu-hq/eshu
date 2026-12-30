// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
)

// TestExtractOverlayEnvironmentsReturnsSortedEnvironments pins the Wave 2
// migration of ExtractOverlayEnvironmentsFromEnvelopes (and the shared
// ExtractWorkloadCandidates path in candidate_loader.go) from the
// hand-rolled sortedKeys helper to slices.Sorted(maps.Keys(...)): overlay
// environments collected in file order must come out sorted per repository,
// and non-file envelopes must be ignored.
func TestExtractOverlayEnvironmentsReturnsSortedEnvironments(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{FactKind: "repository", Payload: map[string]any{"graph_id": "r1", "name": "repo"}},
		{FactKind: "file", Payload: map[string]any{"repo_id": "r1", "relative_path": "overlays/zebra/svc.yaml"}},
		{FactKind: "file", Payload: map[string]any{"repo_id": "r1", "relative_path": "overlays/apple/svc.yaml"}},
		{FactKind: "file", Payload: map[string]any{"repo_id": "", "relative_path": "overlays/zebra/svc.yaml"}},
	}

	got := workload.ExtractOverlayEnvironmentsFromEnvelopes(envelopes)
	want := map[string][]string{"r1": {"apple", "zebra"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractOverlayEnvironmentsFromEnvelopes = %v, want %v", got, want)
	}
}

// TestExtractOverlayEnvironmentsEmptyInputReturnsNothing pins the empty-input
// behavior of the migrated call: no file envelopes means no environments.
func TestExtractOverlayEnvironmentsEmptyInputReturnsNothing(t *testing.T) {
	t.Parallel()

	if got := workload.ExtractOverlayEnvironmentsFromEnvelopes(nil); len(got) != 0 {
		t.Fatalf("ExtractOverlayEnvironmentsFromEnvelopes(nil) = %v, want empty", got)
	}
}
