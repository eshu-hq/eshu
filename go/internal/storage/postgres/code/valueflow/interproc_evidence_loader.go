// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package valueflow

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
)

// FactKindLister loads one scope generation's raw fact envelopes filtered by
// fact kind. Root storage/postgres.FactStore satisfies it directly.
type FactKindLister interface {
	ListFactsByKind(ctx context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error)
}

// InterprocEvidenceLoader loads raw code_interproc_evidence fact envelopes for
// one scope generation through a FactKindLister seam.
type InterprocEvidenceLoader struct {
	facts FactKindLister
}

// NewInterprocEvidenceLoader binds a Postgres-backed code_interproc_evidence
// fact loader.
func NewInterprocEvidenceLoader(facts FactKindLister) InterprocEvidenceLoader {
	return InterprocEvidenceLoader{facts: facts}
}

// LoadCodeInterprocEvidenceFacts implements
// taint.InterprocEvidenceFactLoader by scanning the raw
// code_interproc_evidence fact envelopes for one scope generation. The reducer
// handler decodes them through the typed contracts seam
// (ExtractInterprocEvidenceRowsWithQuarantine) so a fact missing a required
// endpoint uid dead-letters as an input_invalid quarantine instead of being
// silently dropped. This is the raw-fact loader path used by the
// materialization handler; the fixpoint projector reads a separate in-memory
// solve (value.FixpointEvidenceLoader) that produces typed inputs
// directly. Tombstones are filtered by the decode seam, not here.
func (l InterprocEvidenceLoader) LoadCodeInterprocEvidenceFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	if l.facts == nil {
		return nil, fmt.Errorf("code interproc evidence fact lister is required")
	}
	return l.facts.ListFactsByKind(ctx, scopeID, generationID, []string{code.InterprocEvidenceFactKind})
}
