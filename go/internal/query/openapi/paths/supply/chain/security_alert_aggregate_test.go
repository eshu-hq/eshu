// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// TestSecurityAlertCoverageSchemaDocumentsUnknownMembership pins the
// published coverage contract for the host-claim satellite shape: the
// coverage.reasons enum carries host_scope_membership_unknown and the
// description tells the reader that adding a claim target is not the
// remedy. supply/chain's TestSecurityAlertCoverageOpenAPIEnum compares the
// assembled spec to the handler's closed reason set; this pins the fragment
// that feeds it.
func TestSecurityAlertCoverageSchemaDocumentsUnknownMembership(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(securityAlertCoverageSchema)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("decode securityAlertCoverageSchema: %v", err)
	}
	coverage, ok := doc["coverage"].(map[string]any)
	if !ok {
		t.Fatal("securityAlertCoverageSchema has no coverage object")
	}
	properties, ok := coverage["properties"].(map[string]any)
	if !ok {
		t.Fatal("coverage object has no properties")
	}
	reasons, ok := properties["reasons"].(map[string]any)
	if !ok {
		t.Fatal("coverage properties have no reasons")
	}
	items, ok := reasons["items"].(map[string]any)
	if !ok {
		t.Fatal("coverage reasons have no items schema")
	}
	raw, ok := items["enum"].([]any)
	if !ok {
		t.Fatal("coverage reasons items have no enum")
	}
	var got []string
	for _, value := range raw {
		text, ok := value.(string)
		if !ok {
			t.Fatalf("coverage reasons enum entry = %#v, want string", value)
		}
		got = append(got, text)
	}
	if !slices.Contains(got, "host_scope_membership_unknown") {
		t.Fatalf("coverage reasons enum = %v, want it to contain host_scope_membership_unknown", got)
	}
	description, ok := coverage["description"].(string)
	if !ok {
		t.Fatal("coverage object has no description")
	}
	if !strings.Contains(description, "host_scope_membership_unknown") ||
		!strings.Contains(description, "adding a claim target is not the remedy") {
		t.Fatal("coverage description does not document the host_scope_membership_unknown remedy")
	}
}
