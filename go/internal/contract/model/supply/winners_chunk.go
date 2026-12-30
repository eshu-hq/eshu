// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"context"
)

import (
	"time"
)

// WinnersChunkTruncatedByIdentifiers means the post-expansion
// identifier bound stopped admission.
const WinnersChunkTruncatedByIdentifiers = "identifiers"

// WinnersChunkTruncatedByScannedCopies means the scanned-copies budget
// stopped admission.
const WinnersChunkTruncatedByScannedCopies = "scanned_copies"

// WinnersChunkTruncatedByBoth means the identifier set passed the
// identifier bound and the budgeted prefix then spent the
// scanned-copies budget too.
const WinnersChunkTruncatedByBoth = "identifiers+scanned_copies"

// WinnersProbeVariantFallback means the tick probed with the shipped
// payload-expression text: the key-presence fill marker was incomplete,
// so the tick ran the pre-marker fallback that is correct on
// unfilled rows.
const WinnersProbeVariantFallback = "fallback"

// WinnersProbeVariantTop1 means the tick probed with the marker-gated
// TOP-1 text over the covering winner index: narrow ranking rows,
// index-only, no heap fetch per copy.
const WinnersProbeVariantTop1 = "top1"

// WinnersChunkTruncatedByScannedVolume means the first admitted
// identifier alone held more pre-filter copies than the scanned-volume
// escape threshold (#11442): the tick admitted nothing on the keyed
// path and handed the table to the bounded full sweep. It reaches a
// result only on the prefold tick that defers the sweep start; a tick
// that starts the sweep reports the sweep's own result instead.
const WinnersChunkTruncatedByScannedVolume = "scanned_volume"

// WinnersTriggerCaptured is the dirty-log marks one keyed tick consumed
// (dirty_version sums since #10827: one consumed row counts every mark it
// collapsed), by the capture sources a database trigger owns (#9805). It is
// a plain struct so a resweep result stays comparable.
type WinnersTriggerCaptured struct {
	Activation int64
	Operator   int64
	Scanner    int64
}

// SupplyChainImpactWinnersResweep is what one resweep did. Inserted, Updated and
// Deleted are the rows it wrote a version for; Unchanged is the count of current
// winners it compared and skipped.
type SupplyChainImpactWinnersResweep struct {
	Inserted  int64
	Updated   int64
	Deleted   int64
	Unchanged int64
	// PreviousWatermark is the watermark the resweep replaced. It is the zero
	// time when the table had never been swept.
	PreviousWatermark time.Time
	// Skipped is true when another resweep was in flight, so this one wrote
	// nothing, stamped nothing and left the watermark to that resweep.
	Skipped bool
	// ContractCurrent is true on a Skipped guarded full that found, under the
	// resweep lock, a stored contract version at or above this binary's
	// (#11117): another instance already committed the full this one wanted.
	ContractCurrent bool
	// StoodDown is true on a Skipped keyed tick or supports-ready full that
	// found, under the resweep lock, a stored contract version above this
	// binary's (#11117, #10880 PR-C1): a newer binary's full committed after
	// this tick's decision read, so it wrote nothing.
	StoodDown bool
	// SupportsNotReady is true when the tick ran nothing because the supports
	// table the maintainer reads is not ready (#10880 PR-C1): no lease claim, no
	// write, the watermark untouched.
	SupportsNotReady bool
	// Path is the path that ran: telemetry.SupplyChainImpactWinnersPathFull or
	// ...PathKeyed. It is empty for a result from a rebuilder that predates the
	// keyed resweep (#9805), which the maintainer reads as full.
	Path string
	// FullSweepReason is the start reason of the bounded full sweep whose
	// final stamp this result reports (#11119: contract_version,
	// no_watermark, supports_ready, keyed_cap or scanned_volume). A sweep can start on one
	// route and finish on another, so the full-resweep counter is labelled
	// by this reason when it is set. It is empty on every other result.
	FullSweepReason string
	// Identifiers is the number of dirty-log marks (dirty_version sums, #10827)
	// a keyed tick consumed, or the full resweep drained (#11117: staged rows
	// count one mark each), and Keys the number of canonical keys a keyed tick
	// recomputed, zero on the full path.
	Identifiers int64
	Keys        int64
	// TriggerCaptured is the consumed dirty-log marks (version sums, #10827)
	// by the capture sources
	// whose owner is a database trigger (activation, operator, scanner). A
	// trigger cannot emit a Go metric, so the maintainer counts them when it
	// consumes them. fact_upsert and fact_retract are counted by their writers
	// once the writer's transaction commits, and audit by the audit, so none of them is here.
	TriggerCaptured WinnersTriggerCaptured
	// Bounded is true when a keyed tick stopped at the chunk bound
	// (post-expansion identifiers per transaction, #9805, or the
	// scanned-copies budget, Dec 6(ii)) with dirty-log rows still queued, or
	// when a bounded full sweep finished with rows still queued (the next
	// tick then runs at once). A
	// bounded tick commits the chunk it recomputed and stamps the horizon
	// over the rows it leaves queued (#10706), so the gauge still advances
	// on it. Remaining is the dirty-log depth the tick left;
	// ChunkIdentifiers the post-expansion identifiers this tick probed,
	// ChunkKeptRows the kept facts the probe built for them, and
	// ChunkScannedCopies the pre-filter index tuples the probe consumed
	// before the eligibility build kept the live ones (#11308, redefined
	// unit #11120: no heap fetch per copy under TOP-1, where the count
	// reaches the tick result from the persisted narrow table exactly as
	// before). ChunkTruncatedBy names which bound stopped admission (""
	// on a drained tick). All six are zero on the full path, except
	// Remaining, which a full resweep sets to the marks that committed
	// after its drain (#11117). RemainingUpperBound is true when Remaining
	// is an upper bound: its staging part passed the exact-count cap and
	// is the visible seq span (#11129). Bounded and the stamp never
	// depend on it.
	Bounded             bool
	Remaining           int64
	RemainingUpperBound bool
	ChunkIdentifiers    int64
	ChunkKeptRows       int64
	ChunkScannedCopies  int64
	ChunkTruncatedBy    string
	// ProbeVariant names which narrow probe the keyed tick ran
	// (WinnersProbeVariantTop1 or WinnersProbeVariantFallback, #11120), so
	// the tick's span and log line distinguish TOP-1 active from pre-marker
	// fallback active. Empty on the full path and on results from
	// rebuilders that predate the variant.
	ProbeVariant string
	// ScopeRemainderConverted is the dirty-log fact rows a keyed tick wrote
	// when it converted the unapplied remainder of a partly applied scope
	// row (#11145). Each keeps the scope row's capture time, so the
	// watermark holds under that scope mark while any is queued.
	ScopeRemainderConverted int64
	// SettleSkippedNotInChunk counts admitted dirty-log rows the applied
	// drain left queued because the chunk did not apply them (#9975 drain
	// discriminator): the bounded-tick remainder the next tick re-admits.
	// A rising share of the admitted window here with a flat watermark
	// means the chunk bound, not the version recheck, holds the drain.
	SettleSkippedNotInChunk int64
	// SettleSkippedVersionMismatch counts admitted dirty-log rows the
	// applied drain left queued inside the chunk (#9975 drain
	// discriminator): their dirty_version moved after admission, so the
	// version recheck kept them. The tick's own scope-remainder convert is
	// the only in-tick log writer that can move them. A rising count here
	// with a rising scope_remainder_converted rate names convert self-bump
	// as the suppressor.
	SettleSkippedVersionMismatch int64
	// ScopePairsExpanded, ScopePairsDeferred and ScopeRowsExpanded report
	// the keyed tick's budgeted scope expansion (#11836): the admitted
	// (scope, generation) pairs it expanded (empty ones included), the
	// pairs it left queued because the supports-row budget was spent, and
	// the supports rows the expanded pairs held. A deferred pair keeps its
	// dirty-log row, so the watermark stays under it and the tick reports
	// Bounded. All three are zero on the full path.
	ScopePairsExpanded int64
	ScopePairsDeferred int64
	ScopeRowsExpanded  int64
	// Watermark is the watermark the tick committed: the DB-clock tick stamp
	// on a drained tick, the horizon over the remainder on a bounded one, the
	// DB clock capped under the residual marks on a full resweep (#11117),
	// resolved against the previous watermark so it never regresses. It is
	// the value the maintainer feeds the age gauge. It is zero when the tick
	// skipped or ran on a rebuilder that predates it, and the maintainer
	// falls back to its own clock then.
	Watermark time.Time
	// ShardID and ShardCount identify the hash shard when the maintainer runs
	// in sharded mode (ShardCount == 16, #11940). Both are zero in single-shard
	// K=1 mode.
	ShardID    int
	ShardCount int
}

// SupplyChainImpactWinnersContract is the winners contract a committed full
// resweep recorded with the watermark, beside the contract this binary runs
// (#11117). The version names the rebuild and keyed statements' semantics; the
// hash is the digest of their rendered text, pinned to the version by a test.
type SupplyChainImpactWinnersContract struct {
	// Present is false when the watermark row does not exist: no resweep has
	// ever committed.
	Present bool
	// HasVersion is false when the row exists but no full recorded a contract
	// (a NULL version: a pre-#11117 binary, or a rollback runbook reset).
	HasVersion bool
	// StoredVersion and StoredHash are what the last committed full recorded.
	StoredVersion int64
	StoredHash    string
	// BinaryVersion and BinaryHash are this binary's contract.
	BinaryVersion int64
	BinaryHash    string
}

// SupplyChainImpactWinnersDirtyStats is the dirty log's depth and the age of
// its oldest row, sampled every tick. Depth unions the log and the staging
// queue (#10837 direction C); StagingDepth and StagingOldestAge carry the
// staging queue's own backlog for its gauges. StagingDepthUpperBound is true
// when StagingDepth, and so Depth, is an upper bound: the staging backlog
// passed the reader's exact-count cap and the reader reported the visible
// seq span instead of walking the whole queue (#11129). The ages stay exact.
// ScopeMarks is the scope rows queued in the log itself (staged scope rows
// not yet collapsed are not in it): the backlog the keyed tick's scope
// budget drains (#11836).
type SupplyChainImpactWinnersDirtyStats struct {
	Depth                  int64
	OldestAge              time.Duration
	StagingDepth           int64
	StagingOldestAge       time.Duration
	StagingDepthUpperBound bool
	ScopeMarks             int64
}

// WinnersDirtyIdentifier names one canonical key of the winners read model by
// the five columns every candidate fact of that key shares: the package triple
// (package id, repository id, subject digest), the key's first component C0
// (CVE id, else advisory id, else empty) and the advisory id. They are the
// fields the keyed probe of the keyed winners index matches.
type WinnersDirtyIdentifier struct {
	PackageID     string
	RepositoryID  string
	SubjectDigest string
	C0            string
	AdvisoryID    string
}

// SupplyChainImpactWinnersContractStore reads the persisted winners contract
// and runs the full resweep only while that contract is behind this binary's.
// Implemented by supplywinners.SupplyChainImpactWinnersStore.
type SupplyChainImpactWinnersContractStore interface {
	// WinnersContract reads the stored contract and reports this binary's.
	WinnersContract(ctx context.Context) (SupplyChainImpactWinnersContract, error)
	// ResweepWinnersUnlessCurrent runs the full resweep, recording this
	// binary's contract in its transaction, unless the stored version, read
	// under the resweep lock, is already at or above this binary's. Then it
	// writes nothing and returns Skipped with ContractCurrent set.
	ResweepWinnersUnlessCurrent(ctx context.Context) (SupplyChainImpactWinnersResweep, error)
	// ResweepWinnersUnlessNewer runs the full resweep, recording this binary's
	// contract in its transaction, unless the stored version, read under the
	// resweep lock, is above this binary's. Then it writes nothing and returns
	// Skipped with StoodDown set. A current contract still runs: the
	// supports-ready full (#10880 PR-C1) rebuilds the same contract from the
	// supports table.
	ResweepWinnersUnlessNewer(ctx context.Context) (SupplyChainImpactWinnersResweep, error)
}

// SupplyChainImpactWinnersDirtyLogReader reads the dirty log's depth and age.
type SupplyChainImpactWinnersDirtyLogReader interface {
	DirtyLogStats(ctx context.Context) (SupplyChainImpactWinnersDirtyStats, error)
}

// SupplyChainImpactWinnersShardedKeyedRebuilder reconciles one hash-partitioned
// shard (shardID in 0..shardCount-1) of the dirty log and canonical winners
// under its own per-shard advisory lock (#11940). Implemented by
// supplywinners.SupplyChainImpactWinnersStore.
type SupplyChainImpactWinnersShardedKeyedRebuilder interface {
	ResweepWinnersKeyedShard(ctx context.Context, shardID, shardCount int) (SupplyChainImpactWinnersResweep, error)
}

// SupplyChainImpactWinnersKeyedRebuilder recomputes only the keys the dirty log
// names and stamps the watermark. The result carries Path "keyed", or "full"
// when the cap sent it to the bounded full sweep and the sweep finished. The tick stamp is sourced from
// the DB clock inside the tick transaction (#10706), never from the caller,
// so no stamp is passed in; the result reports the watermark the tick
// committed.
type SupplyChainImpactWinnersKeyedRebuilder interface {
	ResweepWinnersKeyed(ctx context.Context) (SupplyChainImpactWinnersResweep, error)
}

// SupplyChainImpactWinnersCapturer is the optional surface a write transaction
// offers for appending dirty-log identifiers in the transaction that writes the
// findings. supplywinners.SupplyChainImpactBeginner's transaction implements it. A
// transaction without it captures nothing, which is only valid in a test: the
// audit repairs a missed capture in production.
type SupplyChainImpactWinnersCapturer interface {
	// CaptureWinnersDirtyFacts appends one fact-kind dirty-log row per
	// identifier and returns the rows appended. The implementation also counts
	// them under source fact_upsert, once the transaction commits.
	CaptureWinnersDirtyFacts(ctx context.Context, identifiers []WinnersDirtyIdentifier) (int64, error)
	// RecordWinnersCapture counts rows another statement of this writer
	// appended (the retract statement's own log insert) under source, once the
	// transaction commits. A rollback discards the count.
	RecordWinnersCapture(ctx context.Context, source string, rows int64)
}

// SupplyChainImpactWinnersWatermarkReader reads the committed read watermark. ok
// is false until the first resweep commits.
type SupplyChainImpactWinnersWatermarkReader interface {
	Watermark(ctx context.Context) (at time.Time, ok bool, err error)
}

// SupplyChainImpactWinnersRebuilder reconciles the winners table to the current
// active impact-fact set and reports what the resweep wrote. Implemented by
// supplywinners.SupplyChainImpactWinnersStore.ResweepWinners.
type SupplyChainImpactWinnersRebuilder interface {
	ResweepWinners(ctx context.Context) (SupplyChainImpactWinnersResweep, error)
}
