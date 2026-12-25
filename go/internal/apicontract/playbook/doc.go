// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package playbook holds the pure deterministic query-playbook catalog,
// types, validation, and parameter resolver: Definition, Catalog,
// CatalogVersions, ToolNames, Lookup, Summary, ResolveParams, IsRawCypherTool,
// Support, and the parameter-binding constructors (InputParam, LimitParam,
// ConstStringParam, BoolParam).
//
// A playbook is data, not executable code: it names the ordered first-class
// tool calls a workflow takes (never raw Cypher), their bounded parameters
// with default limits, the expected AnswerTruthClass and evidence per step,
// optional drilldowns, and declared failure modes with recommended fallbacks.
// Definition.Resolve turns a Definition plus declared inputs into a
// ResolvedPlaybook of fully specified, bounded calls without reading any
// external or live-backend state, so equal inputs always yield an equal
// result.
//
// This package holds no HTTP handlers or routes (HTTP query serving lives in
// eshu-api). It imports only its parent package go/internal/apicontract and
// the standard library.
package playbook
