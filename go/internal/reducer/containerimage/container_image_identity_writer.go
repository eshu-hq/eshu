// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	ociidentity "github.com/eshu-hq/eshu/go/internal/contract/oci/identity"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// ContainerImageIdentityFormatImageRef is the identity_format payload value
// this writer stamps on every published fact, marking it as the current
// image-ref encoding. Readers such as
// anchor_consensus.go compare identity_format against
// this constant to prefer a v2 row over a legacy row sharing the same logical
// key. The fact-kind constant this writer also emits,
// reducercontract.ContainerImageIdentityFactKind, no longer lives in this file — it is now a
// const alias in intent.go pointing at contract.ContainerImageIdentityFactKind
// (#6061).
const ContainerImageIdentityFormatImageRef = "image_ref_v2"

// ContainerImageIdentityTransaction is the narrow atomic write surface used by
// the identity writer for outcome-independent publications followed by cleanup
// of unreachable legacy outcome-keyed rows.
type ContainerImageIdentityTransaction = ociidentity.ContainerImageIdentityTransaction

// ContainerImageIdentityBeginner opens the identity writer's publication and
// legacy-cleanup transaction.
type ContainerImageIdentityBeginner interface {
	BeginContainerImageIdentityTx(context.Context) (ContainerImageIdentityTransaction, error)
}

// ContainerImageIdentityCutoverLookup reads the durable format-transition
// marker that makes the bounded steady-state cleanup safe without reacquiring
// the rolling-upgrade lock.
type ContainerImageIdentityCutoverLookup interface {
	ContainerImageIdentityCutoverExists(context.Context, string, string) (bool, error)
}

// ContainerImageIdentityLegacyCleanupLookup proves whether a completed cutover
// has no held legacy-format rows left to retire.
type ContainerImageIdentityLegacyCleanupLookup interface {
	ContainerImageIdentityLegacyCleanupComplete(context.Context, string, string) (bool, error)
}

// ContainerImageIdentityClaimedExecer runs a statement that locks and verifies
// the exact active claim epoch before returning its legacy cleanup count.
type ContainerImageIdentityClaimedExecer interface {
	ExecContainerImageIdentityClaimed(
		context.Context,
		string,
		...any,
	) (deleted int, claimValid bool, err error)
}

// PostgresContainerImageIdentityWriter persists image-reference-keyed identity
// decisions into the shared fact store.
type PostgresContainerImageIdentityWriter struct {
	DB                  factwrite.Execer
	ActivationLookup    ContainerImageIdentityActivationEpochLookup
	Beginner            ContainerImageIdentityBeginner
	CutoverLookup       ContainerImageIdentityCutoverLookup
	LegacyCleanupLookup ContainerImageIdentityLegacyCleanupLookup
	ClaimedExecer       ContainerImageIdentityClaimedExecer
	Now                 func() time.Time
}

// WriteContainerImageIdentityDecisions stores canonical image identity
// decisions and fenced tombstones for evaluated demotions. Weak, missing,
// ambiguous, or stale outcomes stay diagnostic reducer output unless the
// retirement planner proves the reference was evaluated authoritatively.
//
// The fact ID is stable by logical image identity: scope, generation, and image
// reference. Outcome is payload, not identity. A reclassification therefore
// collides on the same primary key, where the shared insert's fencing guard
// rejects an older evidence read. A demotion writes a tombstone at that same
// key, preserving the durable fence so a stalled older pass cannot resurrect
// the retired row after the fresher pass commits.
//
// Legacy outcome-keyed rows are deleted only after the new derivation makes
// those keys unreachable to every future writer. Publication and eligible
// one-way cleanup share a transaction. A completeness warning can deliberately
// hold a legacy row while the same completed pass publishes stronger v2 truth;
// readers may therefore observe both formats until the warning clears and a
// later pass retires the held row.
func (w PostgresContainerImageIdentityWriter) WriteContainerImageIdentityDecisions(
	ctx context.Context,
	write ContainerImageIdentityWrite,
) (ContainerImageIdentityWriteResult, error) {
	if w.DB == nil {
		return ContainerImageIdentityWriteResult{}, fmt.Errorf("container image identity database is required")
	}
	// Checked before any statement is issued: an unfenced row must never reach
	// the database, because a row resting at the fact_records default of 0 makes
	// the insert's conflict guard inert for every later pass.
	if err := validateContainerImageIdentityFence(write); err != nil {
		return ContainerImageIdentityWriteResult{}, err
	}

	now := factwrite.Now(w.Now)
	// Stamped on the INSERT, which is the only statement that stamps it. See
	// factwrite.BatchInsertQuery for why a row at 0 defeats its own guard.
	fencingToken := containerImageIdentityFencingToken(write)
	rows, canonicalWrites, retirementAttempts, err := buildContainerImageIdentityRows(write, now, fencingToken)
	if err != nil {
		return ContainerImageIdentityWriteResult{}, err
	}
	if (len(rows) > 0 || len(write.LegacyFactIDs) > 0) && write.ClaimEpoch <= 0 {
		return ContainerImageIdentityWriteResult{}, errors.New(
			"container image identity claim_epoch must be positive for v2 publication or legacy cleanup",
		)
	}
	legacyRowsDeleted, err := w.writeContainerImageIdentityRows(
		ctx,
		write,
		rows,
		fencingToken,
	)
	if err != nil {
		return ContainerImageIdentityWriteResult{}, err
	}
	// The legacy fact-rows writer cannot compare support sets, so it always
	// announces (#8284): pre-gate emission behavior is preserved exactly on
	// this path, and only the digest-v3 support publish suppresses.
	result := containerImageIdentityWriteResult(
		canonicalWrites,
		retirementAttempts,
		legacyRowsDeleted,
		true,
	)
	result.effectiveDecisions = containerImageIdentityCanonicalDecisions(write.Decisions)
	result.effectiveProjectionPresent = true
	return result, nil
}

func buildContainerImageIdentityRows(
	write ContainerImageIdentityWrite,
	now time.Time,
	fencingToken int64,
) ([]factwrite.Row, int, int, error) {
	publications := planContainerImageIdentityPublications(write)
	collectorKind := factwrite.CollectorKind(write.SourceSystem)
	rows := make([]factwrite.Row, 0, len(publications))
	canonicalWrites := 0
	retirementAttempts := 0
	for _, publication := range publications {
		decision := publication.decision
		canonicalID := canonicalContainerImageIdentityID(write, decision)
		payloadJSON, err := json.Marshal(containerImageIdentityPayload(write, decision, canonicalID))
		if err != nil {
			return nil, 0, 0, fmt.Errorf("marshal container image identity payload: %w", err)
		}
		rows = append(rows, factwrite.Row{
			FactID:           containerImageIdentityFactID(write, decision),
			ScopeID:          write.ScopeID,
			GenerationID:     write.GenerationID,
			FactKind:         reducercontract.ContainerImageIdentityFactKind,
			StableFactKey:    containerImageIdentityStableFactKey(write, decision),
			CollectorKind:    collectorKind,
			SourceConfidence: facts.SourceConfidenceInferred,
			SourceSystem:     write.SourceSystem,
			SourceFactKey:    write.IntentID,
			ObservedAt:       now,
			IngestedAt:       now,
			IsTombstone:      publication.tombstone,
			Payload:          string(payloadJSON),
			FencingToken:     fencingToken,
		})
		if publication.tombstone {
			retirementAttempts++
		} else {
			canonicalWrites++
		}
	}
	return rows, canonicalWrites, retirementAttempts, nil
}

func (w PostgresContainerImageIdentityWriter) writeContainerImageIdentityRows(
	ctx context.Context,
	write ContainerImageIdentityWrite,
	rows []factwrite.Row,
	fencingToken int64,
) (int, error) {
	exec := w.DB
	var tx ContainerImageIdentityTransaction
	rollbackNeeded := false
	legacyRowsDeleted := 0
	if len(rows) > 0 || len(write.LegacyFactIDs) > 0 {
		cutoverComplete := false
		var err error
		if w.CutoverLookup != nil {
			cutoverComplete, err = w.CutoverLookup.ContainerImageIdentityCutoverExists(
				ctx,
				write.ScopeID,
				write.GenerationID,
			)
			if err != nil {
				return 0, fmt.Errorf(
					"read container image identity cutover: %w",
					err,
				)
			}
		}
		skipLegacyCleanup := false
		if cutoverComplete && w.LegacyCleanupLookup != nil {
			skipLegacyCleanup, err = w.LegacyCleanupLookup.ContainerImageIdentityLegacyCleanupComplete(
				ctx,
				write.ScopeID,
				write.GenerationID,
			)
			if err != nil {
				return 0, fmt.Errorf(
					"read container image identity legacy cleanup state: %w",
					err,
				)
			}
		}
		if cutoverComplete && len(rows) <= factwrite.BatchSize {
			if w.ClaimedExecer == nil {
				return 0, fmt.Errorf(
					"container image identity claimed executor is required for completed cutover",
				)
			}
			var claimValid bool
			var err error
			legacyRowsDeleted, claimValid, err = execContainerImageIdentityCompletedCutoverWrite(
				ctx,
				w.ClaimedExecer,
				rows,
				write.LegacyFactIDs,
				skipLegacyCleanup,
				write.ScopeID,
				write.GenerationID,
				fencingToken,
				write.IntentID,
				write.ClaimEpoch,
			)
			if err != nil {
				return 0, err
			}
			if !claimValid {
				return 0, ErrContainerImageIdentityClaimRejected
			}
			return legacyRowsDeleted, nil
		}
		if w.Beginner == nil {
			return 0, fmt.Errorf(
				"container image identity transaction beginner is required for v2 publication or legacy cleanup",
			)
		}
		tx, err = w.Beginner.BeginContainerImageIdentityTx(ctx)
		if err != nil {
			return 0, fmt.Errorf(
				"begin container image identity write: %w",
				err,
			)
		}
		exec = tx
		rollbackNeeded = true
		defer func() {
			if rollbackNeeded {
				_ = tx.Rollback()
			}
		}()
		if cutoverComplete {
			claimedExecer, ok := tx.(ContainerImageIdentityClaimedExecer)
			if !ok {
				return 0, fmt.Errorf(
					"container image identity transaction cannot validate completed-cutover claim",
				)
			}
			claimValid, err := lockContainerImageIdentityCompletedCutoverClaim(
				ctx,
				claimedExecer,
				write.ScopeID,
				write.GenerationID,
				write.IntentID,
				write.ClaimEpoch,
			)
			if err != nil {
				return 0, err
			}
			if !claimValid {
				return 0, ErrContainerImageIdentityClaimRejected
			}
		} else if err := execContainerImageIdentityFirstCutover(
			ctx,
			exec,
			write,
			fencingToken,
		); err != nil {
			return 0, err
		}
		if cutoverComplete && skipLegacyCleanup {
			err = factwrite.BatchInsertFacts(ctx, exec, rows)
		} else {
			legacyRowsDeleted, err = execContainerImageIdentityPublicationsAndCleanup(
				ctx,
				exec,
				rows,
				write.LegacyFactIDs,
				write.ScopeID,
				write.GenerationID,
				fencingToken,
			)
		}
		if err != nil {
			return 0, err
		}
	} else if err := factwrite.BatchInsertFacts(ctx, exec, rows); err != nil {
		return 0, fmt.Errorf("write container image identity fact: %w", err)
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return 0, fmt.Errorf(
				"commit container image identity write: %w",
				err,
			)
		}
		rollbackNeeded = false
	}
	return legacyRowsDeleted, nil
}

// errContainerImageIdentityMissingEvidenceAsOf is returned when a write reaches
// the writer without the evidence-read watermark the durable row is stamped
// with.
var errContainerImageIdentityMissingEvidenceAsOf = errors.New(
	"container image identity write requires evidence_as_of: the durable row has no watermark to be stamped with",
)

// containerImageIdentityFencingToken renders the write's evidence-read watermark
// as the BIGINT fact_records.fencing_token carries.
//
// Microsecond resolution matches Postgres' own timestamp resolution and leaves
// int64 headroom for ~294,000 years, so no saturation handling is needed.
//
// The token is a wall-clock microsecond reading, so it is monotonic across
// reopens and retries without needing a durable counter — unlike the queue's
// attempt_count, which the reopen-succeeded statement deliberately resets to 0
// and which therefore cannot rank a reopened replay against the run it is
// repairing. Two reducer processes read their own clocks, so the ordering is
// only as good as NTP between them; the hazard window is a whole lease duration,
// which is orders of magnitude larger than realistic host clock skew.
func containerImageIdentityFencingToken(write ContainerImageIdentityWrite) int64 {
	return write.EvidenceAsOf.UTC().UnixMicro()
}

// validateContainerImageIdentityFence rejects a write with no evidence-read
// watermark.
//
// This is deliberately a hard error rather than a defaulted value. A zero
// EvidenceAsOf does not yield token 0; containerImageIdentityFencingToken runs
// time.Time{} through UnixMicro, and year 1 is -62135596800000000 microseconds
// from the Unix epoch. Every row the domain wrote would then carry that same
// floor value, so the insert's
// `fact_records.fencing_token <= EXCLUDED.fencing_token` guard would compare the
// floor against itself and admit every later pass unconditionally: the domain
// would look fenced while behaving like the six writers that never opted in.
// Defaulting the watermark to the writer's own clock would be worse, because
// write time ranks a stalled worker highest — the exact inversion the watermark
// exists to prevent.
func validateContainerImageIdentityFence(write ContainerImageIdentityWrite) error {
	if write.EvidenceAsOf.IsZero() {
		return errContainerImageIdentityMissingEvidenceAsOf
	}
	return nil
}

// containerImageIdentityEvidenceAsOf reads the handler's clock for the
// evidence-read watermark, falling back to the process clock when the handler
// left Now unset.
func containerImageIdentityEvidenceAsOf(now func() time.Time) time.Time {
	return factwrite.Now(now)
}

func containerImageIdentityFactID(
	write ContainerImageIdentityWrite,
	decision ContainerImageIdentityDecision,
) string {
	return reducercontract.ContainerImageIdentityFactKind + ":" + facts.StableID(
		reducercontract.ContainerImageIdentityFactKind,
		containerImageIdentityIdentity(write, decision),
	)
}

func containerImageIdentityStableFactKey(
	write ContainerImageIdentityWrite,
	decision ContainerImageIdentityDecision,
) string {
	identity := containerImageIdentityIdentity(write, decision)
	return strings.Join([]string{
		"container_image_identity",
		strings.TrimSpace(fmt.Sprint(identity["scope_id"])),
		strings.TrimSpace(fmt.Sprint(identity["generation_id"])),
		strings.TrimSpace(fmt.Sprint(identity["image_ref"])),
	}, ":")
}

func canonicalContainerImageIdentityID(
	write ContainerImageIdentityWrite,
	decision ContainerImageIdentityDecision,
) string {
	return "canonical:" + containerImageIdentityStableFactKey(write, decision)
}

func containerImageIdentityIdentity(
	write ContainerImageIdentityWrite,
	decision ContainerImageIdentityDecision,
) map[string]any {
	return map[string]any{
		"scope_id":      strings.TrimSpace(write.ScopeID),
		"generation_id": strings.TrimSpace(write.GenerationID),
		"image_ref":     strings.TrimSpace(decision.ImageRef),
	}
}

func legacyContainerImageIdentityFactID(
	write ContainerImageIdentityWrite,
	decision ContainerImageIdentityDecision,
) string {
	identity := containerImageIdentityIdentity(write, decision)
	identity["outcome"] = string(decision.Outcome)
	return reducercontract.ContainerImageIdentityFactKind + ":" + facts.StableID(
		reducercontract.ContainerImageIdentityFactKind,
		identity,
	)
}

func containerImageIdentityPayload(
	write ContainerImageIdentityWrite,
	decision ContainerImageIdentityDecision,
	canonicalID string,
) map[string]any {
	return map[string]any{
		"identity_format":            ContainerImageIdentityFormatImageRef,
		"reducer_domain":             string(reducercontract.DomainContainerImageIdentity),
		"intent_id":                  write.IntentID,
		"scope_id":                   write.ScopeID,
		"generation_id":              write.GenerationID,
		"source_system":              write.SourceSystem,
		"cause":                      write.Cause,
		"image_ref":                  decision.ImageRef,
		"digest":                     decision.Digest,
		"repository_id":              decision.RepositoryID,
		"source_revision":            strings.TrimSpace(decision.SourceRevision),
		"source_revision_provenance": strings.TrimSpace(decision.SourceRevisionProvenance),
		"source_repository_ids": payloadcore.UniqueSortedStrings(
			decision.SourceRepositoryIDs,
		),
		// build_provenance_repository_ids persists the strong-evidence-only
		// subset of SourceRepositoryIDs (an OCI config source label, a CI run,
		// or verified SLSA provenance -- never a mere deploy/scope reference).
		// The supply-chain-impact consumer (singleSupplyChainImageSourceRepositoryID,
		// #5801) ranks this field ahead of the broader source_repository_ids so a
		// label-derived repository is not treated as ambiguous merely because a
		// weaker scope anchor also names a different repository for the same
		// image.
		"build_provenance_repository_ids": payloadcore.UniqueSortedStrings(
			decision.BuildProvenanceRepositoryIDs,
		),
		"workload_ids":      payloadcore.UniqueSortedStrings(decision.WorkloadIDs),
		"service_ids":       payloadcore.UniqueSortedStrings(decision.ServiceIDs),
		"outcome":           string(decision.Outcome),
		"reason":            decision.Reason,
		"canonical_id":      canonicalID,
		"canonical_writes":  decision.CanonicalWrites,
		"evidence_fact_ids": payloadcore.UniqueSortedStrings(decision.EvidenceFactIDs),
		"identity_strength": decision.IdentityStrength,
		"publication_kind":  reducercontract.ContainerImageIdentityFactKind,
		"source_layers": []string{
			string(truth.LayerSourceDeclaration),
			string(truth.LayerObservedResource),
		},
	}
}
