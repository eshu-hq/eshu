// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import "github.com/eshu-hq/eshu/go/internal/query"

// Cookie-secure constants (v0.2.0): the values and operator env name an
// external binary needs to fill AuthWiringDeps.CookieSecure and
// CoreServeDeps.CookieSecure the way core-api does.
const (
	// CookieSecureAuto keeps Secure set except for a plain-HTTP loopback
	// origin. It is the default.
	CookieSecureAuto = query.CookieSecureAuto
	// CookieSecureAlways sets Secure on every session and CSRF cookie.
	CookieSecureAlways = query.CookieSecureAlways
	// CookieSecureModeEnv is the operator env variable that selects the
	// mode (ESHU_AUTH_COOKIE_SECURE).
	CookieSecureModeEnv = query.CookieSecureModeEnv
)

// ValidateCookieSecureMode parses raw operator input (the
// CookieSecureModeEnv value) into a CookieSecureMode. Empty means
// CookieSecureAuto; an unrecognized value is an error, never a silent
// default.
func ValidateCookieSecureMode(value string) (CookieSecureMode, error) {
	return query.ValidateCookieSecureMode(value) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
