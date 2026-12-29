// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestAppendStaticEvidenceFactID(t *testing.T) {
	t.Parallel()

	plain := facts.Envelope{FactID: "scope-fact"}
	if got := appendStaticEvidenceFactID(nil, plain); !slices.Equal(got, []string{"scope-fact"}) {
		t.Fatalf("plain envelope = %v, want [scope-fact]", got)
	}
	digest := facts.Envelope{FactID: "digest", Payload: map[string]any{
		contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []string{"file-b", "file-a"},
	}}
	if got := appendStaticEvidenceFactID(nil, digest); !slices.Equal(got, []string{"file-b", "file-a"}) {
		t.Fatalf("digest envelope = %v, want [file-b file-a] in stashed order", got)
	}
	coerced := facts.Envelope{FactID: "digest", Payload: map[string]any{
		contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []any{"file-a", "file-b"},
	}}
	if got := appendStaticEvidenceFactID(nil, coerced); !slices.Equal(got, []string{"file-a", "file-b"}) {
		t.Fatalf("coerced envelope = %v, want [file-a file-b]", got)
	}
	for name, payload := range map[string]map[string]any{
		"nil payload":   nil,
		"missing key":   {"other": "x"},
		"nil value":     {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: nil},
		"wrong type":    {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: 42},
		"mixed list":    {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []any{"file-a", 42}},
		"empty strings": {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := facts.Envelope{FactID: "digest", Payload: payload}
			if got := appendStaticEvidenceFactID([]string{"prior"}, env); !slices.Equal(got, []string{"prior", "digest"}) {
				t.Fatalf("fallback = %v, want [prior digest]", got)
			}
		})
	}
}
