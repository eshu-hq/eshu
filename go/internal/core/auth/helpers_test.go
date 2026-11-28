// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

func TestIsKeyNotConfiguredMatchesMissingKey(t *testing.T) {
	t.Parallel()
	if !isKeyNotConfigured(errors.New("provider secret encryption key is not configured")) {
		t.Fatal("expected missing-key error to match")
	}
	if isKeyNotConfigured(nil) {
		t.Fatal("nil error must not match")
	}
	if isKeyNotConfigured(errors.New("boom")) {
		t.Fatal("unrelated error must not match")
	}
	// Legacy behavior pinned on purpose: main's string check does not match
	// the typed sentinel ("secretcrypto: no DEK configured"). Flip this with
	// the follow-up that fixes isKeyNotConfigured.
	if isKeyNotConfigured(secretcrypto.ErrKeyNotConfigured) {
		t.Fatal("ErrKeyNotConfigured matched; core-api on main does not match it")
	}
}

func TestEnvOrEmptyReadsTrimmed(t *testing.T) {
	t.Parallel()
	getenv := func(key string) string {
		if key == "PRESENT" {
			return "  value  "
		}
		return ""
	}
	if got := EnvOrEmpty(getenv, "PRESENT"); got != "value" {
		t.Fatalf("EnvOrEmpty = %q, want trimmed value", got)
	}
	if got := EnvOrEmpty(getenv, "ABSENT"); got != "" {
		t.Fatalf("EnvOrEmpty absent = %q, want empty", got)
	}
	if got := EnvOrEmpty(nil, "ABSENT"); got != "" {
		t.Fatalf("EnvOrEmpty nil getenv = %q, want empty", got)
	}
}

type typedNilPort struct{}

func TestUnwrapNilAdmissionPortUnwrapsTypedNil(t *testing.T) {
	t.Parallel()
	var nilPtr *typedNilPort
	if got := unwrapNilAdmissionPort[any](any(nilPtr)); got != nil {
		t.Errorf("typed-nil pointer = %v, want nil", got)
	}
	var nilMap map[string]int
	if got := unwrapNilAdmissionPort[any](any(nilMap)); got != nil {
		t.Errorf("nil map = %v, want nil", got)
	}
	var nilSlice []int
	if got := unwrapNilAdmissionPort[any](any(nilSlice)); got != nil {
		t.Errorf("nil slice = %v, want nil", got)
	}
	live := &typedNilPort{}
	if got := unwrapNilAdmissionPort[any](any(live)); got != any(live) {
		t.Errorf("live port changed: got %v", got)
	}
	if got := unwrapNilAdmissionPort(42); got != 42 {
		t.Errorf("non-nilable kind = %v, want 42", got)
	}
	if got := unwrapNilAdmissionPort[any](nil); got != nil {
		t.Errorf("untyped nil = %v, want nil", got)
	}
}

func TestLoadBootstrapModeClosedEnum(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"unset defaults to generated", "", BootstrapModeGenerated, false},
		{"sso-only", "sso-only", BootstrapModeSSOOnly, false},
		{"padded disabled", "  disabled ", BootstrapModeDisabled, false},
		{"unknown fails closed", "bogus", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := LoadBootstrapMode(func(key string) string {
				if key != "ESHU_AUTH_BOOTSTRAP_MODE" {
					t.Errorf("read unexpected env %q", key)
				}
				return tc.raw
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("LoadBootstrapMode err = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("LoadBootstrapMode = %q, want %q", got, tc.want)
			}
		})
	}
	if got, err := LoadBootstrapMode(nil); err != nil || got != BootstrapModeGenerated {
		t.Fatalf("LoadBootstrapMode(nil) = %q, %v; want generated, nil", got, err)
	}
}

func TestResolveProviderKeyring(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)

	// Unset DEK: a startup error, matching core-api on main.
	keyring, err := resolveProviderKeyring(func(string) string { return "" }, logger)
	if keyring != nil || !errors.Is(err, secretcrypto.ErrKeyNotConfigured) ||
		!strings.Contains(err.Error(), "configure provider secret keyring") {
		t.Fatalf("unset DEK = (%v, %v), want configure provider secret keyring wrapping ErrKeyNotConfigured", keyring, err)
	}

	// Misconfigured DEK: startup error, never a silent downgrade.
	_, err = resolveProviderKeyring(func(key string) string {
		if key == "ESHU_AUTH_SECRET_ENC_KEY" {
			return "not-base64-!!"
		}
		return ""
	}, logger)
	if err == nil || !strings.Contains(err.Error(), "configure provider secret keyring") {
		t.Fatalf("misconfigured DEK err = %v, want configure provider secret keyring", err)
	}

	// Valid DEK: keyring resolved.
	good := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	keyring, err = resolveProviderKeyring(func(key string) string {
		if key == "ESHU_AUTH_SECRET_ENC_KEY" {
			return good
		}
		return ""
	}, logger)
	if err != nil || keyring == nil {
		t.Fatalf("valid DEK = (%v, %v), want keyring", keyring, err)
	}
}
