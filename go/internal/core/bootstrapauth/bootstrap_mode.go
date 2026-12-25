// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package bootstrapauth

import "fmt"

// Closed enum of the setup wizard's bootstrap-mode posture.
const (
	// BootstrapModeGenerated seeds a generated first-admin credential.
	BootstrapModeGenerated = "generated"
	// BootstrapModeSSOOnly skips the local admin seed; SSO provisions admins.
	BootstrapModeSSOOnly = "sso-only"
	// BootstrapModeDisabled skips the bootstrap flow entirely.
	BootstrapModeDisabled = "disabled"

	// BootstrapModeEnv is the operator variable LoadBootstrapMode reads.
	BootstrapModeEnv = "ESHU_AUTH_BOOTSTRAP_MODE"
)

// LoadBootstrapMode reads ESHU_AUTH_BOOTSTRAP_MODE, defaulting to
// BootstrapModeGenerated and failing closed on any value outside the closed
// enum. A nil getenv reads as empty.
func LoadBootstrapMode(getenv func(string) string) (string, error) {
	raw := EnvOrEmpty(getenv, BootstrapModeEnv)
	if raw == "" {
		return BootstrapModeGenerated, nil
	}
	switch raw {
	case BootstrapModeGenerated, BootstrapModeSSOOnly, BootstrapModeDisabled:
		return raw, nil
	default:
		return "", fmt.Errorf(
			"%s=%q is not one of generated, sso-only, disabled", BootstrapModeEnv, raw)
	}
}
