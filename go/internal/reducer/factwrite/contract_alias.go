// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factwrite

import writecontract "github.com/eshu-hq/eshu/go/internal/contract/fact/write"

// Execer aliases the Layer 0 contract port.
type Execer = writecontract.Execer

// VersionedRow aliases the Layer 0 contract definition.
type VersionedRow = writecontract.VersionedRow

// DedupeRowsByFactID delegates to the Layer 0 implementation.
func DedupeRowsByFactID[T any](rows []T, factID func(T) string) []T {
	return writecontract.DedupeRowsByFactID(rows, factID)
}
