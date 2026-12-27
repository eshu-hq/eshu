// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package searchdocs defines the curated search-document contract and
// deterministic lexical/text-hashing helpers for Eshu's search lane.
//
// The package projects already-indexed content and read-model summaries into
// bounded documents and provides the shared DocumentText, DocumentContentHash,
// TermKey, DocumentTerms, and QueryTerms helpers used by BM25 index writers,
// vector builders, and local embedders. It deliberately stays stdlib-only and
// separate from graph writes and public API handlers: projected documents are
// derived evidence, and graph expansion must use the stable handles carried on
// each Document.
package searchdocs
