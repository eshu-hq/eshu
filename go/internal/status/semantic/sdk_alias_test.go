// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantic

import (
	"testing"

	sdksemantic "github.com/eshu-hq/eshu-sdk/runtimecontract/status/semantic"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var (
	_ *ExtractionAuditSnapshot = (*sdksemantic.ExtractionAuditSnapshot)(nil)
	_ *ExtractionJSON          = (*sdksemantic.ExtractionJSON)(nil)
	_ *ExtractionStatus        = (*sdksemantic.ExtractionStatus)(nil)
	_ *ProviderProfileJSON     = (*sdksemantic.ProviderProfileJSON)(nil)
	_ *ProviderProfileStatus   = (*sdksemantic.ProviderProfileStatus)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/semantic",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/semantic",
		Pins: map[string]sdklockstep.Pin{
			"ExtractionAvailable":                    {Local: ExtractionAvailable, SDK: sdksemantic.ExtractionAvailable, Want: "available"},
			"ExtractionAvailableButDisabledForScope": {Local: ExtractionAvailableButDisabledForScope, SDK: sdksemantic.ExtractionAvailableButDisabledForScope, Want: "available_but_disabled_for_scope"},
			"ExtractionDisabledByPolicy":             {Local: ExtractionDisabledByPolicy, SDK: sdksemantic.ExtractionDisabledByPolicy, Want: "disabled_by_policy"},
			"ExtractionProviderUnhealthy":            {Local: ExtractionProviderUnhealthy, SDK: sdksemantic.ExtractionProviderUnhealthy, Want: "provider_unhealthy"},
			"ExtractionReasonInvalidState":           {Local: ExtractionReasonInvalidState, SDK: sdksemantic.ExtractionReasonInvalidState, Want: "invalid_semantic_extraction_state"},
			"ExtractionReasonPolicyDisabled":         {Local: ExtractionReasonPolicyDisabled, SDK: sdksemantic.ExtractionReasonPolicyDisabled, Want: "policy_disabled"},
			"ExtractionReasonProviderConfigured":     {Local: ExtractionReasonProviderConfigured, SDK: sdksemantic.ExtractionReasonProviderConfigured, Want: "provider_configured"},
			"ExtractionReasonProviderNotConfigured":  {Local: ExtractionReasonProviderNotConfigured, SDK: sdksemantic.ExtractionReasonProviderNotConfigured, Want: "provider_not_configured"},
			"ExtractionReasonProviderUnhealthy":      {Local: ExtractionReasonProviderUnhealthy, SDK: sdksemantic.ExtractionReasonProviderUnhealthy, Want: "provider_unhealthy"},
			"ExtractionReasonScopeDisabled":          {Local: ExtractionReasonScopeDisabled, SDK: sdksemantic.ExtractionReasonScopeDisabled, Want: "scope_disabled"},
			"ExtractionUnavailable":                  {Local: ExtractionUnavailable, SDK: sdksemantic.ExtractionUnavailable, Want: "unavailable"},
			"ProviderProfileConfigured":              {Local: ProviderProfileConfigured, SDK: sdksemantic.ProviderProfileConfigured, Want: "configured"},
			"ProviderProfileHealthy":                 {Local: ProviderProfileHealthy, SDK: sdksemantic.ProviderProfileHealthy, Want: "healthy"},
			"ProviderProfileUnconfigured":            {Local: ProviderProfileUnconfigured, SDK: sdksemantic.ProviderProfileUnconfigured, Want: "unconfigured"},
			"ProviderProfileUnhealthy":               {Local: ProviderProfileUnhealthy, SDK: sdksemantic.ProviderProfileUnhealthy, Want: "unhealthy"},
		},
	})

	got := DefaultExtractionStatus()
	want := sdksemantic.DefaultExtractionStatus()
	if got.State != want.State || got.State != "unavailable" || RenderExtractionLine(got) != sdksemantic.RenderExtractionLine(want) {
		t.Fatalf("DefaultExtractionStatus() = %+v, want State=%q (%+v)", got, "unavailable", want)
	}
}
