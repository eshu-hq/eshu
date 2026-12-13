// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// decodedPayload round-trips raw through encoding/json into map[string]any,
// the shape a JSONB payload has after the fact store loads it: numbers become
// float64, or json.Number under UseNumber.
func decodedPayload(t *testing.T, raw string, useNumber bool) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(raw))
	if useNumber {
		decoder.UseNumber()
	}
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return payload
}

// TestBuildSecurityAlertGraphMinimalTombstoneMatchesLiveNumberID proves a
// minimal tombstone (one that no longer decodes, keyed only by
// provider_alert_number) deletes the node id the live path wrote. The live
// path formats the typed int64 in base 10; the tombstone fallback must not
// format the decoded JSON number as 1e+06.
func TestBuildSecurityAlertGraphMinimalTombstoneMatchesLiveNumberID(t *testing.T) {
	for _, tc := range []struct {
		name       string
		number     string
		tombNumber string
		useNumber  bool
	}{
		{"float64 million", "1000000", "1000000", false},
		{"json.Number million", "1000000", "1000000", true},
		{"float64 large", "123456789012", "123456789012", false},
		{"float64 small", "42", "42", false},
		{"decimal string tombstone", "1000000", `"1000000"`, false},
		{"decimal string tombstone padded", "1000000", `" 1000000 "`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"provider":"github","repository_id":"repository:r1","provider_alert_number":` + tc.number + `,"secret_type":"example_token"}`
			live := ownFact(facts.SecurityAlertSecretScanningAlertFactKind, "secret-live", 1, decodedPayload(t, raw, tc.useNumber))
			liveWrite, _ := BuildSecurityAlertGraph(SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{live}})
			if len(liveWrite.Nodes) != 1 {
				t.Fatalf("live nodes = %#v", liveWrite.Nodes)
			}

			tombRaw := `{"repository_id":"repository:r1","provider":"github","provider_alert_number":` + tc.tombNumber + `,"undeclared":true}`
			tomb := ownFact(facts.SecurityAlertSecretScanningAlertFactKind, "secret-tomb", 2, decodedPayload(t, tombRaw, tc.useNumber))
			tomb.SchemaVersion = "1.0.0"
			tomb.IsTombstone = true
			tomb.StableFactKey = "stable-key-must-not-be-used"
			tombWrite, _ := BuildSecurityAlertGraph(SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{tomb}})
			if len(tombWrite.Deletions) != 1 {
				t.Fatalf("tombstone deletions = %#v", tombWrite.Deletions)
			}
			if got, want := tombWrite.Deletions[0].ID, liveWrite.Nodes[0].ID; got != want {
				t.Fatalf("tombstone deletes %q, live node is %q", got, want)
			}
		})
	}
}

func TestBuildSecurityAlertGraphRequiresEveryIdentityField(t *testing.T) {
	base := map[string]any{"provider": "github", "repository_id": "repository:r1", "provider_alert_number": 4, "secret_type": "example_token"}
	for _, blank := range []string{"", "repository_id", "provider", "provider_alert_number"} {
		payload := map[string]any{}
		for k, v := range base {
			payload[k] = v
		}
		if blank == "provider_alert_number" {
			delete(payload, blank)
		} else if blank != "" {
			payload[blank] = "  "
		}
		env := ownFact(facts.SecurityAlertSecretScanningAlertFactKind, "secret-1", 1, payload)
		if blank == "provider_alert_number" {
			env.StableFactKey = ""
		}
		write, stats := BuildSecurityAlertGraph(SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{env}})
		if blank == "" {
			if len(write.Nodes) != 1 || stats.UndecodableSkipped != 0 {
				t.Fatalf("complete identity must project: nodes %#v stats %#v", write.Nodes, stats)
			}
			continue
		}
		if len(write.Nodes) != 0 || stats.UndecodableSkipped != 1 {
			t.Fatalf("blank %s must skip the alert: nodes %#v stats %#v", blank, write.Nodes, stats)
		}
	}
}

func TestBuildSecurityAlertGraphBareGHSAPrefixIsNotAnAdvisory(t *testing.T) {
	env := ownFact(facts.SecurityAlertRepositoryAlertFactKind, "dep-1", 1, map[string]any{
		"provider": "github", "repository_id": "repository:r1", "provider_alert_id": "1",
		"ghsa_id": "GHSA-", "ghsa_ids": []any{" ghsa- ", "GHSA-x"},
	})
	write, _ := BuildSecurityAlertGraph(SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{env}})
	want := []Edge{
		{Type: RelFlagsRepository, TargetLabel: AnchorRepository, TargetKey: "repository:r1"},
		{Type: RelReferencesAdvisory, TargetLabel: AnchorAdvisoryGroup, TargetKey: "GHSA-x"},
	}
	if len(write.Nodes) != 1 || !reflect.DeepEqual(write.Nodes[0].Edges, want) {
		t.Fatalf("edges = %#v", write.Nodes)
	}
	if got := write.Nodes[0].Properties["ghsa_ids"]; !reflect.DeepEqual(got, []string{"GHSA-x"}) {
		t.Fatalf("ghsa_ids = %#v", got)
	}

	bare := ownFact(facts.SecurityAlertRepositoryAlertFactKind, "dep-2", 1, map[string]any{
		"provider": "github", "repository_id": "repository:r1", "provider_alert_id": "2", "ghsa_id": "GHSA-",
	})
	write, _ = BuildSecurityAlertGraph(SecurityAlertInput{ScopeID: testScope, GenerationID: testGen, Envelopes: []facts.Envelope{bare}})
	if len(write.Nodes[0].Edges) != 1 || write.Nodes[0].Properties["ghsa_ids"] != nil {
		t.Fatalf("a bare GHSA- prefix must yield no REFERENCES_ADVISORY edge and no ghsa_ids: %#v", write.Nodes[0])
	}
}

func TestPayloadAlertNumberFormatsExactIntegersOnly(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{"float64 million", float64(1000000), "1000000"},
		{"float64 negative", float64(-3), "-3"},
		{"float64 just below 2^63", float64(1 << 62), "4611686018427387904"},
		{"float64 fraction", 1.5, ""},
		{"float64 2^63 overflows", float64(1 << 63), ""},
		{"float64 below MinInt64", -float64(1<<63) * 2, ""},
		{"float64 MinInt64", -float64(1 << 63), "-9223372036854775808"},
		{"json.Number", json.Number("1000000"), "1000000"},
		{"json.Number fraction", json.Number("1.5"), ""},
		{"string", " 1000000 ", "1000000"},
		{"string garbage", "1e6", ""},
		{"int", 7, "7"},
		{"int64", int64(8), "8"},
		{"bool", true, ""},
		{"absent", nil, ""},
	} {
		payload := map[string]any{}
		if tc.value != nil {
			payload["provider_alert_number"] = tc.value
		}
		if got := payloadAlertNumber(payload); got != tc.want {
			t.Fatalf("%s: payloadAlertNumber(%#v) = %q, want %q", tc.name, tc.value, got, tc.want)
		}
	}
}
