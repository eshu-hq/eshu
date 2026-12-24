// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantic

import (
	"testing"

	sdksemantic "github.com/eshu-hq/eshu-sdk/runtimecontract/status/semantic"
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

	// Pin historic wire state and reason literals from base commit 93fdea6fba
	// alongside SDK alias-identity checks.
	literals := []struct {
		name string
		got  string
		sdk  string
		want string
	}{
		{"ExtractionUnavailable", ExtractionUnavailable, sdksemantic.ExtractionUnavailable, "unavailable"},
		{"ExtractionAvailable", ExtractionAvailable, sdksemantic.ExtractionAvailable, "available"},
		{"ExtractionAvailableButDisabledForScope", ExtractionAvailableButDisabledForScope, sdksemantic.ExtractionAvailableButDisabledForScope, "available_but_disabled_for_scope"},
		{"ExtractionDisabledByPolicy", ExtractionDisabledByPolicy, sdksemantic.ExtractionDisabledByPolicy, "disabled_by_policy"},
		{"ExtractionProviderUnhealthy", ExtractionProviderUnhealthy, sdksemantic.ExtractionProviderUnhealthy, "provider_unhealthy"},
		{"ExtractionReasonProviderNotConfigured", ExtractionReasonProviderNotConfigured, sdksemantic.ExtractionReasonProviderNotConfigured, "provider_not_configured"},
		{"ExtractionReasonPolicyDisabled", ExtractionReasonPolicyDisabled, sdksemantic.ExtractionReasonPolicyDisabled, "policy_disabled"},
	}
	for _, tc := range literals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	got := DefaultExtractionStatus()
	want := sdksemantic.DefaultExtractionStatus()
	if got.State != want.State || got.State != "unavailable" || RenderExtractionLine(got) != sdksemantic.RenderExtractionLine(want) {
		t.Fatalf("DefaultExtractionStatus() = %+v, want State=%q (%+v)", got, "unavailable", want)
	}
}
