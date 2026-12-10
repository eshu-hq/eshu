// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAssetCursorRoundTripAndFilterBinding(t *testing.T) {
	t.Parallel()

	base := AssetMatch{
		AssetKinds:         []string{AssetKindAlertRule, AssetKindRecordingRule},
		Provider:           "grafana",
		State:              "firing",
		Severity:           "critical",
		Namespace:          "prod",
		ServiceName:        "checkout",
		ScopeID:            "scope-1",
		Query:              "latency",
		WorkloadID:         "wl-1",
		RepoID:             "repo-1",
		PagerDutyServiceID: "PSVC1",
		BoundKeys:          []AssetKey{{ScopeID: "scope-1", AssetID: "alert_rule:inst:uid-1"}},
		HasBoundKeys:       true,
	}
	wantKeyset := AssetKeyset{
		AssetKind:        AssetKindAlertRule,
		Provider:         "grafana",
		SourceInstanceID: "graf-prod",
		Title:            "High Latency",
		AssetID:          "alert_rule:graf-prod:rule-1",
		ScopeID:          "scope-1",
	}

	token, err := encodeAssetCursor(base, wantKeyset)
	if err != nil {
		t.Fatalf("encodeAssetCursor() error = %v", err)
	}
	got, err := decodeAssetCursor(token, base)
	if err != nil {
		t.Fatalf("decodeAssetCursor() error = %v", err)
	}
	if *got != wantKeyset {
		t.Fatalf("decoded = %+v, want %+v", *got, wantKeyset)
	}

	// Changing BoundKeys alone (derived from graph) must NOT invalidate cursor.
	sameLogical := base
	sameLogical.AssetKinds = []string{AssetKindRecordingRule, AssetKindAlertRule} // different order
	sameLogical.BoundKeys = nil
	if _, err := decodeAssetCursor(token, sameLogical); err != nil {
		t.Fatalf("decodeAssetCursor() with reordered kinds / different BoundKeys error = %v", err)
	}

	// Changing any caller-visible filter must fail closed with errBadAssetCursor.
	mutations := []struct {
		name   string
		mutate func(*AssetMatch)
	}{
		{"asset_kinds", func(m *AssetMatch) { m.AssetKinds = []string{AssetKindAlertRule} }},
		{"asset_kind", func(m *AssetMatch) { m.AssetKind = AssetKindAlertRule }},
		{"query", func(m *AssetMatch) { m.Query = "errors" }},
		{"provider", func(m *AssetMatch) { m.Provider = "mimir" }},
		{"state", func(m *AssetMatch) { m.State = "pending" }},
		{"severity", func(m *AssetMatch) { m.Severity = "warning" }},
		{"namespace", func(m *AssetMatch) { m.Namespace = "staging" }},
		{"service_name", func(m *AssetMatch) { m.ServiceName = "payments" }},
		{"scope_id", func(m *AssetMatch) { m.ScopeID = "scope-2" }},
		{"workload_id", func(m *AssetMatch) { m.WorkloadID = "wl-2" }},
		{"repo_id", func(m *AssetMatch) { m.RepoID = "repo-2" }},
		{"pagerduty_service_id", func(m *AssetMatch) { m.PagerDutyServiceID = "PSVC2" }},
	}
	for _, tc := range mutations {
		t.Run("mismatch_"+tc.name, func(t *testing.T) {
			other := base
			tc.mutate(&other)
			if _, err := decodeAssetCursor(token, other); !errors.Is(err, errBadAssetCursor) {
				t.Errorf("decodeAssetCursor() err = %v, want errBadAssetCursor", err)
			}
		})
	}
}

func TestAssetCursorRejectsTamperedTokens(t *testing.T) {
	t.Parallel()

	match := AssetMatch{AssetKinds: DashboardAssetKinds}
	digest := assetFilterDigest(match)
	encodeRaw := func(raw string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(raw))
	}

	validMap := map[string]any{
		"v": 1, "f": digest, "k": "dashboard", "p": "grafana",
		"si": "inst-1", "t": "API", "id": "dashboard:inst-1:d1", "sc": "scope-1",
	}
	validJSON, _ := json.Marshal(validMap)

	cases := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"oversize", strings.Repeat("a", assetCursorMaxLength+1)},
		{"bad_base64", "%%%not-base64%%%"},
		{"invalid_json", encodeRaw("{not-json")},
		{"unknown_field", encodeRaw(`{"v":1,"f":"` + digest + `","k":"dashboard","p":"grafana","si":"i","t":"T","id":"a","sc":"s","extra":1}`)},
		{"trailing_json", encodeRaw(string(validJSON) + `{}`)},
		{"wrong_version", encodeRaw(`{"v":2,"f":"` + digest + `","k":"dashboard","p":"grafana","si":"i","t":"T","id":"a","sc":"s"}`)},
		{"missing_asset_kind", encodeRaw(`{"v":1,"f":"` + digest + `","k":"","p":"grafana","si":"i","t":"T","id":"a","sc":"s"}`)},
		{"missing_asset_id", encodeRaw(`{"v":1,"f":"` + digest + `","k":"dashboard","p":"grafana","si":"i","t":"T","id":"","sc":"s"}`)},
		{"missing_scope_id", encodeRaw(`{"v":1,"f":"` + digest + `","k":"dashboard","p":"grafana","si":"i","t":"T","id":"a","sc":""}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeAssetCursor(tc.token, match); !errors.Is(err, errBadAssetCursor) {
				t.Errorf("decodeAssetCursor(%s) err = %v, want errBadAssetCursor", tc.name, err)
			}
		})
	}
}
