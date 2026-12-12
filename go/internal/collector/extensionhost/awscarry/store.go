// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
)

// SourceQuery asks for the carry source of one new generation: the scope's
// newest pending or active generation other than GenerationID, and its rows
// of the selected kinds matching a slice. For a standard selector, a row
// matches when its payload service field equals the slice's service and its
// payload region is the slice's region or GlobalRegion — or any region when
// slice.SoleLoader is true. For a fixed-service selector (such as Trusted
// Advisor), a row matches only when slice.SoleLoader is true and
// selector.FixedService equals the slice's service, ignoring payload region.
type SourceQuery struct {
	ScopeID string
	// GenerationID is the new generation; it is never its own source.
	GenerationID string
	Selectors    []KindSelector
	Slices       []Slice
	GlobalRegion string
}

// StoredFact is one source row exactly as fact_records holds it.
type StoredFact struct {
	// SliceIndex is the index into SourceQuery.Slices of the first slice the
	// row matched.
	SliceIndex       int
	FactKind         string
	StableFactKey    string
	SchemaVersion    string
	SourceConfidence string
	SourceSystem     string
	SourceFactKey    string
	SourceURI        string
	SourceRecordID   string
	ObservedAt       time.Time
	IsTombstone      bool
	Payload          map[string]any
}

// Source is the reader's answer. GenerationID is empty when the scope has no
// pending or active generation other than the new one, which means no carry.
type Source struct {
	GenerationID string
	Facts        []StoredFact
}

// Marker records one carried slice on the new generation.
type Marker struct {
	ServiceKind        string
	Region             string
	ErrorClass         string
	SourceGenerationID string
	CarriedFacts       int
	OldestObservedAt   time.Time
	// Effect is the warning effect of a posture-truncated cut
	// (cloud.AWSWarningEffectPostureTruncated), whose marker counts carried
	// posture rows only. It is empty for a whole-service slice.
	Effect string
	// SoleLoader records that the slice carried under the #12482 sole-loader
	// rule (matching every predecessor row of the service regardless of
	// payload region).
	SoleLoader bool
}

// Verification is what the commit transaction re-checks before it commits
// carried rows: SourceGenerationID must still be the scope's newest pending
// or active generation other than GenerationID, under the scope row lock.
type Verification struct {
	ScopeID            string
	GenerationID       string
	SourceGenerationID string
	Markers            []Marker
}

// Store is the storage seam the carrier reads through. The Postgres
// implementation lives in storage/postgres/facts/carry.
type Store interface {
	// ReadCarrySource reads the source generation and its matching rows in
	// one statement snapshot.
	ReadCarrySource(context.Context, SourceQuery) (Source, error)
	// VerifySourceWriter returns the commit-transaction writer that
	// re-verifies the source and records the markers. It must fail with an
	// error matching ErrSourceChanged when the source moved, so the whole
	// generation rolls back.
	VerifySourceWriter(Verification) collector.GenerationStateWriter
}
