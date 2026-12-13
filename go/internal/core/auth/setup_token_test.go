// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSetupTokenVerifier(t *testing.T) {
	t.Parallel()

	t.Run("unset returns nil verifier and nil error", func(t *testing.T) {
		t.Parallel()
		v, err := LoadSetupTokenVerifier(func(string) string { return "" })
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if v != nil {
			t.Fatal("verifier != nil, want nil when unset")
		}
	})

	t.Run("direct env verifies trimmed value in constant time", func(t *testing.T) {
		t.Parallel()
		v, err := LoadSetupTokenVerifier(func(k string) string {
			if k == SetupTokenEnv {
				return "  my-setup-token  \n"
			}
			return ""
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if v == nil || !v("my-setup-token") || v("wrong-token") || v("") {
			t.Fatal("verifier did not match/reject expected tokens")
		}
	})

	t.Run("whitespace-only env fails closed", func(t *testing.T) {
		t.Parallel()
		if _, err := LoadSetupTokenVerifier(func(k string) string {
			if k == SetupTokenEnv {
				return "   \t\n"
			}
			return ""
		}); err == nil {
			t.Fatal("expected error for whitespace-only ESHU_SETUP_TOKEN")
		}
	})

	t.Run("file takes precedence over env and trims whitespace", func(t *testing.T) {
		t.Parallel()
		tokenFile := filepath.Join(t.TempDir(), "setup-token")
		if err := os.WriteFile(tokenFile, []byte("  file-secret-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		v, err := LoadSetupTokenVerifier(func(k string) string {
			switch k {
			case SetupTokenFileEnv:
				return tokenFile
			case SetupTokenEnv:
				return "env-secret-token"
			default:
				return ""
			}
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if v == nil || !v("file-secret-token") || v("env-secret-token") {
			t.Fatal("file token did not take precedence over env token")
		}
	})

	t.Run("unreadable file fails closed", func(t *testing.T) {
		t.Parallel()
		if _, err := LoadSetupTokenVerifier(func(k string) string {
			if k == SetupTokenFileEnv {
				return filepath.Join(t.TempDir(), "does-not-exist")
			}
			return ""
		}); err == nil {
			t.Fatal("expected error for missing ESHU_SETUP_TOKEN_FILE")
		}
	})

	t.Run("empty file fails closed", func(t *testing.T) {
		t.Parallel()
		tokenFile := filepath.Join(t.TempDir(), "empty-token")
		if err := os.WriteFile(tokenFile, []byte("  \n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSetupTokenVerifier(func(k string) string {
			if k == SetupTokenFileEnv {
				return tokenFile
			}
			return ""
		}); err == nil {
			t.Fatal("expected error for empty ESHU_SETUP_TOKEN_FILE")
		}
	})
}

func TestBuildWiringFailsClosedOnBrokenSetupTokenFile(t *testing.T) {
	t.Parallel()

	_, err := BuildWiring(Deps{
		Getenv: func(k string) string {
			if k == SetupTokenFileEnv {
				return filepath.Join(t.TempDir(), "missing")
			}
			return ""
		},
	})
	if err == nil {
		t.Fatal("BuildWiring() = nil, want fail-closed error on unreadable ESHU_SETUP_TOKEN_FILE")
	}
}
