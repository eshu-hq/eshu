// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"bytes"
	"encoding/base64"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// validDEKEnv is a Getenv carrying a well-formed provider-config DEK, so a
// test can build the wiring without tripping the unset-DEK startup failure
// core-api has on main.
func validDEKEnv(key string) string {
	if key == "ESHU_AUTH_SECRET_ENC_KEY" {
		return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	}
	return ""
}

func TestBuildWiringNilDatabaseBuildsEveryHandler(t *testing.T) {
	t.Parallel()
	wiring, err := BuildWiring(Deps{Getenv: validDEKEnv, BootstrapMode: BootstrapModeGenerated})
	if err != nil {
		t.Fatalf("BuildWiring(nil DB) err = %v, want nil", err)
	}
	if wiring == nil {
		t.Fatal("BuildWiring returned a nil wiring")
	}
	v := reflect.ValueOf(*wiring)
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).IsNil() {
			t.Errorf("CoreAuthWiring.%s is nil, want a fail-closed handler", v.Type().Field(i).Name)
		}
	}
}

// TestBuildWiringNilDatabaseFailsClosed mounts the nil-DB wiring on the real
// serving mux and proves every auth route the wiring serves answers its
// documented fail-closed status (setup routes 500, session, local-login,
// admin, login and provider-config routes 503) and never panics or answers
// 200 for a DB-backed route. The route table is in wiring_routes_test.go.
func TestBuildWiringNilDatabaseFailsClosed(t *testing.T) {
	t.Parallel()
	wiring, err := BuildWiring(Deps{Getenv: validDEKEnv})
	if err != nil {
		t.Fatalf("BuildWiring: %v", err)
	}
	handler, err := query.NewCoreServeMux(query.CoreServeDeps{
		Profile: query.ProfileProduction,
		Auth:    wiring,
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}
	for _, route := range nilDatabaseAuthRoutes {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(route.method, route.path, nil))
		if rec.Code != route.status {
			t.Errorf("%s %s = %d, want %d (%s) (body %s)",
				route.method, route.path, rec.Code, route.status, route.why, rec.Body.String())
		}
	}
}

func TestBuildWiringNilGetenvAndLoggerAreSafe(t *testing.T) {
	t.Parallel()
	if _, err := BuildWiring(Deps{Getenv: validDEKEnv, Logger: nil}); err != nil {
		t.Fatalf("BuildWiring(nil logger) err = %v, want nil", err)
	}
	// A nil Getenv reads as an empty environment, so it fails exactly like
	// an unset DEK: an error, never a panic.
	_, err := BuildWiring(Deps{Getenv: nil, Logger: nil})
	if !errors.Is(err, secretcrypto.ErrKeyNotConfigured) {
		t.Fatalf("BuildWiring(nil getenv) err = %v, want wrapped ErrKeyNotConfigured", err)
	}
}

func TestBuildWiringKeyringFromGetenv(t *testing.T) {
	t.Parallel()
	_, err := BuildWiring(Deps{Getenv: func(key string) string {
		if key == "ESHU_AUTH_SECRET_ENC_KEY" {
			return "not-base64-!!"
		}
		return ""
	}})
	if err == nil || !strings.Contains(err.Error(), "configure provider secret keyring") {
		t.Fatalf("BuildWiring misconfigured DEK err = %v, want configure provider secret keyring", err)
	}

	// Unset DEK fails startup, matching core-api on main: isKeyNotConfigured
	// keeps main's string check, which never matches the sentinel.
	_, err = BuildWiring(Deps{Getenv: func(string) string { return "" }})
	if !errors.Is(err, secretcrypto.ErrKeyNotConfigured) ||
		!strings.Contains(err.Error(), "configure provider secret keyring") {
		t.Fatalf("BuildWiring unset DEK err = %v, want configure provider secret keyring wrapping ErrKeyNotConfigured", err)
	}

	if _, err := BuildWiring(Deps{Getenv: validDEKEnv}); err != nil {
		t.Fatalf("BuildWiring valid DEK err = %v, want nil", err)
	}
}

func TestNewBrowserSessionResolverNilDatabaseIsNil(t *testing.T) {
	t.Parallel()
	if got := NewBrowserSessionResolver(nil, nil); got != nil {
		t.Fatalf("NewBrowserSessionResolver(nil DB) = %v, want nil", got)
	}
}

func TestNewOIDCRateLimiterGatedOnOIDCEnabled(t *testing.T) {
	t.Parallel()
	off := func(string) string { return "" }
	if got := NewOIDCRateLimiter(off, nil); got != nil {
		t.Fatalf("limiter with OIDC disabled = %v, want nil", got)
	}
	if got := NewOIDCRateLimiter(nil, nil); got != nil {
		t.Fatalf("limiter with nil getenv = %v, want nil", got)
	}
	on := func(key string) string {
		if key == "ESHU_AUTH_OIDC_ENABLED" {
			return "true"
		}
		return ""
	}
	if got := NewOIDCRateLimiter(on, nil); got == nil {
		t.Fatal("limiter with OIDC enabled = nil, want a limiter")
	}
}
