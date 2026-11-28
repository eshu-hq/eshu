// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// resolveProviderKeyring loads the provider-config DEK. A missing DEK is not
// fatal: secret-backed writes fail closed without it. Any other keyring
// error fails startup: a misconfigured DEK must never silently degrade to
// unencrypted operation. The keyring never leaves this package.
func resolveProviderKeyring(
	getenv func(string) string,
	logger *slog.Logger,
) (*secretcrypto.Keyring, error) {
	keyring, err := secretcrypto.KeyringFromEnv(getenv)
	if err != nil {
		if isKeyNotConfigured(err) {
			logger.Info(
				"provider secret encryption key not configured; provider-config secret writes fail closed",
				telemetry.EventAttr("auth.provider_config.keyring_unconfigured"),
			)
			return nil, nil
		}
		return nil, fmt.Errorf("configure provider secret keyring: %w", err)
	}
	return keyring, nil
}

// isKeyNotConfigured reports the empty-DEK sentinel from KeyringFromEnv.
// TODO(eshu#11713): matches main's string check, which never matches secretcrypto.ErrKeyNotConfigured
func isKeyNotConfigured(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not configured")
}
