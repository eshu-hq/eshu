// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rulepack owns PostgreSQL persistence for the rule_pack_registry table
// and active-scope lookups used by reducer startup reconciliation.
//
// [Store] (via [NewStore]) operates over a [db.ExecQueryer] and persists one
// [Record] per declarative correlation rule pack, including the graph retract
// descriptor ([GrantedOutputs]) required when a removed pack's YAML is no
// longer on disk and the bounded pack metadata ([PackMetadata]) served by
// read-only API detail endpoints.
//
// This package is a storage leaf: it depends on [db], [array],
// internal/pgshared, and standard library packages only, and never embeds
// table DDL (owned by migration 033).
package rulepack
