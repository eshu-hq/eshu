// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

const otherAccountID = "999999999999"

// without drops a required payload field, so the fact fails its strict decode.
func without(env facts.Envelope, field string) facts.Envelope {
	delete(env.Payload, field)
	return env
}

func forAccount(env facts.Envelope, accountID any) facts.Envelope {
	env.Payload["account_id"] = accountID
	return env
}

func malformedPosture() facts.Envelope {
	return without(postureFactEnvelope("p-bad", "i-bad", false), "resource_id")
}

func undecodableServiceWarning(service string) facts.Envelope {
	return without(warningEnvelope("w-bad", service, "loader_failed", "access_denied"), "warning_kind")
}

func malformedServiceFinding(service string) facts.Envelope {
	return without(warningFindingEnvelope("i-bad", service), "dedup_key")
}

// TestQuarantinedInspector2EvidenceKeepsPostures proves malformed input cannot
// wipe posture truth: an inspector2 fact of this scope's account that the pass
// quarantined means inspector2 is not absent (eshu-hq/eshu#12531). A fact that
// names another account is not evidence for this scope.
func TestQuarantinedInspector2EvidenceKeepsPostures(t *testing.T) {
	records := capturePostureRetractionRecords(t)
	guardDuty := warningFindingEnvelope("gd-1", "guardduty")

	for _, tc := range []struct {
		name      string
		envelopes []facts.Envelope
		wantKept  bool
	}{
		{"malformed posture beside guardduty", []facts.Envelope{guardDuty, malformedPosture()}, true},
		{"malformed posture alone", []facts.Envelope{malformedPosture()}, true},
		{"malformed posture without account", []facts.Envelope{guardDuty, without(malformedPosture(), "account_id")}, true},
		{"undecodable inspector2 warning", []facts.Envelope{guardDuty, undecodableServiceWarning("inspector2")}, true},
		{"undecodable legacy inspector warning", []facts.Envelope{guardDuty, undecodableServiceWarning("inspector")}, true},
		{"malformed inspector2 finding", []facts.Envelope{guardDuty, malformedServiceFinding("inspector2")}, true},
		{"malformed legacy inspector finding", []facts.Envelope{guardDuty, malformedServiceFinding("inspector")}, true},
		{"other account malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), otherAccountID)}, false},
		{"other account float64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), float64(999999999999))}, false},
		{"other account int64 undecodable warning", []facts.Envelope{guardDuty, forAccount(undecodableServiceWarning("inspector2"), int64(999999999999))}, false},
		{"other account json number malformed finding", []facts.Envelope{guardDuty, forAccount(malformedServiceFinding("inspector2"), json.Number(otherAccountID))}, false},
		{"same account float64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), float64(123456789012))}, true},
		{"non-integral float64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), float64(999.5))}, true},
		{"object account malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), map[string]any{"id": otherAccountID})}, true},
		{"other account valid posture", []facts.Envelope{guardDuty, forAccount(postureFactEnvelope("p-x", "i-x", false), otherAccountID)}, false},
		{"other account undecodable warning", []facts.Envelope{guardDuty, forAccount(undecodableServiceWarning("inspector2"), otherAccountID)}, false},
		{"other account malformed finding", []facts.Envelope{guardDuty, forAccount(malformedServiceFinding("inspector2"), otherAccountID)}, false},
		{"undecodable guardduty warning", []facts.Envelope{guardDuty, undecodableServiceWarning("guardduty")}, false},
		{"malformed guardduty finding", []facts.Envelope{guardDuty, malformedServiceFinding("guardduty")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := seedPosture(t, warningScopeID)
			records()

			reducePostureGeneration(t, state, warningScopeID, "gen-2", []string{"guardduty"}, tc.envelopes...)

			wantPostures, wantWrites := 0, 1
			if tc.wantKept {
				wantPostures, wantWrites = 1, 0
			}
			if len(state.graph.nodes) != wantPostures || len(state.store.rows) != wantPostures || state.store.writes != wantWrites {
				t.Fatalf("graph = %v, rows = %v, writes = %d; want %d postures and %d writes",
					state.graph.nodes, state.store.rows, state.store.writes, wantPostures, wantWrites)
			}
			if logged := records(); len(logged) != wantWrites {
				t.Fatalf("posture retraction records = %v, want %d", logged, wantWrites)
			}
		})
	}
}
