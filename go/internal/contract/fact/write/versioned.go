// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import "time"

// VersionedRow is one canonical fact-record row for a batched
// insert of a governed reducer-derived fact. It mirrors Row with an
// added SchemaVersion field, matching the positional arguments of the retired
// versioned single-row upsert so a batched writer is a drop-in replacement for
// the per-row loop it replaces.
type VersionedRow struct {
	FactID           string
	ScopeID          string
	GenerationID     string
	FactKind         string
	StableFactKey    string
	SchemaVersion    string
	CollectorKind    string
	SourceConfidence string
	SourceSystem     string
	SourceFactKey    string
	SourceURI        *string
	SourceRecordID   *string
	ObservedAt       time.Time
	IngestedAt       time.Time
	IsTombstone      bool
	Payload          string
	// FencingToken is the row's write-ordering watermark, carried on the INSERT
	// so the conflict guard has something to rank a colliding pass against.
	// Leave it zero unless the domain's intent can be replayed by two workers
	// holding different views of the evidence; see
	// BatchInsertVersionedQuery for why 0 is not a safe resting
	// state for one that can, and Row.FencingToken for the
	// unversioned sibling this mirrors.
	FencingToken int64
}
