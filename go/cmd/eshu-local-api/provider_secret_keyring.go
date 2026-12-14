// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// providerSecretKeyringFromEnv builds the provider-config secret keyring
// (#4966, epic #4962). ErrKeyNotConfigured is non-fatal at boot and yields
// a nil keyring: a deployment that never creates a DB-backed provider
// config with a secret does not need a DEK. Any OTHER error (malformed
// key, wrong length) is fatal — a misconfigured DEK must not silently
// degrade to "no encryption" for a feature that seals secrets. See
// secretcrypto/README.md's "Behavior when unset: FAIL CLOSED" section.
// wireAPI calls this before newOIDCLoginHandler because the OIDC login
// runtime needs the keyring to open DB-backed provider secrets at
// token-exchange time.
func providerSecretKeyringFromEnv(getenv func(string) string, logger *slog.Logger) (*secretcrypto.Keyring, error) {
	keyring, err := secretcrypto.KeyringFromEnv(getenv)
	if err != nil && !errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
		return nil, fmt.Errorf("configure provider secret keyring: %w", err)
	}
	if errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
		if logger != nil {
			logger.Info(
				"provider config secret encryption key not configured; provider-config secret writes will fail closed until ESHU_AUTH_SECRET_ENC_KEY(_FILE) is set",
				telemetry.EventAttr("auth.provider_config.keyring_unconfigured"),
			)
		}
		return nil, nil
	}
	return keyring, nil
}
