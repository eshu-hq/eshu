// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package apicontract

import (
	"strings"

	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
)

// EnvelopeMIMEType selects the stable Eshu response envelope.
const EnvelopeMIMEType = "application/eshu.envelope+json"

// QueryProfile re-exports the runtime QueryProfile enum for wire envelopes.
type QueryProfile = runtimeprofile.QueryProfile

// GraphBackend re-exports the runtime GraphBackend enum for wire envelopes.
type GraphBackend = runtimeprofile.GraphBackend

const (
	// ProfileLocalLightweight identifies the lightweight local query profile.
	ProfileLocalLightweight = runtimeprofile.ProfileLocalLightweight
	// ProfileLocalAuthoritative identifies the authoritative local query profile.
	ProfileLocalAuthoritative = runtimeprofile.ProfileLocalAuthoritative
	// ProfileLocalFullStack identifies the full-stack local query profile.
	ProfileLocalFullStack = runtimeprofile.ProfileLocalFullStack
	// ProfileProduction identifies the production query profile.
	ProfileProduction = runtimeprofile.ProfileProduction

	// GraphBackendNeo4j selects the canonical Neo4j graph backend.
	GraphBackendNeo4j = runtimeprofile.GraphBackendNeo4j
)

// NormalizeQueryProfile returns a supported profile or the empty profile.
func NormalizeQueryProfile(raw string) QueryProfile {
	return runtimeprofile.NormalizeQueryProfile(raw)
}

// AppendReason appends reason to reasons, trimmed, deduplicated, and skipped when blank.
func AppendReason(reasons []string, reason string) []string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return reasons
	}
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

// NonEmptyStrings returns a new slice containing trimmed non-empty strings.
func NonEmptyStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			out = append(out, s)
		}
	}
	return out
}
