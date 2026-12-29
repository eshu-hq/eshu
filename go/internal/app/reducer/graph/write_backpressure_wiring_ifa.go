// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build ifafaultinjection

package graph

import (
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// CanonicalGate returns the underlying canonical-class backpressure gate.
// It exists for the ifafaultinjection lease-expiry barrier tests, which
// assert a held handler retains no canonical permits.
func (g WriteGate) CanonicalGate() *sourcecypher.BackpressureGate {
	return g.canonicalGate
}
