// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"

// Logic versions for the #10878 change-signal fingerprints. Each follows the
// DeployableUnitCorrelationLogicVersion contract in reopen_fingerprint.go: a
// recorded fingerprint re-opens when its version differs, so any change that
// can produce different graph truth from the same facts MUST bump the owning
// domain's version, and a change that cannot MUST NOT.
const (
	// AWSRuntimeDriftLogicVersion versions the AWS runtime-drift change
	// signal: the ARN-set fingerprint plus the collapsed per-ARN aws-fact
	// payload identity (the D4 collapse rule: one identity per ARN) and
	// this version. State/config inputs are NOT in the fingerprint: a
	// state- or config-only move leaves it identical, and the daily audit
	// (audit-stale reopen in the listing, audit_due full run, corrections
	// counter) bounds that staleness instead (#11018 P1). See
	// contractdomain.AWSRuntimeDriftLogicVersion for version history.
	AWSRuntimeDriftLogicVersion = contractdomain.AWSRuntimeDriftLogicVersion
	// SupplyChainImpactLogicVersion versions the supply-chain marked key:
	// the dirty (CVE, package, PURL) set deriving the scoped stamp.
	SupplyChainImpactLogicVersion = contractdomain.SupplyChainImpactLogicVersion
	// WorkloadMaterializationLogicVersion versions the workload
	// materialization input fingerprint: the work unit's own generation
	// plus ResolvedInputFingerprintSQL. See
	// contractdomain.WorkloadMaterializationLogicVersion for version history.
	WorkloadMaterializationLogicVersion = contractdomain.WorkloadMaterializationLogicVersion
	// ContainerImageIdentityLogicVersion versions the container-identity
	// epoch gate: count, max observed_at, and the ordered-set SHA-256
	// fingerprint of active (scope, generation) pairs.
	ContainerImageIdentityLogicVersion = contractdomain.ContainerImageIdentityLogicVersion
	// SearchDocumentsLogicVersion versions the search-documents signal:
	// the per-repository document fingerprint plus dirty document keys.
	SearchDocumentsLogicVersion = contractdomain.SearchDocumentsLogicVersion
)

// ARNRecordDiff is the delta snapshot of one AWS generation diff: ARNs
// keyed by their collapsed aws-fact payload identity (one identity per
// ARN; state/config moves do not change it and are bounded by the daily
// audit instead). Added and Changed ARNs are (re)classified; Removed ARNs
// retract their findings. A delta generation carrying this diff carries
// changed files only, so a narrowed retract must never widen to a
// whole-repo delete.
type ARNRecordDiff = contractdomain.ARNRecordDiff

// DiffARNRecords splits two ARN-to-payload-identity snapshots into the
// delta: keys only in next are added, keys in both with different identity
// are changed, keys only in prev are removed. Output slices are sorted so
// the signal is deterministic. A nil or empty prev means every key is
// added; identical snapshots diff to an empty, skippable delta.
var DiffARNRecords = contractdomain.DiffARNRecords

// SupplyChainImpactChangeSignal is the marked key for supply-chain impact
// (#10878 decision 2): the dirty (CVE, package, PURL) set changed since the
// last succeeded pass, in the winners dirty-log style (migration 272). A
// genuine pass derives its scoped stamp from this set so it scopes like the
// one-hop passes scoped_pass.go already keys; the until-stable expansion
// stays bounded to the stamp's reach.
type SupplyChainImpactChangeSignal = contractdomain.SupplyChainImpactChangeSignal

// WorkloadMaterializationChangeSignal is the input fingerprint for workload
// materialization (#10878 decision 2): the work unit's own generation plus
// ResolvedInputFingerprintSQL over the resolved rows it consumes
// (backfill.ResolvedInputFingerprintSQL), recorded after verified writes
// under the claim fence. The work unit stays whole-repo when the
// fingerprint moves: the win is runs avoided, not narrowing inside the repo.
type WorkloadMaterializationChangeSignal = contractdomain.WorkloadMaterializationChangeSignal

// ContainerImageIdentityChangeSignal is the fingerprint plus marked key for
// container-image identity (#10878 decision 2). The fingerprint is the
// identity epoch the probe query already returns (count, max observed_at,
// ordered-set SHA-256 of active scope-generation pairs); it gates reopen.
// The marked key is the changed (scope:digest) pair set from the epoch
// diff, narrowing derivation. Fleet loads stay shared once per epoch
// version via the IdentityEpochCache singleflight.
type ContainerImageIdentityChangeSignal = contractdomain.ContainerImageIdentityChangeSignal

// IdentityPairDiff is the marked-key split of two (scope:generation or
// scope:digest) pair sets: which pairs joined and which left.
type IdentityPairDiff = contractdomain.IdentityPairDiff

// DiffIdentityPairs splits two pair sets into added (only in next) and
// removed (only in prev). Outputs are sorted. Identical sets diff empty.
var DiffIdentityPairs = contractdomain.DiffIdentityPairs

// SearchDocumentsChangeSignal is the created marked key for search
// documents (#10878 decision 2): content tables hold the current snapshot
// keyed by repository, overwritten on re-index, so no generation diff
// exists. DirtyDocKeys captured at index-write time narrow the changed
// documents; RepoFingerprint (per-repo count, max indexed_at, ordered-set
// SHA-256 of document keys) skips unchanged repos.
type SearchDocumentsChangeSignal = contractdomain.SearchDocumentsChangeSignal

// ComputeSearchRepoFingerprint renders the per-repository document
// fingerprint: the hex SHA-256 of count, max indexed_at, and the sorted
// document-key set joined by newlines. The digest is SHA-256, not MD5:
// OpenSSL FIPS rejects MD5 in production SQL (#6753). The empty set
// digests a fixed sentinel so the value is never empty and compares equal
// to itself.
var ComputeSearchRepoFingerprint = contractdomain.ComputeSearchRepoFingerprint

// EmptyARNInputFingerprint is the fingerprint value of an AWS scope
// generation carrying no ARN: the store's SQL coalesces an empty row set
// to this exact value, so it is never NULL and compares equal to itself
// on both sides of the reopen gate.
const EmptyARNInputFingerprint = contractdomain.EmptyARNInputFingerprint

// ComputeARNInputFingerprint renders the input fingerprint of one AWS
// scope generation's ARN snapshot: the hex SHA-256 of the sorted
// "arn newline payload-hash" pairs joined by newlines. It is the Go twin
// of backfill.AWSDriftARNFingerprintSQL: the record path loads the
// per-ARN hashes with AWSDriftSnapshotRowsSQL (the same expression) and
// fingerprints them here, so the stored value matches what the listing
// recomputes in SQL for identical input. Hex digests never contain a
// newline, so the separator is unambiguous.
var ComputeARNInputFingerprint = contractdomain.ComputeARNInputFingerprint
