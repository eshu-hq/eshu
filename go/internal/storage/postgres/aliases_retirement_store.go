// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

// Compatibility aliases for the retirement store subpackage. Existing
// callers keep using the root package surface until a later repoint
// moves them to the subpackage import directly.

// BlockingLease aliases the retirement/store subpackage type of the same name.
type BlockingLease = retirementstore.BlockingLease

// ClaimedPurgeRequest aliases the retirement/store subpackage type of the same name.
type ClaimedPurgeRequest = retirementstore.ClaimedPurgeRequest

// ClaimedPurgeResult aliases the retirement/store subpackage type of the same name.
type ClaimedPurgeResult = retirementstore.ClaimedPurgeResult

// FenceBlockedError aliases the retirement/store subpackage type of the same name.
type FenceBlockedError = retirementstore.FenceBlockedError

// FenceOptions aliases the retirement/store subpackage type of the same name.
type FenceOptions = retirementstore.FenceOptions

// FenceRepoBudget aliases the retirement/store subpackage type of the same name.
type FenceRepoBudget = retirementstore.FenceRepoBudget

// FenceRequest aliases the retirement/store subpackage type of the same name.
type FenceRequest = retirementstore.FenceRequest

// FenceResult aliases the retirement/store subpackage type of the same name.
type FenceResult = retirementstore.FenceResult

// FenceRetirement aliases the retirement/store subpackage type of the same name.
type FenceRetirement = retirementstore.FenceRetirement

// GoEvidenceFencer aliases the retirement/store subpackage type of the same name.
type GoEvidenceFencer = retirementstore.GoEvidenceFencer

// GraphRetractKeys aliases the retirement/store subpackage type of the same name.
type GraphRetractKeys = retirementstore.GraphRetractKeys

// PageRetirement aliases the retirement/store subpackage type of the same name.
type PageRetirement = retirementstore.PageRetirement

// PurgeBlocked aliases the retirement/store subpackage type of the same name.
type PurgeBlocked = retirementstore.PurgeBlocked

// PurgeOptions aliases the retirement/store subpackage type of the same name.
type PurgeOptions = retirementstore.PurgeOptions

// PurgeRequest aliases the retirement/store subpackage type of the same name.
type PurgeRequest = retirementstore.PurgeRequest

// PurgeResult aliases the retirement/store subpackage type of the same name.
type PurgeResult = retirementstore.PurgeResult

// RetirementBarrierStore aliases the retirement/store subpackage type of the same name.
type RetirementBarrierStore = retirementstore.RetirementBarrierStore

// RetirementFencer aliases the retirement/store subpackage type of the same name.
type RetirementFencer = retirementstore.RetirementFencer

// RetirementPreview aliases the retirement/store subpackage type of the same name.
type RetirementPreview = retirementstore.RetirementPreview

// RetirementPurger aliases the retirement/store subpackage type of the same name.
type RetirementPurger = retirementstore.RetirementPurger

// RetirementRecord aliases the retirement/store subpackage type of the same name.
type RetirementRecord = retirementstore.RetirementRecord

// RetirementRequest aliases the retirement/store subpackage type of the same name.
type RetirementRequest = retirementstore.RetirementRequest

// RetirementStore aliases the retirement/store subpackage type of the same name.
type RetirementStore = retirementstore.RetirementStore

// ScopeQuiesceCounts aliases the retirement/store subpackage type of the same name.
type ScopeQuiesceCounts = retirementstore.ScopeQuiesceCounts

// DefaultPurgeTxTimeout aliases the retirement/store subpackage const of the same name.
const DefaultPurgeTxTimeout = retirementstore.DefaultPurgeTxTimeout

// FenceReasonClaimFenceBusy aliases the retirement/store subpackage const of the same name.
const FenceReasonClaimFenceBusy = retirementstore.FenceReasonClaimFenceBusy

// FenceReasonInflightReducers aliases the retirement/store subpackage const of the same name.
const FenceReasonInflightReducers = retirementstore.FenceReasonInflightReducers

// FenceReasonLockTimeout aliases the retirement/store subpackage const of the same name.
const FenceReasonLockTimeout = retirementstore.FenceReasonLockTimeout

// FenceReasonProjectorLeaseLive aliases the retirement/store subpackage const of the same name.
const FenceReasonProjectorLeaseLive = retirementstore.FenceReasonProjectorLeaseLive

// FenceReasonRequestTooLarge aliases the retirement/store subpackage const of the same name.
const FenceReasonRequestTooLarge = retirementstore.FenceReasonRequestTooLarge

// PurgeMaxRepositories aliases the retirement/store subpackage const of the same name.
const PurgeMaxRepositories = retirementstore.PurgeMaxRepositories

// PurgeReasonDeriveLockBusy aliases the retirement/store subpackage const of the same name.
const PurgeReasonDeriveLockBusy = retirementstore.PurgeReasonDeriveLockBusy

// PurgeReasonGenerationCapExceeded aliases the retirement/store subpackage const of the same name.
const PurgeReasonGenerationCapExceeded = retirementstore.PurgeReasonGenerationCapExceeded

// PurgeReasonScopeLockBusy aliases the retirement/store subpackage const of the same name.
const PurgeReasonScopeLockBusy = retirementstore.PurgeReasonScopeLockBusy

// PurgeReasonTerminalNotReached aliases the retirement/store subpackage const of the same name.
const PurgeReasonTerminalNotReached = retirementstore.PurgeReasonTerminalNotReached

// RetirementFenceMaxGenerations aliases the retirement/store subpackage const of the same name.
const RetirementFenceMaxGenerations = retirementstore.RetirementFenceMaxGenerations

// RetirementFenceMaxReducerRows aliases the retirement/store subpackage const of the same name.
const RetirementFenceMaxReducerRows = retirementstore.RetirementFenceMaxReducerRows

// RetirementFenceMaxRepositories aliases the retirement/store subpackage const of the same name.
const RetirementFenceMaxRepositories = retirementstore.RetirementFenceMaxRepositories

// RetirementPhaseBarrier aliases the retirement/store subpackage const of the same name.
const RetirementPhaseBarrier = retirementstore.RetirementPhaseBarrier

// RetirementPhaseCensus aliases the retirement/store subpackage const of the same name.
const RetirementPhaseCensus = retirementstore.RetirementPhaseCensus

// RetirementPhaseDone aliases the retirement/store subpackage const of the same name.
const RetirementPhaseDone = retirementstore.RetirementPhaseDone

// RetirementPhaseFenced aliases the retirement/store subpackage const of the same name.
const RetirementPhaseFenced = retirementstore.RetirementPhaseFenced

// RetirementPhaseFinalize aliases the retirement/store subpackage const of the same name.
const RetirementPhaseFinalize = retirementstore.RetirementPhaseFinalize

// RetirementPhaseGraphRetract aliases the retirement/store subpackage const of the same name.
const RetirementPhaseGraphRetract = retirementstore.RetirementPhaseGraphRetract

// RetirementPhasePurge aliases the retirement/store subpackage const of the same name.
const RetirementPhasePurge = retirementstore.RetirementPhasePurge

// RetirementPhaseQuiesce aliases the retirement/store subpackage const of the same name.
const RetirementPhaseQuiesce = retirementstore.RetirementPhaseQuiesce

// RetirementReasonOperatorRetired aliases the retirement/store subpackage const of the same name.
const RetirementReasonOperatorRetired = retirementstore.RetirementReasonOperatorRetired

// RetirementStateBlocked aliases the retirement/store subpackage const of the same name.
const RetirementStateBlocked = retirementstore.RetirementStateBlocked

// RetirementStateComplete aliases the retirement/store subpackage const of the same name.
const RetirementStateComplete = retirementstore.RetirementStateComplete

// RetirementStateFailed aliases the retirement/store subpackage const of the same name.
const RetirementStateFailed = retirementstore.RetirementStateFailed

// RetirementStatePending aliases the retirement/store subpackage const of the same name.
const RetirementStatePending = retirementstore.RetirementStatePending

// RetirementStateRepairingGraph aliases the retirement/store subpackage const of the same name.
const RetirementStateRepairingGraph = retirementstore.RetirementStateRepairingGraph

// RetirementStateRunning aliases the retirement/store subpackage const of the same name.
const RetirementStateRunning = retirementstore.RetirementStateRunning

// ErrRetirementAlreadyOpen aliases the retirement/store subpackage var of the same name.
var ErrRetirementAlreadyOpen = retirementstore.ErrRetirementAlreadyOpen

// ErrRetirementMarkUnresolved aliases the retirement/store subpackage var of the same name.
var ErrRetirementMarkUnresolved = retirementstore.ErrRetirementMarkUnresolved

// ErrRetirementNoOpenTombstone aliases the retirement/store subpackage var of the same name.
var ErrRetirementNoOpenTombstone = retirementstore.ErrRetirementNoOpenTombstone

// ErrRetirementTombstoneNotFenced aliases the retirement/store subpackage var of the same name.
var ErrRetirementTombstoneNotFenced = retirementstore.ErrRetirementTombstoneNotFenced

// CaptureGraphRetractKeys aliases the retirement/store subpackage var of the same name.
var CaptureGraphRetractKeys = retirementstore.CaptureGraphRetractKeys

// NewRetirementBarrierStore aliases the retirement/store subpackage var of the same name.
var NewRetirementBarrierStore = retirementstore.NewRetirementBarrierStore

// NewRetirementFencer aliases the retirement/store subpackage var of the same name.
var NewRetirementFencer = retirementstore.NewRetirementFencer

// NewRetirementPurger aliases the retirement/store subpackage var of the same name.
var NewRetirementPurger = retirementstore.NewRetirementPurger

// NewRetirementStore aliases the retirement/store subpackage var of the same name.
var NewRetirementStore = retirementstore.NewRetirementStore

// ReadGraphRetractKeys aliases the retirement/store subpackage var of the same name.
var ReadGraphRetractKeys = retirementstore.ReadGraphRetractKeys

// ReassertScopesQuiesced aliases the retirement/store subpackage var of the same name.
var ReassertScopesQuiesced = retirementstore.ReassertScopesQuiesced

// StoreGraphRetractKeys aliases the retirement/store subpackage var of the same name.
var StoreGraphRetractKeys = retirementstore.StoreGraphRetractKeys

// scanSingleCount scans one count row for the given scopes. Retained for
// root-package tests; production retirement code uses pgshared directly.
var scanSingleCount = pgshared.ScanSingleCount
