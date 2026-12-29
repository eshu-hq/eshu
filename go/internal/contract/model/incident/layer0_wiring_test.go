// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"testing"
)

func TestLayer0IncidentContract(t *testing.T) {
	if Family == "" || EvidenceSource == "" {
		t.Fatalf("Family and EvidenceSource must not be empty")
	}
	if DerivedWindow <= 0 {
		t.Fatalf("DerivedWindow must be positive")
	}
	if ResolutionFindingIDExact == "" || ConfidenceExact == "" || MatchedFieldTitle == "" {
		t.Fatalf("resolution/confidence/matched constants must not be empty")
	}
	e := IncidentEvidence{IncidentUID: "i", Title: "title"}
	if e.IncidentUID == "" {
		t.Fatalf("IncidentEvidence must carry fields")
	}
}
