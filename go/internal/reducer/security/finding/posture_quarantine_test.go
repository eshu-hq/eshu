// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"encoding/json"
	"math"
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
		{"non-numeric string malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), "not-an-account")}, true},
		{"overflow 13-digit string malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), "1000000000000")}, true},
		{"all-zero string malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), "000000000000")}, true},
		{"other account float64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), float64(999999999999))}, false},
		{"other account int64 undecodable warning", []facts.Envelope{guardDuty, forAccount(undecodableServiceWarning("inspector2"), int64(999999999999))}, false},
		{"other account json number malformed finding", []facts.Envelope{guardDuty, forAccount(malformedServiceFinding("inspector2"), json.Number(otherAccountID))}, false},
		{"same account float64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), float64(123456789012))}, true},
		{"negative int64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), int64(-999999999999))}, true},
		{"negative float64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), float64(-1))}, true},
		{"negative json number malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), json.Number("-999999999999"))}, true},
		{"zero int64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), int64(0))}, true},
		{"overflow 13-digit int64 malformed posture", []facts.Envelope{guardDuty, forAccount(malformedPosture(), int64(1000000000000))}, true},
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

func TestQuarantinedInspector2LeadingZeroNumericAccountKeepsPostures(t *testing.T) {
	const (
		leadingZeroAcct  = "012345678901"
		leadingZeroScope = "aws:" + leadingZeroAcct + ":us-east-1"
	)
	guardDuty := forAccount(warningFindingEnvelope("gd-1", "guardduty"), leadingZeroAcct)

	for _, tc := range []struct {
		name     string
		account  any
		wantKept bool
	}{
		{"same account float64 11-digit", float64(12345678901), true},
		{"same account int64 11-digit", int64(12345678901), true},
		{"same account json number leading zero", json.Number(leadingZeroAcct), true},
		{"same account json number 11-digit", json.Number("12345678901"), true},
		{"other account leading zero json number", json.Number("099999999999"), false},
		{"other account 11-digit int64", int64(99999999999), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newPostureState()
			reducePostureGeneration(t, state, leadingZeroScope, "gen-1", []string{"inspector2"},
				forAccount(postureFactEnvelope("p-1", "i-prior", false), leadingZeroAcct))
			if len(state.graph.nodes) != 1 || len(state.store.rows) != 1 {
				t.Fatalf("seed left %d graph postures and %d rows, want 1 and 1",
					len(state.graph.nodes), len(state.store.rows))
			}
			state.store.writes = 0

			reducePostureGeneration(t, state, leadingZeroScope, "gen-2", []string{"guardduty"},
				guardDuty, forAccount(malformedPosture(), tc.account))

			wantPostures, wantWrites := 0, 1
			if tc.wantKept {
				wantPostures, wantWrites = 1, 0
			}
			if len(state.graph.nodes) != wantPostures || len(state.store.rows) != wantPostures || state.store.writes != wantWrites {
				t.Fatalf("graph = %v, rows = %v, writes = %d; want %d postures and %d writes",
					state.graph.nodes, state.store.rows, state.store.writes, wantPostures, wantWrites)
			}
		})
	}
}

func TestQuarantineAccountIDNormalization(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  any
		want string
	}{
		{"nil", nil, ""},
		{"blank string", "   ", ""},
		{"valid 12-digit string", " 123456789012 ", "123456789012"},
		{"valid 11-digit string", "12345678901", "012345678901"},
		{"string all zeros", "000000000000", ""},
		{"string > 12 chars", "1234567890123", ""},
		{"string > 12 chars leading zero", "0123456789012", ""},
		{"string non-digit below 0", "1234/6789012", ""},
		{"string non-digit above 9", "1234:6789012", ""},
		{"json.Number valid", json.Number("012345678901"), "012345678901"},
		{"json.Number invalid", json.Number("123.5"), ""},
		{"float64 valid max", float64(999999999999), "999999999999"},
		{"float64 valid min", float64(1), "000000000001"},
		{"float64 zero", float64(0), ""},
		{"float64 negative", float64(-1), ""},
		{"float64 > max", float64(1000000000000), ""},
		{"float64 fractional", float64(123.5), ""},
		{"float64 NaN", math.NaN(), ""},
		{"float64 +Inf", math.Inf(1), ""},
		{"float64 -Inf", math.Inf(-1), ""},
		{"int valid", int(12345678901), "012345678901"},
		{"int zero", int(0), ""},
		{"int negative", int(-5), ""},
		{"int64 valid", int64(999999999999), "999999999999"},
		{"int64 zero", int64(0), ""},
		{"int64 negative", int64(-1), ""},
		{"int64 > max", int64(1000000000000), ""},
		{"uint valid", uint(12345678901), "012345678901"},
		{"uint zero", uint(0), ""},
		{"uint64 valid max", uint64(999999999999), "999999999999"},
		{"uint64 zero", uint64(0), ""},
		{"uint64 > max", uint64(1000000000000), ""},
		{"bool", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := quarantineAccountID(tc.raw); got != tc.want {
				t.Fatalf("quarantineAccountID(%#v) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

// TestQuarantinedInspector2ControlPlaneResourceKeepsPostures proves a
// quarantined aws_inspector2_account aws_resource for this scope's account
// (or with an unreadable account_id) keeps inspector2 from counting as absent
// beside a valid sibling finding, matching #12666.
func TestQuarantinedInspector2ControlPlaneResourceKeepsPostures(t *testing.T) {
	records := capturePostureRetractionRecords(t)
	guardDuty := warningFindingEnvelope("gd-1", "guardduty")

	badInspectorAcct := func(account any) facts.Envelope {
		p := map[string]any{
			"resource_type": "aws_inspector2_account",
			"resource_id":   "123456789012",
		}
		if account != nil {
			p["account_id"] = account
		}
		return malformedAWSResourceEnvelope("res-insp-bad", p)
	}

	for _, tc := range []struct {
		name      string
		envelopes []facts.Envelope
		wantKept  bool
	}{
		{"same account malformed inspector2 resource", []facts.Envelope{guardDuty, badInspectorAcct("123456789012")}, true},
		{"unreadable account malformed inspector2 resource", []facts.Envelope{guardDuty, badInspectorAcct(nil)}, true},
		{"whitespace-padded resource_type malformed inspector2 resource", []facts.Envelope{guardDuty, malformedAWSResourceEnvelope("res-insp-ws", map[string]any{
			"account_id": "123456789012", "resource_type": "  aws_inspector2_account  ", "resource_id": "123456789012",
		})}, true},
		{"other account malformed inspector2 resource", []facts.Envelope{guardDuty, badInspectorAcct(otherAccountID)}, false},
		{"malformed guardduty detector resource", []facts.Envelope{guardDuty, malformedAWSResourceEnvelope("res-gd-bad", map[string]any{
			"account_id": "123456789012", "resource_type": "aws_guardduty_detector", "resource_id": "det-1",
		})}, false},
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

// TestPostureTruncatedWithQuarantinedInspector2PostureEvidenceKeepsPostures
// proves a cut posture read does not wipe postures when the generation's
// Inspector2 posture or control-plane evidence was quarantined undecodable:
// the cut's row set cannot be trusted as complete (eshu-hq/eshu#12524).
func TestPostureTruncatedWithQuarantinedInspector2PostureEvidenceKeepsPostures(t *testing.T) {
	badInspectorAcct := malformedAWSResourceEnvelope("res-insp-bad", map[string]any{
		"account_id": "123456789012", "resource_type": "aws_inspector2_account", "resource_id": "123456789012",
	})
	for _, tc := range []struct {
		name string
		bad  facts.Envelope
	}{
		{"undecodable posture", malformedPosture()},
		{"undecodable inspector2 account resource", badInspectorAcct},
	} {
		for _, scopeID := range []string{warningScopeID, warningScopeID + ":core", warningScopeID + ":inspector2"} {
			t.Run(tc.name+"/"+scopeID, func(t *testing.T) {
				state := seedPosture(t, scopeID)
				reducePostureGeneration(t, state, scopeID, "gen-2", []string{"inspector2"},
					postureCutWarning("w-cut"), tc.bad)
				if len(state.graph.nodes) != 1 || len(state.store.rows) != 1 || state.store.writes != 0 {
					t.Fatalf("graph = %v, rows = %v, writes = %d; want prior posture untouched",
						state.graph.nodes, state.store.rows, state.store.writes)
				}
			})
		}
	}
}
