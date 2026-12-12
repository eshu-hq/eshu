// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestShouldPersistPosturesEachSignalAloneSuffices pins that any one inspector2
// signal persists the posture store: posture facts, an inspector2 control-plane
// resource, an inspector2 service slice, or an inspector2 warning. A rule that
// required two of them would drop a posture store the collector did answer. A
// multi-service pass that retracts inspector2 as absent persists it too.
func TestShouldPersistPosturesEachSignalAloneSuffices(t *testing.T) {
	t.Parallel()

	inspectorControlPlane := controlPlaneExtraction{
		observedControlServices: map[string]struct{}{"inspector2": {}},
	}
	inspectorWarning := map[string]coverageWarning{
		"inspector2": {warningKind: "loader_failed", errorClass: "throttled"},
	}
	cases := []struct {
		name         string
		scopeID      string
		postures     []decodedPosture
		controlPlane controlPlaneExtraction
		warnings     map[string]coverageWarning
		want         bool
	}{
		{name: "no signal, another service's slice", scopeID: warningScopeID + ":guardduty", want: false},
		{name: "no signal, inspector2 absent", scopeID: warningScopeID, want: true},
		{name: "posture facts only", scopeID: warningScopeID, postures: []decodedPosture{{}}, want: true},
		{name: "control plane only", scopeID: warningScopeID, controlPlane: inspectorControlPlane, want: true},
		{name: "inspector2 slice only", scopeID: warningScopeID + ":inspector2", want: true},
		{name: "warning only", scopeID: warningScopeID, warnings: inspectorWarning, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			coverage := computeBatchServiceCoverage(
				tc.scopeID, nil, tc.postures, nil, nil, tc.controlPlane, tc.warnings, nil, false, false,
			)
			if got := coverage.shouldPersistPostures(); got != tc.want {
				t.Fatalf("shouldPersistPostures() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestCoverageWarningKeepsSmallestErrorClassForSameKind pins the tie-break when
// two warnings for one service share a warning_kind: the lexically smallest
// error_class wins in either fact order.
func TestCoverageWarningKeepsSmallestErrorClassForSameKind(t *testing.T) {
	t.Parallel()

	throttled := warningEnvelope("w-gd-throttled", "guardduty", "loader_failed", "throttled")
	denied := warningEnvelope("w-gd-denied", "guardduty", "loader_failed", "access_denied")
	for _, order := range [][]facts.Envelope{{throttled, denied}, {denied, throttled}} {
		covered, _, _, _, quarantined, err := decodeCoverageWarnings(warningScopeID, order)
		if err != nil {
			t.Fatalf("decodeCoverageWarnings() error = %v", err)
		}
		if len(quarantined) != 0 {
			t.Fatalf("quarantined = %v, want none", quarantined)
		}
		want := coverageWarning{warningKind: "loader_failed", errorClass: "access_denied"}
		if got := covered["guardduty"]; got != want {
			t.Fatalf("order %s,%s: covered[guardduty] = %+v, want %+v",
				order[0].FactID, order[1].FactID, got, want)
		}
	}
}
