// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/auth/declarative"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// writeCoreTestFile writes one fixture file for the declarative wiring
// tests.
func writeCoreTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", filepath.Base(path), err)
	}
}

// TestReconcileCoreDeclarativeProvidersUnsetIsNoOp proves the wiring guard:
// with the declarative env unset the helper returns before touching the
// store or the keyring, so a deployment that never opted in keeps its
// local-user behavior even with a malformed DEK present.
func TestReconcileCoreDeclarativeProvidersUnsetIsNoOp(t *testing.T) {
	getenv := func(name string) string {
		if name == "ESHU_AUTH_SECRET_ENC_KEY" {
			return "not-a-valid-key"
		}
		return ""
	}
	if err := reconcileCoreDeclarativeProviders(context.Background(), nil, getenv, nil, nil); err != nil {
		t.Fatalf("reconcileCoreDeclarativeProviders with env unset = %v, want nil", err)
	}
}

// TestReconcileCoreDeclarativeProvidersMissingKeyringFailsClosed proves a
// configured file with an enabled provider and no DEK fails startup
// through the reconciler's sentinel. It needs no database: the keyring
// gate runs before any store call.
func TestReconcileCoreDeclarativeProvidersMissingKeyringFailsClosed(t *testing.T) {
	dir := t.TempDir()
	secretPath := dir + "/secret"
	writeCoreTestFile(t, secretPath, "gh-secret")
	filePath := dir + "/providers.json"
	writeCoreTestFile(t, filePath, `{"providers": [{
		"provider_config_id": "pc_github_main",
		"provider_kind": "github",
		"client_id": "Iv1.example",
		"client_secret_file": "`+secretPath+`",
		"allowed_orgs": ["example-org"]
	}]}`)
	getenv := func(name string) string {
		if name == declarative.FileEnv {
			return filePath
		}
		return ""
	}

	err := reconcileCoreDeclarativeProviders(context.Background(), nil, getenv, nil, nil)
	if !errors.Is(err, declarative.ErrKeyringRequired) {
		t.Fatalf("error = %v, want declarative.ErrKeyringRequired", err)
	}
	if !errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
		t.Fatalf("error = %v, want wrapped secretcrypto.ErrKeyNotConfigured", err)
	}
}
