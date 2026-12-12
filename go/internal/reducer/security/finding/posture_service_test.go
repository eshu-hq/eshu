// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// postureCutWarningFor is a posture-truncated warning naming service.
func postureCutWarningFor(factID, service string) facts.Envelope {
	envelope := warningEnvelope(factID, service, "loader_failed", "network_timeout")
	envelope.Payload["attributes"] = map[string]any{
		"effect": cloud.AWSWarningEffectPostureTruncated, "stream": "coverage",
	}
	return envelope
}

// TestPostureCutNamingAnotherServiceIsAPlainLoaderFailure pins that only an
// Inspector2 cut is a cut posture read. A posture-truncated warning naming
// GuardDuty or Security Hub is an ordinary loader failure of its service: it
// covers that service and decides the posture set exactly as the plain failure
// does. Beside Inspector2 findings, that leaves the postures alone; with
// nothing for Inspector2 in the generation, they retract as absent.
func TestPostureCutNamingAnotherServiceIsAPlainLoaderFailure(t *testing.T) {
	for _, service := range []string{"guardduty", "securityhub"} {
		for _, tc := range []struct {
			name       string
			beside     []facts.Envelope
			wantWrites int
		}{
			{"alone", nil, 1},
			{"beside inspector2 findings", []facts.Envelope{warningFindingEnvelope("i-1", "inspector2")}, 0},
		} {
			t.Run(service+" "+tc.name, func(t *testing.T) {
				reduce := func(warning facts.Envelope) (findingOutcome, warningRun) {
					return runFindingOutcome(t, warningScopeID, append(slices.Clone(tc.beside), warning))
				}
				cut, cutRun := reduce(postureCutWarningFor("w-cut", service))
				plain, plainRun := reduce(warningEnvelope("w-cut", service, "loader_failed", "network_timeout"))
				if !reflect.DeepEqual(cut, plain) {
					t.Fatalf("finding outcome = %+v, want the plain %s loader failure's %+v", cut, service, plain)
				}
				if len(cutRun.postures.writes) != tc.wantWrites || len(cutRun.writer.postureRetracts) != tc.wantWrites {
					t.Fatalf("posture writes = %+v, retracts = %v; want %d of each",
						cutRun.postures.writes, cutRun.writer.postureRetracts, tc.wantWrites)
				}
				if !reflect.DeepEqual(cutRun.postures.writes, plainRun.postures.writes) {
					t.Fatalf("posture writes = %+v, want the plain failure's %+v", cutRun.postures.writes, plainRun.postures.writes)
				}
			})
		}
	}
}

// TestPostureCutLegacyInspectorTokenIsAnInspector2Cut is the positive pair: the
// legacy inspector token names the Inspector2 cut the carry reads as
// inspector2, so the pass replaces the posture set.
func TestPostureCutLegacyInspectorTokenIsAnInspector2Cut(t *testing.T) {
	_, run := runFindingOutcome(t, warningScopeID, []facts.Envelope{postureCutWarningFor("w-cut", "inspector")})
	if len(run.postures.writes) != 1 || !run.postures.writes[0].Complete {
		t.Fatalf("posture writes = %+v, want one complete replace", run.postures.writes)
	}
}
