// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// TestValidateCookieSecureModeParsesOperatorInput pins how an external
// binary turns the CookieSecureModeEnv value into AuthWiringDeps.CookieSecure
// the way core-api does: empty and "auto" are auto, "always" is always, and
// anything else is an error.
func TestValidateCookieSecureModeParsesOperatorInput(t *testing.T) {
	if coreserve.CookieSecureModeEnv != "ESHU_AUTH_COOKIE_SECURE" {
		t.Fatalf("CookieSecureModeEnv = %q, want ESHU_AUTH_COOKIE_SECURE", coreserve.CookieSecureModeEnv)
	}
	for input, want := range map[string]coreserve.CookieSecureMode{
		"":         coreserve.CookieSecureAuto,
		"auto":     coreserve.CookieSecureAuto,
		" Always ": coreserve.CookieSecureAlways,
	} {
		got, err := coreserve.ValidateCookieSecureMode(input)
		if err != nil || got != want {
			t.Errorf("ValidateCookieSecureMode(%q) = (%q, %v), want (%q, nil)", input, got, err, want)
		}
	}
	if _, err := coreserve.ValidateCookieSecureMode("sometimes"); err == nil {
		t.Error("ValidateCookieSecureMode(sometimes) err = nil, want an error")
	}
}
