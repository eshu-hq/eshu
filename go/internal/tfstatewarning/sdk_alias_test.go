// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatewarning

import (
	"testing"

	sdktfstatewarning "github.com/eshu-hq/eshu-sdk/runtimecontract/tfstatewarning"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var _ *Classification = (*sdktfstatewarning.Classification)(nil)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/tfstatewarning",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/tfstatewarning",
		Pins: map[string]sdklockstep.Pin{
			"ActionabilityAcceptedGuardrail":         {Local: ActionabilityAcceptedGuardrail, SDK: sdktfstatewarning.ActionabilityAcceptedGuardrail, Want: "accepted_guardrail"},
			"ActionabilityAcceptedNormalization":     {Local: ActionabilityAcceptedNormalization, SDK: sdktfstatewarning.ActionabilityAcceptedNormalization, Want: "accepted_normalization"},
			"ActionabilityBlockingEvidence":          {Local: ActionabilityBlockingEvidence, SDK: sdktfstatewarning.ActionabilityBlockingEvidence, Want: "blocking_evidence"},
			"ActionabilityProviderSchemaSupport":     {Local: ActionabilityProviderSchemaSupport, SDK: sdktfstatewarning.ActionabilityProviderSchemaSupport, Want: "provider_schema_support"},
			"ActionabilitySourceNormalizationReview": {Local: ActionabilitySourceNormalizationReview, SDK: sdktfstatewarning.ActionabilitySourceNormalizationReview, Want: "source_normalization_review"},
			"ReasonProviderNotInSchemaBundle":        {Local: ReasonProviderNotInSchemaBundle, SDK: sdktfstatewarning.ReasonProviderNotInSchemaBundle, Want: "provider_not_in_schema_bundle"},
			"ReasonResourceTypeNotInSchemaBundle":    {Local: ReasonResourceTypeNotInSchemaBundle, SDK: sdktfstatewarning.ReasonResourceTypeNotInSchemaBundle, Want: "resource_type_not_in_schema_bundle"},
			"SeverityBlocking":                       {Local: SeverityBlocking, SDK: sdktfstatewarning.SeverityBlocking, Want: "blocking"},
			"SeverityInfo":                           {Local: SeverityInfo, SDK: sdktfstatewarning.SeverityInfo, Want: "info"},
			"SeverityWarning":                        {Local: SeverityWarning, SDK: sdktfstatewarning.SeverityWarning, Want: "warning"},
			"WarningKindProviderSchemaNotCovered":    {Local: WarningKindProviderSchemaNotCovered, SDK: sdktfstatewarning.WarningKindProviderSchemaNotCovered, Want: "provider_schema_not_covered"},
		},
	})

	got, ok := Classify("provider_schema_not_covered", "provider_not_in_schema_bundle")
	want, wantOK := sdktfstatewarning.Classify("provider_schema_not_covered", "provider_not_in_schema_bundle")
	if !ok || ok != wantOK || got != want || got.Severity != "warning" || got.Actionability != "provider_schema_support" {
		t.Fatalf("Classify() = (%+v, %v), want (warning/provider_schema_support, true; sdk=%+v, %v)", got, ok, want, wantOK)
	}
}
