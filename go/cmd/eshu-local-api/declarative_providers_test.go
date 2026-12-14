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

// TestReconcileDeclarativeProvidersUnsetIsNoOp proves the local wiring
// guard: with the declarative env unset the helper returns before touching
// the store, preserving local-user mode.
func TestReconcileDeclarativeProvidersUnsetIsNoOp(t *testing.T) {
	getenv := func(string) string { return "" }
	if err := reconcileDeclarativeProviders(context.Background(), nil, getenv, nil, nil, nil); err != nil {
		t.Fatalf("reconcileDeclarativeProviders with env unset = %v, want nil", err)
	}
}

// TestReconcileDeclarativeProvidersMissingKeyringFailsClosed proves a
// configured file with an enabled provider and no DEK fails startup
// through the reconciler's sentinel. It needs no database: the keyring
// gate runs before any store call.
func TestReconcileDeclarativeProvidersMissingKeyringFailsClosed(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretPath, []byte("gh-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(dir, "providers.json")
	body := `{"providers": [{
		"provider_config_id": "pc_github_main",
		"provider_kind": "github",
		"client_id": "Iv1.example",
		"client_secret_file": "` + secretPath + `",
		"allowed_orgs": ["example-org"]
	}]}`
	if err := os.WriteFile(filePath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		if name == declarative.FileEnv {
			return filePath
		}
		return ""
	}

	err := reconcileDeclarativeProviders(context.Background(), nil, getenv, nil, nil, nil)
	if !errors.Is(err, declarative.ErrKeyringRequired) {
		t.Fatalf("error = %v, want declarative.ErrKeyringRequired", err)
	}
	if !errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
		t.Fatalf("error = %v, want wrapped secretcrypto.ErrKeyNotConfigured", err)
	}
}
