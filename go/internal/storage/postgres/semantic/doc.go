// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package semanticstore reads redacted semantic-extraction observability
// aggregates from Postgres for operator status surfaces.
//
// ReadSemanticExtractionObservability executes
// SemanticExtractionObservabilityQuery against semantic_extraction_jobs and
// folds status, budget, guard, policy, and audit counts into the status
// package's semantic.ExtractionStatus snapshot without exposing raw source
// identifiers or payload content.
//
// This package must not import the parent postgres package or
// internal/semanticqueue.
package semanticstore
