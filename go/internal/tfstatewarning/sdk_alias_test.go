// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatewarning

import (
	"testing"

	sdktfstatewarning "github.com/eshu-hq/eshu-sdk/runtimecontract/tfstatewarning"
)

var _ *Classification = (*sdktfstatewarning.Classification)(nil)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic wire literals from base commit 93fdea6fba alongside SDK
	// alias-identity checks.
	literals := []struct {
		name string
		got  string
		sdk  string
		want string
	}{
		{"SeverityInfo", SeverityInfo, sdktfstatewarning.SeverityInfo, "info"},
		{"SeverityWarning", SeverityWarning, sdktfstatewarning.SeverityWarning, "warning"},
		{"SeverityBlocking", SeverityBlocking, sdktfstatewarning.SeverityBlocking, "blocking"},
		{"ActionabilityProviderSchemaSupport", ActionabilityProviderSchemaSupport, sdktfstatewarning.ActionabilityProviderSchemaSupport, "provider_schema_support"},
		{"ActionabilityBlockingEvidence", ActionabilityBlockingEvidence, sdktfstatewarning.ActionabilityBlockingEvidence, "blocking_evidence"},
		{"WarningKindProviderSchemaNotCovered", WarningKindProviderSchemaNotCovered, sdktfstatewarning.WarningKindProviderSchemaNotCovered, "provider_schema_not_covered"},
		{"ReasonProviderNotInSchemaBundle", ReasonProviderNotInSchemaBundle, sdktfstatewarning.ReasonProviderNotInSchemaBundle, "provider_not_in_schema_bundle"},
		{"ReasonResourceTypeNotInSchemaBundle", ReasonResourceTypeNotInSchemaBundle, sdktfstatewarning.ReasonResourceTypeNotInSchemaBundle, "resource_type_not_in_schema_bundle"},
	}
	for _, tc := range literals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	got, ok := Classify("provider_schema_not_covered", "provider_not_in_schema_bundle")
	want, wantOK := sdktfstatewarning.Classify("provider_schema_not_covered", "provider_not_in_schema_bundle")
	if !ok || ok != wantOK || got != want || got.Severity != "warning" || got.Actionability != "provider_schema_support" {
		t.Fatalf("Classify() = (%+v, %v), want (warning/provider_schema_support, true; sdk=%+v, %v)", got, ok, want, wantOK)
	}
}
