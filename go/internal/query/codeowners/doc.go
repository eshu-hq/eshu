// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package codeowners implements the codeowners-ownership query family:
// bounded, graph-backed reads of Phase 3 DECLARES_CODEOWNER edges (issue
// #5419 Phase 4, #12460), pure rule summarization via SummarizeRules, and
// manifest-vs-codeowners effective_owner + default_owners resolution via
// resolveEffectiveRepositoryOwner.
//
// The handler serves GET /api/v0/codeowners/ownership in two bounded modes:
//
//   - Single-repository mode (repository_id provided as canonical ID,
//     repository name, or org/repo slug): resolves the selector through
//     selector.ResolveExactForAccess, pages DECLARES_CODEOWNER edges with
//     deterministic keyset pagination over (order_index, pattern, owner_ref)
//     (one query without a cursor; three disjoint bounded branch reads merged
//     in Go when a cursor is present), and resolves effective_owner plus
//     default_owners. Precedence applies an exact/derived service-catalog
//     manifest first, otherwise the highest-order_index catch-all rule
//     ("*" or "/*") with all declared co-owners, falling back to the
//     highest-order_index path-specific rule only when no catch-all exists.
//   - Bulk / owner-filtered mode (repository_id omitted): supports optional
//     repository_ids (max 100 selectors, each resolved and grant-filtered),
//     optional owner_ref (anchored on the CodeownerTeam.ref unique index), or
//     fleet-wide listing with deterministic repo.id keyset pagination
//     (after_repository_id), returning per-repository RuleSummary rollups.
//
// SummarizeRules(rows []OwnershipRow) RuleSummary is exported as a pure
// helper so downstream repository/service context surfaces share the exact
// catch-all precedence and path-override grouping rules.
//
// It moved out of root package query (#6060 lane A L2) so the family can be
// read, tested, and changed without pulling in the rest of the query
// surface. It may import only dependency-neutral leaves -- querycontract
// (envelopes, capabilities, row-value decoders, repository access filter,
// content store, and the shared service-catalog correlation port), selector
// (canonical repository selector resolution), auth (request auth bounds,
// tests only), tracing (span plumbing) -- never root package query itself,
// which would create an import cycle.
//
// Three contracts callers must hold. Every read is bounded: the limit clamp
// (default 50, max 200) plus the limit+1 truncation probe, the 100-repo cap
// on repository_ids (with batched selector resolution capped at 1,000 graph
// rows), the 10,000+1 bulk edge hydration cap (trimming overflowing pages to
// complete repositories with truncated=true and next_cursor, or resolving
// exact default_owners via LastMatchOwnerCypher when the first repository
// alone exceeds 10,000 edges), the 10s graph read budget, and the manifest
// lookup cap (querycontract.ServiceCatalogCorrelationMaxLimit). Scoped-grant
// checks fail closed across both canonical IDs and resolved name/slug
// selectors: an ungranted repository in single-repository mode gets the
// bounded empty page without leaking existence, and bulk mode filters out
// ungranted repositories before and after graph reads. Capability registration
// stays in root package query (contract_capability_matrix_ext.go).
//
// See README.md for the full boundary and the file list.
//
// A failed graph read never echoes the backend error: a fence or
// graph-availability verdict answers 503/504, a client cancel 499, and
// anything else a fixed per-step 500 with the error recorded on the handler
// span (#7674).
package codeowners
