// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// PackageID is the canonical affected-package identity the supply-chain
// tests assert against. It matches the identity core's own test fixtures
// use, so a suppression scope built here matches a finding built there.
const PackageID = "pkg:npm/example"

// RepositoryID is the canonical repository identity paired with [PackageID]
// across the supply-chain tests.
const RepositoryID = "repo://example/api"

// VulnerabilitySuppressionFactEnvelope builds one vulnerability-suppression
// fact envelope with the given identity, provenance, and scope. An empty
// expiresAt omits the expires_at payload field entirely, which is how the
// decoder distinguishes an expiry-less suppression from an expired one.
func VulnerabilitySuppressionFactEnvelope(
	id string,
	source string,
	justification string,
	author string,
	authoredAt string,
	expiresAt string,
	scope map[string]any,
) facts.Envelope {
	payload := map[string]any{
		"suppression_id": id,
		"source":         source,
		"justification":  justification,
		"author":         author,
		"authored_at":    authoredAt,
		"scope":          scope,
	}
	if expiresAt != "" {
		payload["expires_at"] = expiresAt
	}
	return facts.Envelope{
		FactID:        id,
		FactKind:      chain.VulnerabilitySuppressionFactKind,
		SchemaVersion: chain.VulnerabilitySuppressionSchemaVersionV1,
		Payload:       payload,
	}
}
