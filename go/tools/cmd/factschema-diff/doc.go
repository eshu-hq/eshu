// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command factschema-diff is the contracts schema-diff breaking-change gate
// (Contract System v1 §6 enforcement gate 1).
//
// It diffs generated JSON Schemas from
// github.com/eshu-hq/eshu-sdk/factschema/schema against a baseline (default:
// compares the pinned module versions in go/go.mod at the merge-base of HEAD
// against origin/main and HEAD, failing closed on replace directives and
// downloading both versions when the pin changes). Explicit -base-schema-dir /
// -schema-dir compares two directories on disk, and -schema-dir alone diffs
// against a git ref. It compares the UNION of baseline and current schema
// files and fails when a schema changed in a way that breaks compatibility — a field
// removed or renamed (required, or optional under a fail-closed
// additionalProperties:false schema), a field's type or value space narrowed
// (including a nested map-value or array-item type), an optional field
// promoted to required, a brand-new required field added, or an entire schema
// file deleted — without a corresponding major version bump in the schema's
// title marker ("... (schema version N)"). An additive optional field, or a
// schema file with no counterpart at the baseline ref (a brand-new fact
// kind), is not a break.
package main
