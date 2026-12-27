// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package searchembed defines the Embedder port and provides local embedding
// implementations for Eshu search.
//
// The package owns the shared Embedder interface plus deterministic, no-network
// embedders. Its outputs are derived retrieval features only: callers may use
// them for semantic or hybrid ranking, but they must not promote vector
// similarity to canonical graph truth.
package searchembed
