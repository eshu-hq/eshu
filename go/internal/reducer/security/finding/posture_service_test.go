// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"reflect"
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

// TestPostureCutNamingAnotherServiceLeavesPosturesAlone pins that only an
// Inspector2 cut replaces the posture set. The carry reads posture rows for the
// cut's own service, so a posture-truncated warning naming GuardDuty or
// Security Hub carries no Inspector2 row; replacing the set on it would prune
// every Inspector2 posture. That warning is an ordinary loader failure of its
// service instead.
func TestPostureCutNamingAnotherServiceLeavesPosturesAlone(t *testing.T) {
	for _, service := range []string{"guardduty", "securityhub"} {
		t.Run(service, func(t *testing.T) {
			cut, cutRun := runFindingOutcome(t, warningScopeID, []facts.Envelope{postureCutWarningFor("w-cut", service)})
			if len(cutRun.postures.writes) != 0 || len(cutRun.writer.postureRetracts) != 0 {
				t.Fatalf("posture writes = %+v, retracts = %v; want the posture set left alone",
					cutRun.postures.writes, cutRun.writer.postureRetracts)
			}
			plain, _ := runFindingOutcome(t, warningScopeID, []facts.Envelope{
				warningEnvelope("w-cut", service, "loader_failed", "network_timeout"),
			})
			if !reflect.DeepEqual(cut, plain) {
				t.Fatalf("finding outcome = %+v, want the plain %s loader failure's %+v", cut, service, plain)
			}
		})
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
