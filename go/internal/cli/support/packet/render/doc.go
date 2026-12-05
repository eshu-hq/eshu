// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package render serves POST /api/v0/investigation/packet/render over
// client-supplied investigation evidence packets.
//
// The package is stateless and keeps its import closure minimal: standard
// library plus internal/query/querycontract and
// internal/query/querycontract/packet only (never answerquality, reportbundle,
// or serviceintel). internal/cli/support delegates its render route here, and
// a follow-up go/coreserve PR will mount this package so core-api and eshu-api
// run one implementation.
//
// Mount registers only Route on the caller's mux and returns an error when mux
// is nil. ServeHTTP enforces MaxBodyBytes (413 on oversize), strict single-object
// JSON decoding with unknown fields rejected (400), a non-empty
// packet.packet_id (400), and packet format parsing (400 on unknown formats;
// empty defaults to JSON). On success it writes the raw rendered bytes with the
// format's Content-Type rather than a query response envelope.
package render
