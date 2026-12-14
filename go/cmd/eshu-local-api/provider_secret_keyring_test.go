// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/base64"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// TestProviderSecretKeyringFromEnv pins the boot keyring contract extracted
// from wireAPI: unset DEK is a nil keyring with no error, a valid DEK
// builds a keyring, and a malformed DEK is fatal and never reported as the
// not-configured case.
func TestProviderSecretKeyringFromEnv(t *testing.T) {
	t.Run("unset yields nil keyring", func(t *testing.T) {
		keyring, err := providerSecretKeyringFromEnv(func(string) string { return "" }, nil)
		if err != nil {
			t.Fatalf("providerSecretKeyringFromEnv(unset) error = %v, want nil", err)
		}
		if keyring != nil {
			t.Fatal("providerSecretKeyringFromEnv(unset) keyring != nil, want nil")
		}
	})

	t.Run("valid key builds keyring", func(t *testing.T) {
		encoded := base64.StdEncoding.EncodeToString(make([]byte, 32))
		getenv := func(name string) string {
			if name == "ESHU_AUTH_SECRET_ENC_KEY" {
				return encoded
			}
			return ""
		}
		keyring, err := providerSecretKeyringFromEnv(getenv, nil)
		if err != nil {
			t.Fatalf("providerSecretKeyringFromEnv(valid) error = %v, want nil", err)
		}
		if keyring == nil {
			t.Fatal("providerSecretKeyringFromEnv(valid) keyring = nil, want non-nil")
		}
	})

	t.Run("malformed key is fatal and distinct", func(t *testing.T) {
		getenv := func(name string) string {
			if name == "ESHU_AUTH_SECRET_ENC_KEY" {
				return "not-a-valid-key"
			}
			return ""
		}
		keyring, err := providerSecretKeyringFromEnv(getenv, nil)
		if err == nil {
			t.Fatal("providerSecretKeyringFromEnv(malformed) error = nil, want fatal error")
		}
		if errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
			t.Fatalf("malformed key must not report ErrKeyNotConfigured: %v", err)
		}
		if keyring != nil {
			t.Fatal("providerSecretKeyringFromEnv(malformed) keyring != nil, want nil")
		}
	})
}
