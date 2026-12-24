// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

// Entries returns a sorted copy of the catalog entries. It is a test-only
// accessor: production planning reads entries through the catalog's own
// ordered views, and the sorted-copy contract is what the parse and
// annotation tests pin.
func (c *Catalog) Entries() []Entry {
	out := make([]Entry, len(c.entries))
	copy(out, c.entries)
	return out
}
