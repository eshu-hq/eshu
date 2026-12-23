// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package advisory implements the supply-chain advisory query read models:
// the browsable CVE-intelligence catalog (CatalogStore, one bounded
// page of canonical advisories with no anchor required) and the source-only
// vulnerability advisory evidence detail (EvidenceStore, canonical
// advisory identities with per-source severity, affected-package/product,
// EPSS, KEV, and reference evidence grouped by BuildEvidenceRows),
// both served from active vulnerability source facts in Postgres.
//
// It moved out of root package query (#6060 lane A) so this family can be
// read, tested, and changed without pulling in the rest of the query surface.
// It depends only on dependency-neutral leaves -- querycontract (row-value
// decoders), decode (classified fact-decode failures), sdk/go/factschema
// (the typed vulnerability decode seams), array, and
// storage/postgres/facts/payload (exact-int64 fact payload decoding) --
// never on root
// package query itself, which would create an import cycle: root's
// compat_supply_chain.go imports this package for the compatibility
// aliases cmd/api and cmd/mcp-server still use.
//
// Two contracts callers must hold. A store reading through
// EvidenceQueryer must return rows for the exact
// ListEvidenceQuery parameter order; the evidence filter must carry
// an anchor (HasScope), because an unscoped read over the whole
// vulnerability fact corpus is rejected before any SQL runs. A caller
// reading EvidenceRow must treat a dropped Sources entry as a
// dead-lettered malformed fact (input_invalid), not as missing data: facts
// that fail typed-decode validation never contribute zero-valued rows.
// BuildEvidenceRows merges observations that differ only by fact id (the same
// advisory fact active in several collection windows) into one entry, keeping
// every contributing fact id, so counts and detail=handles caps reflect
// distinct evidence rather than window repeats.
//
// Capability registration stays in root package query
// (contract_supply_chain.go), which owns the router and always links into
// the production binary. The handler files stay in root until the hub PR3,
// so the advisory tests stay there too and reach this package as
// advisory.X; see README.md for which tests live where and why.
package advisory
