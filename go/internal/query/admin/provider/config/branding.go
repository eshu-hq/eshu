// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"github.com/eshu-hq/eshu/go/internal/authbrand"
)

// buildProviderConfigWrite validates an admin write request: the
// kind-specific configuration and secret (buildKindProviderConfigWrite) plus
// the kind-independent login-button branding (#12774). It returns a plain
// error for every validation failure — the caller maps any error from this
// function to 400. Branding errors name the rule and never echo the rejected
// value, because the 400 body carries err.Error().
func buildProviderConfigWrite(body providerConfigWriteRequest) (builtProviderConfigWrite, error) {
	built, err := buildKindProviderConfigWrite(body)
	if err != nil {
		return builtProviderConfigWrite{}, err
	}
	if body.DisplayLabel != nil {
		label, err := authbrand.NormalizeDisplayLabel(*body.DisplayLabel)
		if err != nil {
			return builtProviderConfigWrite{}, err
		}
		built.displayLabel = &label
	}
	if body.BrandPreset != nil {
		preset, err := authbrand.NormalizeBrandPreset(built.kind, *body.BrandPreset)
		if err != nil {
			return builtProviderConfigWrite{}, err
		}
		built.brandPreset = &preset
	}
	return built, nil
}

// createDisplayLabel returns the label to store on create: "" (NULL) when the
// request omitted it.
func (b builtProviderConfigWrite) createDisplayLabel() string {
	if b.displayLabel == nil {
		return ""
	}
	return *b.displayLabel
}

// createBrandPreset returns the preset to store on create: "" (NULL) when the
// request omitted it.
func (b builtProviderConfigWrite) createBrandPreset() string {
	if b.brandPreset == nil {
		return ""
	}
	return *b.brandPreset
}
