// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decision

import (
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestAdmissionDecisionHelpers(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	if got := AdmissionNow(func() time.Time { return fixed }); !got.Equal(fixed) {
		t.Fatalf("AdmissionNow(fixed) = %v, want %v", got, fixed)
	}
	if got := AdmissionNow(nil); got.IsZero() {
		t.Fatal("AdmissionNow(nil) returned zero time")
	}

	cases := []struct {
		score float64
		want  string
	}{
		{0.95, "high"},
		{0.90, "high"},
		{0.75, "medium"},
		{0.70, "medium"},
		{0.10, "low"},
		{0, "unknown"},
		{-1, "unknown"},
	}
	for _, tc := range cases {
		if got := AdmissionConfidenceBucket(tc.score); got != tc.want {
			t.Errorf("AdmissionConfidenceBucket(%v) = %q, want %q", tc.score, got, tc.want)
		}
	}

	d := NewAdmissionDecision(
		reducercontract.DomainWorkloadMaterialization,
		AdmissionStateAdmitted,
		"admitted_exact",
		" scope-1 ", " gen-1 ", " Workload ", " wl-1 ", " Deployment ", " dep-1 ",
		fixed,
	)
	if d.DecisionID == "" || d.ScopeID != "scope-1" || d.GenerationID != "gen-1" || d.State != AdmissionStateAdmitted {
		t.Fatalf("unexpected AdmissionDecision: %+v", d)
	}
	ev := NewAdmissionDecisionEvidence(d, " fact-1 ", " runtime_match ", nil, fixed)
	if ev.EvidenceID == "" || ev.DecisionID != d.DecisionID || ev.Detail == nil {
		t.Fatalf("unexpected AdmissionDecisionEvidence: %+v", ev)
	}
}
