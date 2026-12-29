// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"context"
	"errors"
	"fmt"
	"time"

	collectorcontract "github.com/eshu-hq/eshu/go/internal/contract/collector"
)

// GlobalRegion is the region the AWS collector stamps on account-global rows.
const GlobalRegion = "aws-global"

// OutcomeSourceChanged is the carry-forward outcome recorded when the carry
// source moved before commit.
const OutcomeSourceChanged = "source_changed"

// Failure classes the claim records when a carry fails.
const (
	// FailureClassSourceRead marks a failed read of the carry source.
	FailureClassSourceRead = "aws_carry_forward_source_read"
	// FailureClassSourceChanged marks a commit that found the carry source
	// was no longer the scope's newest pending or active generation, or a
	// claim whose slice and posture-cut reads named different sources.
	FailureClassSourceChanged = "aws_carry_forward_source_changed"
	// FailureClassGrantRead marks a carry that could not read the live
	// producer grants.
	FailureClassGrantRead = "aws_carry_forward_grant_read"
)

// ErrSourceChanged reports that the carry source moved between the read and
// the commit transaction's re-verification, or between a claim's two reads.
var ErrSourceChanged = errors.New("aws carry-forward source generation changed before commit")

// SourceChangedError is the typed ErrSourceChanged the commit writer returns.
type SourceChangedError struct {
	ScopeID            string
	GenerationID       string
	SourceGenerationID string
}

// Error describes the refused commit.
func (e *SourceChangedError) Error() string {
	return fmt.Sprintf("%v: scope %q generation %q expected source %q",
		ErrSourceChanged, e.ScopeID, e.GenerationID, e.SourceGenerationID)
}

// Unwrap lets errors.Is match ErrSourceChanged.
func (e *SourceChangedError) Unwrap() error { return ErrSourceChanged }

// FailureClass is the bounded class ClaimedService records.
func (e *SourceChangedError) FailureClass() string { return FailureClassSourceChanged }

// TerminalFailure is false: a retry re-plans against the new source.
func (e *SourceChangedError) TerminalFailure() bool { return false }

// SourceReadError wraps a failed source read.
type SourceReadError struct {
	Err error
}

// Error describes the failed read.
func (e *SourceReadError) Error() string {
	return fmt.Sprintf("read aws carry-forward source: %v", e.Err)
}

// Unwrap returns the store error.
func (e *SourceReadError) Unwrap() error { return e.Err }

// FailureClass is the bounded class ClaimedService records.
func (e *SourceReadError) FailureClass() string { return FailureClassSourceRead }

// TerminalFailure is false: a store fault is transient.
func (e *SourceReadError) TerminalFailure() bool { return false }

// GrantReadError wraps a failed read of the live producer grants.
type GrantReadError struct {
	Err error
}

// Error describes the failed grant read.
func (e *GrantReadError) Error() string {
	return fmt.Sprintf("read live producer grants for aws carry-forward: %v", e.Err)
}

// Unwrap returns the grant read error.
func (e *GrantReadError) Unwrap() error { return e.Err }

// FailureClass is the bounded class ClaimedService records.
func (e *GrantReadError) FailureClass() string { return FailureClassGrantRead }

// TerminalFailure is false: a grant store fault is transient.
func (e *GrantReadError) TerminalFailure() bool { return false }

// KindSelector names one carried fact kind and how the source reader matches
// it to a slice.
type KindSelector struct {
	FactKind        string
	ServiceKeyField string
	FixedService    string
}

// Slice is one service and region whose loader failed transiently in the new
// generation while the generation holds no facts of its own for it.
type Slice struct {
	ServiceKind string
	Region      string
	ErrorClass  string
	ErrorCode   string
	SoleLoader  bool
}

// SourceQuery asks for the carry source of one new generation.
type SourceQuery struct {
	ScopeID      string
	GenerationID string
	Selectors    []KindSelector
	Slices       []Slice
	GlobalRegion string
}

// StoredFact is one source row exactly as fact_records holds it.
type StoredFact struct {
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

// Source is the reader's answer.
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
	Effect             string
	SoleLoader         bool
}

// Verification is what the commit transaction re-checks before it commits
// carried rows.
type Verification struct {
	ScopeID            string
	GenerationID       string
	SourceGenerationID string
	Markers            []Marker
}

// Store is the storage seam the carrier reads through.
type Store interface {
	ReadCarrySource(context.Context, SourceQuery) (Source, error)
	VerifySourceWriter(Verification) collectorcontract.GenerationStateWriter
}
