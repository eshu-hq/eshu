// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// resolveProviderKeyring loads the provider-config DEK. An unset DEK is
// non-fatal: it logs auth.provider_config.keyring_unconfigured and returns
// a nil keyring, so every mode starts and secret-backed writes fail closed
// at request time. A malformed DEK (bad base64, short key, unreadable or
// empty-but-set file) fails startup with "configure provider secret
// keyring" in every mode, so secret-backed writes never silently degrade
// to unencrypted operation. The keyring never leaves this package.
func resolveProviderKeyring(
	getenv func(string) string,
	logger *slog.Logger,
) (*secretcrypto.Keyring, error) {
	keyring, err := secretcrypto.KeyringFromEnv(getenv)
	if err != nil {
		if isKeyNotConfigured(err) {
			logger.Info(
				"provider secret encryption key not configured; provider-config secret writes, TOTP login verification, and DB-backed OIDC/GitHub/SAML provider login fail closed",
				telemetry.EventAttr("auth.provider_config.keyring_unconfigured"),
			)
			return nil, nil
		}
		return nil, fmt.Errorf("configure provider secret keyring: %w", err)
	}
	return keyring, nil
}

// isKeyNotConfigured reports the empty-DEK sentinel from KeyringFromEnv.
// Only errors.Is counts: a message that merely contains "not configured"
// without carrying the sentinel is a different error.
func isKeyNotConfigured(err error) bool {
	return errors.Is(err, secretcrypto.ErrKeyNotConfigured)
}
