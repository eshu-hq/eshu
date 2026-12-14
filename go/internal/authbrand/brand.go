// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package authbrand

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxDisplayLabelRunes is the longest accepted display label, counted in
// runes. The identity_provider_configs.display_label CHECK constraint
// (migration 499) bounds the same length.
const MaxDisplayLabelRunes = 64

// Provider-kind spellings accepted by this package. The long form is the
// identity_provider_configs.provider_kind value; the short form is the
// protocol class the pre-auth API returns.
const (
	kindOIDC   = "external_oidc"
	kindSAML   = "external_saml"
	kindGitHub = "external_github"
)

// ErrInvalidDisplayLabel is wrapped by every NormalizeDisplayLabel rejection.
// Its text names the rule, never the offending value.
var ErrInvalidDisplayLabel = errors.New("display_label must be 1 to 64 printable characters without angle brackets")

// ErrInvalidBrandPreset is wrapped by every NormalizeBrandPreset rejection.
var ErrInvalidBrandPreset = errors.New("brand_preset must be one of github, okta, oidc, or saml and match the provider_kind")

// canonicalKind maps both spellings of a provider kind to the long form and
// returns "" for a kind that is not login-facing.
func canonicalKind(kind string) string {
	switch kind {
	case kindOIDC, "oidc":
		return kindOIDC
	case kindSAML, "saml":
		return kindSAML
	case kindGitHub, "github":
		return kindGitHub
	default:
		return ""
	}
}

// NormalizeDisplayLabel trims an operator-supplied button label and rejects
// anything unsafe to render on the pre-auth page. An empty (or all-space)
// label is valid and means "no custom label". It rejects labels over
// MaxDisplayLabelRunes runes, invalid UTF-8, '<' and '>', and every Unicode
// control or format character (which covers newlines, tabs, NUL, and
// bidirectional overrides).
func NormalizeDisplayLabel(raw string) (string, error) {
	label := strings.TrimSpace(raw)
	if label == "" {
		return "", nil
	}
	if !utf8.ValidString(label) || utf8.RuneCountInString(label) > MaxDisplayLabelRunes {
		return "", ErrInvalidDisplayLabel
	}
	for _, r := range label {
		if r == '<' || r == '>' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", ErrInvalidDisplayLabel
		}
	}
	return label, nil
}

// presetAllowed reports whether preset may brand a provider of the (long
// form) kind. github brands only a GitHub provider, saml only SAML, oidc only
// OIDC, and okta either an OIDC or a SAML provider.
func presetAllowed(kind, preset string) bool {
	switch preset {
	case "github":
		return kind == kindGitHub
	case "saml":
		return kind == kindSAML
	case "oidc":
		return kind == kindOIDC
	case "okta":
		return kind == kindOIDC || kind == kindSAML
	default:
		return false
	}
}

// NormalizeBrandPreset lower-cases and trims a preset and checks it against
// the provider kind. An empty preset is valid and means "protocol default
// icon".
func NormalizeBrandPreset(kind, raw string) (string, error) {
	preset := strings.ToLower(strings.TrimSpace(raw))
	if preset == "" {
		return "", nil
	}
	if !presetAllowed(canonicalKind(kind), preset) {
		return "", ErrInvalidBrandPreset
	}
	return preset, nil
}

// DisplayLabel returns the login-button label for a provider: the stored
// custom label when it still passes NormalizeDisplayLabel, otherwise the
// generic protocol label ("Single sign-on (OIDC)", "Single sign-on (SAML)",
// or "GitHub"). It returns "" for a kind that is not login-facing.
func DisplayLabel(kind, custom string) string {
	var generic string
	switch canonicalKind(kind) {
	case kindOIDC:
		generic = "Single sign-on (OIDC)"
	case kindSAML:
		generic = "Single sign-on (SAML)"
	case kindGitHub:
		generic = "GitHub"
	default:
		return ""
	}
	if label, err := NormalizeDisplayLabel(custom); err == nil && label != "" {
		return label
	}
	return generic
}

// IconHint returns the icon selector for a provider: the stored brand preset
// when it is valid for the kind, otherwise the protocol class ("oidc",
// "saml", or "github"). It returns "" for a kind that is not login-facing.
func IconHint(kind, preset string) string {
	canonical := canonicalKind(kind)
	if canonical == "" {
		return ""
	}
	if p, err := NormalizeBrandPreset(canonical, preset); err == nil && p != "" {
		return p
	}
	return strings.TrimPrefix(canonical, "external_")
}
