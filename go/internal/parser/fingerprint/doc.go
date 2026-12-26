// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fingerprint computes language-generic tree-sitter leaf-walk
// fingerprints over function body nodes for the code-divergence report
// (epic #6833, theory proof in
// (#6834)).
//
// A fingerprint captures four fields: the exact token stream hash
// (comments excluded), the alpha-renamed hash (identifiers and literals
// replaced by positional placeholders), a 128-register MinHash sketch over
// 5-token shingles with 32×4 LSH bands, and the leaf token count.
//
// Full tiers (renamed + sketch) exist for Go, Python, TypeScript, TSX,
// JavaScript, and Java, mirroring production function-entity emission.
// Every other grammar is exact-only: exact hash plus token count, no renamed
// hash, sketch, or bands.
//
// FingerprintBodies hashes the concatenated leaf stream of several body
// nodes in order, so a multi-equation function fingerprints as one unit
// (issue #6865); a single body hashes exactly as FingerprintBody.
//
// The pure-Go wire codec, entity metadata keys, Stats aggregation, Result
// type, and token-level hashing/MinHash/LSH math live in
// github.com/eshu-hq/eshu-sdk/parsercontract/fingerprint; this package owns
// only tree-sitter leaf extraction, language tables, FingerprintBody(ies),
// and Attach/AttachBodies.
package fingerprint
