// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"fmt"

	admissiondecision "github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/admission"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type postgresAdmissionDecisionWriter struct {
	store *admissionstore.AdmissionDecisionStore
}

// NewAdmissionDecisionWriter builds the Postgres-backed admission decision
// writer over database.
func NewAdmissionDecisionWriter(database db.ExecQueryer) postgresAdmissionDecisionWriter {
	return postgresAdmissionDecisionWriter{
		store: admissionstore.NewAdmissionDecisionStore(database),
	}
}

func (w postgresAdmissionDecisionWriter) WriteAdmissionDecisions(
	ctx context.Context,
	writes []admissiondecision.AdmissionDecisionWrite,
) error {
	if w.store == nil {
		return fmt.Errorf("admission decision store is required")
	}
	for _, write := range writes {
		if err := w.store.UpsertDecision(ctx, postgresAdmissionDecision(write.Decision)); err != nil {
			return err
		}
		if len(write.Evidence) == 0 {
			continue
		}
		if err := w.store.InsertEvidence(ctx, postgresAdmissionEvidence(write.Evidence)); err != nil {
			return err
		}
	}
	return nil
}

func postgresAdmissionDecision(decision admissiondecision.AdmissionDecision) admissionstore.AdmissionDecision {
	return admissionstore.AdmissionDecision{
		DecisionID:          decision.DecisionID,
		Domain:              decision.Domain,
		State:               admissionstore.AdmissionDecisionState(decision.State),
		DomainState:         decision.DomainState,
		ScopeID:             decision.ScopeID,
		GenerationID:        decision.GenerationID,
		AnchorKind:          decision.AnchorKind,
		AnchorID:            decision.AnchorID,
		CandidateKind:       decision.CandidateKind,
		CandidateID:         decision.CandidateID,
		ConfidenceScore:     decision.ConfidenceScore,
		ConfidenceBucket:    decision.ConfidenceBucket,
		ConfidenceBasis:     decision.ConfidenceBasis,
		FreshnessState:      decision.FreshnessState,
		FreshnessObservedAt: decision.FreshnessObservedAt,
		FreshnessCause:      decision.FreshnessCause,
		SourceHandles:       postgresAdmissionSourceHandles(decision.SourceHandles),
		RedactionState:      decision.RedactionState,
		RedactionReason:     decision.RedactionReason,
		CanonicalWrite: admissionstore.AdmissionDecisionCanonicalWrite{
			Eligible:      decision.CanonicalWrite.Eligible,
			Written:       decision.CanonicalWrite.Written,
			TargetKind:    decision.CanonicalWrite.TargetKind,
			TargetID:      decision.CanonicalWrite.TargetID,
			SkippedReason: decision.CanonicalWrite.SkippedReason,
		},
		RecommendedAction: admissionstore.AdmissionDecisionNextAction{
			Action: decision.RecommendedAction.Action,
			Reason: decision.RecommendedAction.Reason,
			Owner:  decision.RecommendedAction.Owner,
		},
		PayloadVersion: decision.PayloadVersion,
		DecidedAt:      decision.DecidedAt,
		UpdatedAt:      decision.UpdatedAt,
	}
}

func postgresAdmissionSourceHandles(
	handles []admissiondecision.AdmissionDecisionSourceHandle,
) []admissionstore.AdmissionDecisionSourceHandle {
	out := make([]admissionstore.AdmissionDecisionSourceHandle, 0, len(handles))
	for _, handle := range handles {
		out = append(out, admissionstore.AdmissionDecisionSourceHandle{
			Kind:    handle.Kind,
			ID:      handle.ID,
			ScopeID: handle.ScopeID,
		})
	}
	return out
}

func postgresAdmissionEvidence(
	rows []admissiondecision.AdmissionDecisionEvidence,
) []admissionstore.AdmissionDecisionEvidence {
	out := make([]admissionstore.AdmissionDecisionEvidence, 0, len(rows))
	for _, row := range rows {
		out = append(out, admissionstore.AdmissionDecisionEvidence{
			EvidenceID:   row.EvidenceID,
			DecisionID:   row.DecisionID,
			SourceHandle: row.SourceHandle,
			EvidenceKind: row.EvidenceKind,
			Detail:       row.Detail,
			CreatedAt:    row.CreatedAt,
		})
	}
	return out
}
