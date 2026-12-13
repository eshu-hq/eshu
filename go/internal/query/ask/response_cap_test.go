// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ask

import (
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/evidence"
)

// TestBuildAskResponseCapsLimitationsAndEvidenceHandles feeds more than the
// cap through the production response builder and asserts both lists are cut
// deterministically with a truncation signal in limitations.
func TestBuildAskResponseCapsLimitationsAndEvidenceHandles(t *testing.T) {
	t.Parallel()

	limitations := make([]string, 0, askMaxLimitations+20)
	for i := 0; i < askMaxLimitations+20; i++ {
		limitations = append(limitations, fmt.Sprintf("limitation %03d", i))
	}
	handles := make([]evidence.EvidenceCitationHandle, 0, askMaxEvidenceHandles+30)
	for i := 0; i < askMaxEvidenceHandles+30; i++ {
		handles = append(handles, evidence.EvidenceCitationHandle{Kind: "entity", EntityID: fmt.Sprintf("entity-%03d", i)})
	}
	ans := AskAnswer{
		Limitations: limitations,
		Packets: []AnswerPacket{{
			Supported:       true,
			TruthClass:      AnswerTruthDeterministic,
			Summary:         "ok",
			EvidenceHandles: handles,
		}},
	}

	resp := buildAskResponse(ans, "what is x", "")

	if got, max := len(resp.EvidenceHandles), askMaxEvidenceHandles; got != max {
		t.Fatalf("len(evidence_handles) = %d, want %d", got, max)
	}
	if got := resp.EvidenceHandles[0].EntityID; got != "entity-000" {
		t.Fatalf("first handle = %q, want leading prefix kept", got)
	}
	if len(resp.Limitations) > askMaxLimitations+2 {
		t.Fatalf("len(limitations) = %d, want <= %d", len(resp.Limitations), askMaxLimitations+2)
	}
	for _, token := range []string{askLimitationsTruncated, askEvidenceHandlesTruncated} {
		if !slices.Contains(resp.Limitations, token) {
			t.Fatalf("limitations missing %q: tail=%v", token, resp.Limitations[len(resp.Limitations)-3:])
		}
	}
	if len(ans.Limitations) != askMaxLimitations+20 || len(ans.Packets[0].EvidenceHandles) != askMaxEvidenceHandles+30 {
		t.Fatalf("input answer was mutated")
	}
}

func TestBuildAskResponseBelowCapAddsNoTruncationSignal(t *testing.T) {
	t.Parallel()

	resp := buildAskResponse(AskAnswer{Limitations: []string{"one"}}, "what is x", "")
	for _, token := range []string{askLimitationsTruncated, askEvidenceHandlesTruncated} {
		if slices.Contains(resp.Limitations, token) {
			t.Fatalf("unexpected %q in %v", token, resp.Limitations)
		}
	}
}

// TestCapAskResponseDoesNotWriteIntoSourceLimitations proves a handles-only
// cut appends its truncation token to a copy, never into spare capacity of the
// limitations slice the response was built from.
func TestCapAskResponseDoesNotWriteIntoSourceLimitations(t *testing.T) {
	t.Parallel()

	source := make([]string, 1, 8)
	source[0] = "kept"
	handles := make([]evidence.EvidenceCitationHandle, askMaxEvidenceHandles+1)
	resp := askResponse{Limitations: source, EvidenceHandles: handles}

	capAskResponse(&resp)

	if !slices.Contains(resp.Limitations, askEvidenceHandlesTruncated) {
		t.Fatalf("limitations = %v, want %q", resp.Limitations, askEvidenceHandlesTruncated)
	}
	if spare := source[:2][1]; spare != "" {
		t.Fatalf("source backing array mutated: spare slot = %q", spare)
	}
}
