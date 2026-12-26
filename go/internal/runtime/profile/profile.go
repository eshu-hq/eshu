// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package profile

import (
	"fmt"
	"strings"
)

// QueryProfile names one supported query runtime profile.
type QueryProfile string

// Query profiles define the supported runtime evidence tiers.
const (
	// ProfileLocalLightweight serves bounded content-backed local reads.
	ProfileLocalLightweight   QueryProfile = "local_lightweight"
	ProfileLocalAuthoritative QueryProfile = "local_authoritative"
	ProfileLocalFullStack     QueryProfile = "local_full_stack"
	ProfileProduction         QueryProfile = "production"
)

// GraphBackend names one supported graph adapter.
type GraphBackend string

// Graph backends define the supported graph adapters.
const (
	// GraphBackendNeo4j selects the canonical Neo4j graph backend.
	GraphBackendNeo4j GraphBackend = "neo4j"
)

// ParseGraphBackend validates raw against supported adapters (empty defaults to
// neo4j; unsupported backends including nornicdb/nornic fail closed).
func ParseGraphBackend(raw string) (GraphBackend, error) {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "", string(GraphBackendNeo4j):
		if trimmed != "" && trimmed != string(GraphBackendNeo4j) {
			return "", fmt.Errorf("invalid graph backend %q", trimmed)
		}
		return GraphBackendNeo4j, nil
	case "nornicdb", "nornic":
		return "", fmt.Errorf("graph backend %q is not supported; Neo4j is the only supported graph backend", trimmed)
	default:
		return "", fmt.Errorf("invalid graph backend %q", trimmed)
	}
}

// NormalizeQueryProfile returns a supported profile or the empty profile.
func NormalizeQueryProfile(raw string) QueryProfile {
	p, err := ParseQueryProfile(raw)
	if err != nil {
		return ""
	}
	return p
}

// ParseQueryProfile validates raw against the supported query profiles.
func ParseQueryProfile(raw string) (QueryProfile, error) {
	switch QueryProfile(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case ProfileLocalLightweight:
		return ProfileLocalLightweight, nil
	case ProfileLocalAuthoritative:
		return ProfileLocalAuthoritative, nil
	case ProfileLocalFullStack:
		return ProfileLocalFullStack, nil
	case ProfileProduction:
		return ProfileProduction, nil
	default:
		return "", fmt.Errorf("invalid query profile %q", strings.TrimSpace(raw))
	}
}
