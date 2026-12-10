// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package codeownerstools defines pure route selection and the tool
// definition for the MCP CODEOWNERS ownership family.
//
// Route decides whether this package owns a tool and maps decoded arguments to
// a dependency-neutral internal request without executing it. The parent mcp
// package owns the root registration splice and client-visible order, global
// route fanout, the private adapter, HTTP dispatch, authorization, timeouts,
// response budgets, envelopes, summaries, and telemetry. The query package
// owns the bounded single-repository and bulk reads behind the path, including
// repository selector resolution, catch-all precedence, and effective_owner /
// default_owners resolution. This package runs no query and must keep the tool
// name, request path, and query keys stable.
//
// The one coercion this family does not share with the rest of the dispatcher
// is after_order_index, the numeric leg of the single-repository three-part
// keyset cursor. It is formatted only when the caller sent the key, and stays
// the empty string otherwise: the handler admits the cursor only when
// after_order_index, after_pattern, and after_ref all arrive together with
// repository_id, so defaulting an absent leg to "0" would hand it a
// half-supplied cursor on a first page. Bulk-mode arguments (repository_ids,
// owner_ref, after_repository_id) are forwarded alongside the single-repo
// arguments and validated by the HTTP handler.
package codeownerstools
