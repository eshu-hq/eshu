// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"errors"
	"net/http"
)

// CodeHardcodedSecretsDeps carries the narrow dependency surface the POST
// /api/v0/code/security/secrets/investigate route needs: the content store
// the existing handler type-asserts to HardcodedSecretSourceInvestigator
// (WithSource preferred, plain-investigator fallback defaulting to the side
// table), plus the graph, content, and profile context the shared
// CodeHandler threads through it for the repository selector. It is a
// separate Deps from the sibling investigation deps on purpose: the
// secret-line read stays on its own isolated least-privilege surface and
// never bundles with the topic/structure pin. A nil Content keeps the
// staying fail-closed 503 from hardcodedSecretRowsWithSource.
type CodeHardcodedSecretsDeps struct {
	Content ContentStore
	Neo4j   GraphQuery
	Profile QueryProfile
}

// MountCodeHardcodedSecrets registers ONLY the POST
// /api/v0/code/security/secrets/investigate route on mux through the
// existing handleHardcodedSecretInvestigation handler built from deps. It
// is the upstream seam for the secrets-investigate compute extraction:
// callers mount one route without inheriting the rest of the CodeHandler
// surface. An empty Profile defaults to production; any other value passes
// through to the handler's own profile normalization unchanged. A nil mux
// registers nothing and returns an error.
func MountCodeHardcodedSecrets(mux *http.ServeMux, deps CodeHardcodedSecretsDeps) error {
	if mux == nil {
		return errors.New("codequery: MountCodeHardcodedSecrets requires a non-nil mux")
	}
	profile := deps.Profile
	if profile == "" {
		profile = ProfileProduction
	}
	handler := &CodeHandler{
		Content: deps.Content,
		Neo4j:   deps.Neo4j,
		Profile: profile,
	}
	mux.HandleFunc("POST /api/v0/code/security/secrets/investigate", handler.handleHardcodedSecretInvestigation)
	return nil
}
