// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package docstruth defines the versioned docs-truth-surface.v1 contract
// exported by Eshu core for downstream documentation verification.
//
// Surface captures the visible Cobra command tree of the core eshu binary and
// the supported HTTP endpoint inventory (embedded OpenAPI routes plus mounted
// non-OpenAPI runtime endpoints). MarshalCanonical emits deterministic 2-space
// indented JSON with a trailing newline; Parse validates the schema version
// and rejects empty or malformed surfaces with typed sentinel errors.
package docstruth
