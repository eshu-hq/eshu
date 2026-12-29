// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

// ScopeVectorCompleteSQL exposes the shipped completeness query text to the
// external live proofs, which EXPLAIN the production statement rather than a
// hand-copied one.
const ScopeVectorCompleteSQL = scopeVectorCompleteSQL

// ListPendingSearchVectorScopesScopedSQL exposes the shipped scoped pending
// query text to the external live proofs for the same reason.
const ListPendingSearchVectorScopesScopedSQL = listPendingSearchVectorScopesScopedSQL
