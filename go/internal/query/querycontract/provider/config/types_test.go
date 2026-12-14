// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import "testing"

func TestBrandingContractFieldsPreserveTriStateSemantics(t *testing.T) {
	t.Parallel()

	detail := Detail{
		ProviderConfigID: "cfg_okta",
		ProviderKind:     "external_oidc",
		DisplayLabel:     "Sign in with Okta",
		BrandPreset:      "okta",
	}
	if detail.DisplayLabel != "Sign in with Okta" || detail.BrandPreset != "okta" {
		t.Fatalf("Detail branding = (%q, %q), want (Sign in with Okta, okta)", detail.DisplayLabel, detail.BrandPreset)
	}

	createReq := CreateRequest{DisplayLabel: "Sign in with GitHub", BrandPreset: "github"}
	if createReq.DisplayLabel != "Sign in with GitHub" || createReq.BrandPreset != "github" {
		t.Fatalf("CreateRequest branding = (%q, %q), want (Sign in with GitHub, github)", createReq.DisplayLabel, createReq.BrandPreset)
	}

	keepReq := UpdateRequest{}
	if keepReq.DisplayLabel != nil || keepReq.BrandPreset != nil {
		t.Fatalf("zero UpdateRequest must keep existing branding via nil pointers")
	}

	empty := ""
	clearReq := UpdateRequest{DisplayLabel: &empty, BrandPreset: &empty}
	if clearReq.DisplayLabel == nil || *clearReq.DisplayLabel != "" || clearReq.BrandPreset == nil || *clearReq.BrandPreset != "" {
		t.Fatalf("clear UpdateRequest must carry non-nil pointers to empty strings")
	}
}
