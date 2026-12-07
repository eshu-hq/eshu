// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package jsonnum provides exact RFC 8259 JSON number grammar validation and
// bounded signed-integer parsing shared across the factschema module (the map
// decoder and typed attribute-shape decoders).
//
// It avoids float64 precision loss, unbounded exponent expansion, and
// arbitrary-length input echoing in error strings. This package is internal to
// github.com/eshu-hq/eshu/sdk/go/factschema.
package jsonnum
