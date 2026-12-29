// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package impact declares the supply-chain impact snapshot DTOs: the
// envelope-bearing views the Postgres storage layer produces and the reducer
// consumes. The types live here, instead of beside either side, so storage
// can construct them without importing an upper package and the reducer can
// name them without a storage import.
//
// Every DTO is plain data: fact envelopes plus scalar keys, tokens, and
// status fields. Loads assemble their own copies (see the clone helpers in
// the storage layer), so a DTO never aliases storage-internal row buffers,
// and consumers treat the envelope slices as read-only snapshots of one
// read-only transaction.
//
// The reducer keeps its historic names as aliases over these types, so
// existing handler, evidence, and fan-out code is unchanged: the structs
// moved, the spellings did not.
//
// This is a leaf declaration package: struct and func types only. It
// performs no I/O, holds no SQL, and admits nothing. The snapshot SQL lives
// in go/internal/storage/postgres; the expansion, classification, and marker
// logic that reads these views lives in go/internal/reducer/supplychain.
package impact
