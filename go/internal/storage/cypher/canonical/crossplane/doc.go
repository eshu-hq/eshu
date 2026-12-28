// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package crossplane owns Crossplane Claim/XR -> XRD SATISFIED_BY and
// CrossplaneComposition -> XRD IMPLEMENTS edge rows, Cypher templates, and
// statement-free write parts (#13461). The parent cypher package owns Statement
// construction, Executor dispatch, and the writer API.
package crossplane
