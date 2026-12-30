// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// Compatibility aliases for the supply fanout subpackage. Existing callers
// keep using the root package surface until a later repoint moves them
// to the subpackage import directly.

var supplyChainImpactOwnerScopeIDExpr = pgshared.SupplyChainImpactOwnerScopeIDExpr

// AssetDirtyTriggerConsumerBatchReport aliases fanout.AssetDirtyTriggerConsumerBatchReport.
type AssetDirtyTriggerConsumerBatchReport = fanout.AssetDirtyTriggerConsumerBatchReport

// AssetDirtyTriggerQueue aliases fanout.AssetDirtyTriggerQueue.
type AssetDirtyTriggerQueue = fanout.AssetDirtyTriggerQueue

// AssetDirtyTriggerReopener aliases fanout.AssetDirtyTriggerReopener.
type AssetDirtyTriggerReopener = fanout.AssetDirtyTriggerReopener

// SupplyChainImpactAssetDirtyTriggerConsumer aliases fanout.SupplyChainImpactAssetDirtyTriggerConsumer.
type SupplyChainImpactAssetDirtyTriggerConsumer = fanout.SupplyChainImpactAssetDirtyTriggerConsumer

// SupplyChainImpactAssetDirtyTriggerStore aliases fanout.SupplyChainImpactAssetDirtyTriggerStore.
type SupplyChainImpactAssetDirtyTriggerStore = fanout.SupplyChainImpactAssetDirtyTriggerStore

// SupplyChainImpactSupportsDrainTruncatedError aliases fanout.SupplyChainImpactSupportsDrainTruncatedError.
type SupplyChainImpactSupportsDrainTruncatedError = fanout.SupplyChainImpactSupportsDrainTruncatedError

// SupplyChainImpactFanOutStore aliases fanout.SupplyChainImpactFanOutStore.
type SupplyChainImpactFanOutStore = fanout.SupplyChainImpactFanOutStore

// HolderLookupExceedsTokenBytes aliases the leaf declaration of the same name.
var HolderLookupExceedsTokenBytes = fanout.HolderLookupExceedsTokenBytes

// HolderMemberTokens aliases the leaf declaration of the same name.
var HolderMemberTokens = fanout.HolderMemberTokens

// ApplyHolderMassProbeSettings aliases the leaf declaration of the same name.
var ApplyHolderMassProbeSettings = fanout.ApplyHolderMassProbeSettings

// ReopenSupplyChainImpactHolderInTransaction aliases the leaf declaration of the same name.
var ReopenSupplyChainImpactHolderInTransaction = fanout.ReopenSupplyChainImpactHolderInTransaction

// NewSupplyChainImpactAssetDirtyTriggerStore aliases the leaf declaration of the same name.
var NewSupplyChainImpactAssetDirtyTriggerStore = fanout.NewSupplyChainImpactAssetDirtyTriggerStore

// FindSupplyChainImpactHolderKeyRangeQuery aliases the leaf declaration of the same name.
var FindSupplyChainImpactHolderKeyRangeQuery = fanout.FindSupplyChainImpactHolderKeyRangeQuery

// FindSupplyChainImpactHolderOpenKeyRangeQuery aliases the leaf declaration of the same name.
var FindSupplyChainImpactHolderOpenKeyRangeQuery = fanout.FindSupplyChainImpactHolderOpenKeyRangeQuery

// HolderMassProbeQuery aliases the leaf declaration of the same name.
var HolderMassProbeQuery = fanout.HolderMassProbeQuery

// HolderRoutingMassQuery aliases the leaf declaration of the same name.
var HolderRoutingMassQuery = fanout.HolderRoutingMassQuery

// FindSupplyChainImpactHoldersQuery aliases the leaf declaration of the same name.
const FindSupplyChainImpactHoldersQuery = fanout.FindSupplyChainImpactHoldersQuery

// HolderKeyRangePlanCacheMode aliases the leaf declaration of the same name.
const HolderKeyRangePlanCacheMode = fanout.HolderKeyRangePlanCacheMode

// HolderMemberTokenMaxBytes aliases the leaf declaration of the same name.
const HolderMemberTokenMaxBytes = fanout.HolderMemberTokenMaxBytes

// SupplyChainImpactSupportsContractVersion aliases the leaf declaration of the same name.
const SupplyChainImpactSupportsContractVersion = fanout.SupplyChainImpactSupportsContractVersion

const stage2b1BackfillPayloadKey = contractsupply.PayloadKeyStage2B1Backfill

type supplyChainImpactSupportsArm = fanout.SupplyChainImpactSupportsArm

type supplyChainImpactSupportsDrain = fanout.SupplyChainImpactSupportsDrain

type supplyChainImpactSupportsDrainStats = fanout.SupplyChainImpactSupportsDrainStats

type supplyChainImpactSupportsCallTracker = fanout.SupplyChainImpactSupportsCallTracker

var newSupplyChainImpactSupportsCallTracker = fanout.NewSupplyChainImpactSupportsCallTracker

var newSupplyChainImpactSupportsDrain = fanout.NewSupplyChainImpactSupportsDrain

var recordSupplyChainImpactSupportsDrain = fanout.RecordSupplyChainImpactSupportsDrain

var errSupplyChainImpactSupportsCallBudgetTruncated = fanout.ErrSupplyChainImpactSupportsCallBudgetTruncated

const supplyChainImpactSupportsSampleDrain = fanout.SupplyChainImpactSupportsSampleDrain

const supplyChainImpactSupportsSampleCall = fanout.SupplyChainImpactSupportsSampleCall

const supplyChainImpactSupportsPackageIndexPredicate = fanout.SupplyChainImpactSupportsPackageIndexPredicate

const supplyChainImpactSupportsRepositoryIndexPredicate = fanout.SupplyChainImpactSupportsRepositoryIndexPredicate

type supplyChainImpactSupportColumn = fanout.SupplyChainImpactSupportColumn

var supplyChainImpactSupportColumns = fanout.SupplyChainImpactSupportColumns

var supplyChainImpactSupportFillOnlyColumns = fanout.SupplyChainImpactSupportFillOnlyColumns

var supplyChainImpactSupportRowsSelectSQLWith = fanout.SupplyChainImpactSupportRowsSelectSQLWith

var supplyChainImpactSupportsSelectSQL = fanout.SupplyChainImpactSupportsSelectSQL

var supplyChainImpactSupportsSelectSQLWith = fanout.SupplyChainImpactSupportsSelectSQLWith

var upsertSupplyChainImpactSupportRowsSQL = fanout.UpsertSupplyChainImpactSupportRowsSQL

var supplyChainImpactUpsertSupportsStatementGuarded = fanout.SupplyChainImpactUpsertSupportsStatementGuarded

var supplyChainImpactUpsertSupportsStatementWith = fanout.SupplyChainImpactUpsertSupportsStatementWith

var supplyChainImpactSupportsPageQuery = fanout.SupplyChainImpactSupportsPageQuery

const supplyChainImpactSupportsCallBudgetEnv = fanout.SupplyChainImpactSupportsCallBudgetEnv

const supplyChainImpactSupportsCallDefaultMaxActiveRows = fanout.SupplyChainImpactSupportsCallDefaultMaxActiveRows

const supplyChainImpactSupportsDrainDefaultMaxActiveRows = fanout.SupplyChainImpactSupportsDrainDefaultMaxActiveRows

var supplyChainImpactSupportsContractHashOf = fanout.SupplyChainImpactSupportsContractHashOf

var supplyChainImpactSupportsContractPins = fanout.SupplyChainImpactSupportsContractPins

var supplyChainImpactSupportsContractStatements = fanout.SupplyChainImpactSupportsContractStatements

var fanOutMergedStampSQL = fanout.FanOutMergedStampSQL

var fanOutQueuedRowCoversSQL = fanout.FanOutQueuedRowCoversSQL

var fanOutStampAbsentSQL = fanout.FanOutStampAbsentSQL

var fanOutStampCoversSQL = fanout.FanOutStampCoversSQL

var fanOutStampUnboundedSQL = fanout.FanOutStampUnboundedSQL

const fanOutStampSQL = fanout.FanOutStampSQL

var findQueuedSupplyChainImpactHoldersQuery = fanout.FindQueuedSupplyChainImpactHoldersQuery

const holderMemberTokenAlphabet = fanout.HolderMemberTokenAlphabet

var classifyHolderReopen = fanout.ClassifyHolderReopen

const markSupplyChainImpactFanOutOwedQuery = fanout.MarkSupplyChainImpactFanOutOwedQuery

var recordSupplyChainImpactFanOutStateQuery = fanout.RecordSupplyChainImpactFanOutStateQuery

const reopenShadowedSQL = fanout.ReopenShadowedSQL

var reopenSupplyChainImpactHolderQuery = fanout.ReopenSupplyChainImpactHolderQuery

const reopenSupplyChainImpactSetsFlag = fanout.ReopenSupplyChainImpactSetsFlag

const reopenSupplyChainImpactToPending = fanout.ReopenSupplyChainImpactToPending

var reopenRank = fanout.ReopenRank

const setHolderKeyRangePlanModeQuery = fanout.SetHolderKeyRangePlanModeQuery

const setHolderKeyRangeSnapshotQuery = fanout.SetHolderKeyRangeSnapshotQuery

const claimSupplyChainImpactFirstSeenQuery = fanout.ClaimSupplyChainImpactFirstSeenQuery

const resolveSupplyChainImpactFirstSeenQuery = fanout.ResolveSupplyChainImpactFirstSeenQuery

const supplyChainImpactFirstSeenInlineKeyMaxBytes = fanout.SupplyChainImpactFirstSeenInlineKeyMaxBytes

var supplyChainImpactFirstSeenStorageKey = fanout.SupplyChainImpactFirstSeenStorageKey

type supplyChainImpactOwedRecorder = fanout.SupplyChainImpactOwedRecorder

const supplyChainImpactFanOutReadTimeout = pgshared.FanOutReadTimeout

const setSupplyChainImpactFanOutReadTimeoutQuery = pgshared.SetFanOutReadTimeoutQuery

var upsertSupplyChainImpactSupportsSQL = fanout.UpsertSupplyChainImpactSupportsSQL

var fanOutChangeArgs = fanout.FanOutChangeArgs

var supplyChainImpactSupportsCallBudget = fanout.SupplyChainImpactSupportsCallBudget

var supplyChainImpactUpsertSupportsStatement = fanout.SupplyChainImpactUpsertSupportsStatement

var supplyChainImpactSupportsProjectionSQL = fanout.SupplyChainImpactSupportsProjectionSQL

// CountAssetDirtyTriggers aliases the leaf declaration of the same name.
var CountAssetDirtyTriggers = fanout.CountAssetDirtyTriggers

// ClaimAssetDirtyTriggers aliases the leaf declaration of the same name.
var ClaimAssetDirtyTriggers = fanout.ClaimAssetDirtyTriggers

// ReleaseAssetDirtyTriggerClaim aliases the leaf declaration of the same name.
var ReleaseAssetDirtyTriggerClaim = fanout.ReleaseAssetDirtyTriggerClaim

// BackoffAssetDirtyTriggerClaim aliases the leaf declaration of the same name.
var BackoffAssetDirtyTriggerClaim = fanout.BackoffAssetDirtyTriggerClaim

// SupplyChainImpactFirstSeenStorageKey aliases the leaf declaration of the same name.
var SupplyChainImpactFirstSeenStorageKey = fanout.SupplyChainImpactFirstSeenStorageKey

// EnqueueAssetDirtyTriggers aliases the leaf declaration of the same name.
var EnqueueAssetDirtyTriggers = fanout.EnqueueAssetDirtyTriggers

// ListAssetDirtyTriggers aliases the leaf declaration of the same name.
var ListAssetDirtyTriggers = fanout.ListAssetDirtyTriggers

// CompleteAssetDirtyTrigger aliases the leaf declaration of the same name.
var CompleteAssetDirtyTrigger = fanout.CompleteAssetDirtyTrigger

// CompleteClaimedAssetDirtyTrigger aliases the leaf declaration of the same name.
var CompleteClaimedAssetDirtyTrigger = fanout.CompleteClaimedAssetDirtyTrigger

// SupplyChainImpactSupportsCallBudget aliases the leaf declaration of the same name.
var SupplyChainImpactSupportsCallBudget = fanout.SupplyChainImpactSupportsCallBudget

// NewSupplyChainImpactSupportsCallTracker aliases the leaf declaration of the same name.
var NewSupplyChainImpactSupportsCallTracker = fanout.NewSupplyChainImpactSupportsCallTracker

// SupplyChainImpactSupportsContractStatements aliases the leaf declaration of the same name.
var SupplyChainImpactSupportsContractStatements = fanout.SupplyChainImpactSupportsContractStatements

// SupplyChainImpactSupportsContractHashOf aliases the leaf declaration of the same name.
var SupplyChainImpactSupportsContractHashOf = fanout.SupplyChainImpactSupportsContractHashOf

// SupplyChainImpactSupportsSelectSQL aliases the leaf declaration of the same name.
var SupplyChainImpactSupportsSelectSQL = fanout.SupplyChainImpactSupportsSelectSQL

// SupplyChainImpactSupportsSelectSQLWith aliases the leaf declaration of the same name.
var SupplyChainImpactSupportsSelectSQLWith = fanout.SupplyChainImpactSupportsSelectSQLWith

// SupplyChainImpactSupportsProjectionSQL aliases the leaf declaration of the same name.
var SupplyChainImpactSupportsProjectionSQL = fanout.SupplyChainImpactSupportsProjectionSQL

// SupplyChainImpactUpsertSupportsStatement aliases the leaf declaration of the same name.
var SupplyChainImpactUpsertSupportsStatement = fanout.SupplyChainImpactUpsertSupportsStatement

// SupplyChainImpactUpsertSupportsStatementWith aliases the leaf declaration of the same name.
var SupplyChainImpactUpsertSupportsStatementWith = fanout.SupplyChainImpactUpsertSupportsStatementWith

// SupplyChainImpactUpsertSupportsStatementGuarded aliases the leaf declaration of the same name.
var SupplyChainImpactUpsertSupportsStatementGuarded = fanout.SupplyChainImpactUpsertSupportsStatementGuarded

// SupplyChainImpactSupportRowsSelectSQLWith aliases the leaf declaration of the same name.
var SupplyChainImpactSupportRowsSelectSQLWith = fanout.SupplyChainImpactSupportRowsSelectSQLWith

// SortedScopes aliases the leaf declaration of the same name.
var SortedScopes = fanout.SortedScopes

// FanOutStampAbsentSQL aliases the leaf declaration of the same name.
var FanOutStampAbsentSQL = fanout.FanOutStampAbsentSQL

// FanOutStampUnboundedSQL aliases the leaf declaration of the same name.
var FanOutStampUnboundedSQL = fanout.FanOutStampUnboundedSQL

// FanOutStampCoversSQL aliases the leaf declaration of the same name.
var FanOutStampCoversSQL = fanout.FanOutStampCoversSQL

// FanOutQueuedRowCoversSQL aliases the leaf declaration of the same name.
var FanOutQueuedRowCoversSQL = fanout.FanOutQueuedRowCoversSQL

// FanOutChangeArgs aliases the leaf declaration of the same name.
var FanOutChangeArgs = fanout.FanOutChangeArgs

// ClassifyHolderReopen aliases the leaf declaration of the same name.
var ClassifyHolderReopen = fanout.ClassifyHolderReopen

// ReopenRank aliases the leaf declaration of the same name.
var ReopenRank = fanout.ReopenRank

// FanOutMergedStampSQL aliases the leaf declaration of the same name.
var FanOutMergedStampSQL = fanout.FanOutMergedStampSQL

// SupplyChainImpactSupportsPageQuery aliases the leaf declaration of the same name.
var SupplyChainImpactSupportsPageQuery = fanout.SupplyChainImpactSupportsPageQuery

// NewSupplyChainImpactSupportsDrain aliases the leaf declaration of the same name.
var NewSupplyChainImpactSupportsDrain = fanout.NewSupplyChainImpactSupportsDrain

// RecordSupplyChainImpactSupportsDrain aliases the leaf declaration of the same name.
var RecordSupplyChainImpactSupportsDrain = fanout.RecordSupplyChainImpactSupportsDrain
