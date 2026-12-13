// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package authbrand

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeDisplayLabel(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty clears", in: "", want: ""},
		{name: "whitespace only clears", in: "  \t ", want: ""},
		{name: "trimmed", in: "  Acme Okta ", want: "Acme Okta"},
		{name: "unicode letters kept", in: "Müller SSO", want: "Müller SSO"},
		{name: "exactly max runes", in: strings.Repeat("a", MaxDisplayLabelRunes), want: strings.Repeat("a", MaxDisplayLabelRunes)},
		{name: "over max runes", in: strings.Repeat("a", MaxDisplayLabelRunes+1), wantErr: true},
		{name: "multibyte counts runes not bytes", in: strings.Repeat("é", MaxDisplayLabelRunes), want: strings.Repeat("é", MaxDisplayLabelRunes)},
		{name: "html tag", in: "<b>Okta</b>", wantErr: true},
		{name: "lone angle", in: "Okta >", wantErr: true},
		{name: "newline", in: "Okta\nSSO", wantErr: true},
		{name: "tab inside", in: "Okta\tSSO", wantErr: true},
		{name: "nul", in: "Okta\x00", wantErr: true},
		{name: "bidi override", in: "Okta\u202eSSO", wantErr: true},
		{name: "invalid utf8", in: "Okta\xffSSO", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeDisplayLabel(tc.in)
			if tc.wantErr {
				if err == nil || !errors.Is(err, ErrInvalidDisplayLabel) {
					t.Fatalf("NormalizeDisplayLabel(%q) err = %v, want ErrInvalidDisplayLabel", tc.in, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeDisplayLabel(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("NormalizeDisplayLabel(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNormalizeDisplayLabelErrorNeverEchoesInput(t *testing.T) {
	_, err := NormalizeDisplayLabel("<script>secret-token</script>")
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "secret-token") || strings.Contains(err.Error(), "<script>") {
		t.Fatalf("error echoes operator input: %q", err.Error())
	}
}

func TestNormalizeBrandPreset(t *testing.T) {
	tests := []struct {
		name     string
		kind     string
		preset   string
		want     string
		wantFail bool
	}{
		{name: "none", kind: "external_oidc", preset: "", want: ""},
		{name: "okta on oidc", kind: "external_oidc", preset: "okta", want: "okta"},
		{name: "okta on saml", kind: "external_saml", preset: "okta", want: "okta"},
		{name: "oidc on oidc", kind: "external_oidc", preset: "oidc", want: "oidc"},
		{name: "saml on saml", kind: "external_saml", preset: "saml", want: "saml"},
		{name: "github on github", kind: "external_github", preset: "github", want: "github"},
		{name: "case and space folded", kind: "external_oidc", preset: " Okta ", want: "okta"},
		{name: "github on oidc rejected", kind: "external_oidc", preset: "github", wantFail: true},
		{name: "saml on oidc rejected", kind: "external_oidc", preset: "saml", wantFail: true},
		{name: "oidc on saml rejected", kind: "external_saml", preset: "oidc", wantFail: true},
		{name: "okta on github rejected", kind: "external_github", preset: "okta", wantFail: true},
		{name: "unknown rejected", kind: "external_oidc", preset: "azure", wantFail: true},
		{name: "short kind accepted", kind: "oidc", preset: "okta", want: "okta"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeBrandPreset(tc.kind, tc.preset)
			if tc.wantFail {
				if err == nil || !errors.Is(err, ErrInvalidBrandPreset) {
					t.Fatalf("err = %v, want ErrInvalidBrandPreset", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDisplayLabelFallsBackToProtocolDefault(t *testing.T) {
	tests := []struct{ kind, custom, want string }{
		{"external_oidc", "", "Single sign-on (OIDC)"},
		{"oidc", "", "Single sign-on (OIDC)"},
		{"external_saml", "", "Single sign-on (SAML)"},
		{"external_github", "", "GitHub"},
		{"external_oidc", "Acme Okta", "Acme Okta"},
		{"external_github", "Acme Git", "Acme Git"},
		{"local", "", ""},
		{"local", "Acme", ""},
	}
	for _, tc := range tests {
		if got := DisplayLabel(tc.kind, tc.custom); got != tc.want {
			t.Errorf("DisplayLabel(%q,%q) = %q, want %q", tc.kind, tc.custom, got, tc.want)
		}
	}
}

func TestIconHintPrefersPresetThenProtocol(t *testing.T) {
	tests := []struct{ kind, preset, want string }{
		{"external_oidc", "", "oidc"},
		{"external_saml", "", "saml"},
		{"external_github", "", "github"},
		{"external_oidc", "okta", "okta"},
		{"external_saml", "okta", "okta"},
		{"external_github", "github", "github"},
		// A stored preset that no longer fits the kind (e.g. hand-edited
		// row) must not leak through the pre-auth surface.
		{"external_oidc", "github", "oidc"},
		{"external_oidc", "bogus", "oidc"},
		{"local", "okta", ""},
	}
	for _, tc := range tests {
		if got := IconHint(tc.kind, tc.preset); got != tc.want {
			t.Errorf("IconHint(%q,%q) = %q, want %q", tc.kind, tc.preset, got, tc.want)
		}
	}
}

func TestDisplayLabelRevalidatesStoredLabel(t *testing.T) {
	// A stored label that fails today's rules (hand-edited row, older rule
	// set) must fall back to the generic label rather than reach the
	// pre-auth login page.
	if got := DisplayLabel("external_oidc", "<img src=x>"); got != "Single sign-on (OIDC)" {
		t.Fatalf("unsafe stored label leaked: %q", got)
	}
}
