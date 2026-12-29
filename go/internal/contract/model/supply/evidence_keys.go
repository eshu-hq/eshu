// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// PayloadKeyFanOutOwed is the work-item payload key the writer sets, inside
// its own transaction, when a pass's commit changed finding rows. It says the
// commit happened and the fan-out it owes has not finished, so a retry knows
// whether an earlier attempt committed. The fan-out clears it when the last
// holder is reopened.
const PayloadKeyFanOutOwed = "fanout_owed"

// FanOutStampCVEKey is the fanout_origin stamp key carrying the sorted,
// de-duplicated CVE ids the committing pass changed (#9740). A stamped pass
// compares the CVEs it derived with this set after its writer commit and
// before its acknowledgement: disjoint means the flagged change cannot affect
// what it wrote, so it clears its replay flag instead of rerunning.
const FanOutStampCVEKey = "cves"

// PayloadKeyFanOutOrigin is the work-item payload key a fan-out reopen
// stamps. A pass that finds it is one hop from the pass that changed the
// write and does not fan out again; it consumes the stamp.
const PayloadKeyFanOutOrigin = "fanout_origin"

// FanOutStampSentinel stands in for the whole changed set when it exceeds
// FanOutOriginCVEIDCap. A sentinel stamp always reruns: no pass may prove
// itself disjoint from an unbounded change.
const FanOutStampSentinel = "*"

// PayloadKeyFanOutSBOMRemaining is the work-item payload key holding the
// sorted subset of fanout_remaining that came from SBOM-product holder
// discovery (#11743), so continuation claims keep prefiltering and reopening
// those scopes with the unbounded sentinel stamp (["*"]).
const PayloadKeyFanOutSBOMRemaining = "fanout_sbom_remaining"

// FactKindFileReachabilityDigest is the synthetic FactKind of an in-memory
// file-reachability digest envelope produced by the reach package. Storage
// loaders gate folded-file ID expansion on this exact FactKind so an unrelated
// envelope that happens to carry PayloadKeyFileReachabilityDigestFileIDs still
// contributes its own FactID.
const FactKindFileReachabilityDigest = "reducer_file_reachability_digest"

// PayloadKeyFileReachabilityDigestFileIDs is the digest-envelope payload key
// holding the sorted fact IDs of the parser file facts the fold absorbed, as
// plain strings. The reach package stashes the same fold object beside it
// for its own readers; storage-side consumers that cannot name the fold type
// (the authorized loader's static evidence list, #9855) expand a digest
// through this key instead. A plain envelope never carries it.
const PayloadKeyFileReachabilityDigestFileIDs = "folded_file_ids"

// SBOMAttachmentNotReadyFailureClass classifies a deferral of a
// supply_chain_impact pass while the sbom_attestation_attachment work item of
// the SAME scope generation is still in flight (#11105).
//
// The projector enqueues both intents from one scope generation. The impact
// pass reads the attachment fact its sibling writes, and nothing re-runs the
// pass when the attachment commits later: sbom_attestation_attachment is not a
// completion-catalog producer. The two rows share the default (scope, scope
// id) conflict key, but that fence holds only while the attachment is claimed
// or running. While it is pending or retrying (a backoff with a future
// visible_at) the impact row is claimable, and a pass that ran then published
// findings without the attachment-backed ones until an unrelated trigger.
//
// Registered as a non-counting reducer retry class
// (nonCountingReducerRetryFailureClasses in
// go/internal/storage/postgres/reducer_queue_readiness_sql.go) and parked as a
// producer-terminal wait narrowed to sbom_attestation_attachment, so the
// attachment's terminal Ack reopens the pass at once. The wait is bounded by
// ELAPSED TIME (crossscope.ProducerReadinessMaxWait from the attachment row's
// last-workable time), never by an attempt comparison.
const SBOMAttachmentNotReadyFailureClass = "supply_chain_impact_sbom_attachment_not_ready"
