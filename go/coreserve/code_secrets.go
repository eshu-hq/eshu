// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
)

// Code-read hardcoded-secrets surface (v0.8.0): the secrets-investigate
// mount over internal/query/codequery, with no SQL, auth, or telemetry of
// its own.
type (
	// CodeHardcodedSecretsDeps carries the narrow dependency surface the
	// POST /api/v0/code/security/secrets/investigate route needs.
	CodeHardcodedSecretsDeps = codequery.CodeHardcodedSecretsDeps
)

// MountCodeHardcodedSecrets registers ONLY the POST
// /api/v0/code/security/secrets/investigate route on mux through core's
// existing handler built from deps. It adds no SQL, auth, or telemetry of
// its own.
//
// A nil mux is an error and registers nothing.
func MountCodeHardcodedSecrets(mux *http.ServeMux, deps CodeHardcodedSecretsDeps) error {
	return codequery.MountCodeHardcodedSecrets(mux, deps) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
