// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package docintent builds the documentation_materialization reducer
// intent from one immutable scope generation (eshu-hq/eshu#12262). When the
// generation carries at least one documentation_document,
// documentation_section, documentation_link, or documentation_entity_mention
// fact, it asks the reducer's DocumentationEdgeMaterializationHandler to
// project and retract canonical DOCUMENTS edges for that scope generation
// once. The anchor is the earliest such fact in original input order across
// all four kinds, so the reducer claim is stable across reprojections.
// documentation_source is connector metadata and never triggers. Only
// envelope metadata is read; no payload is decoded. Root projector assembly
// owns lookup construction and lifetime, invocation order, queue writes,
// retries, and telemetry.
//
// The package name is docintent, not documentation, because go/build ignores
// every file that declares "package documentation" (the legacy godoc
// convention); mcp/documentation uses doctools for the same reason.
package docintent
