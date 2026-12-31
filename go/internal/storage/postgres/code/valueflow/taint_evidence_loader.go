// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package valueflow

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
)

// TaintEvidenceLoader loads raw code_taint_evidence fact envelopes for one
// scope generation through a FactKindLister seam.
type TaintEvidenceLoader struct {
	facts FactKindLister
}

// NewTaintEvidenceLoader binds a Postgres-backed code_taint_evidence fact
// loader.
func NewTaintEvidenceLoader(facts FactKindLister) TaintEvidenceLoader {
	return TaintEvidenceLoader{facts: facts}
}

// LoadCodeTaintEvidence implements taint.EvidenceLoader by
// scanning the raw code_taint_evidence fact envelopes for one scope
// generation. The reducer handler decodes them through the typed contracts
// seam (ExtractEvidenceRowsWithQuarantine) so a fact missing its
// required function_uid dead-letters as an input_invalid quarantine instead of
// being silently dropped. Keeping the raw envelope fetch here (and the typed
// decode + quarantine in internal/reducer/code/taint, which calls
// factdecode.PartitionDecodeFailures / factdecode.RecordQuarantinedFacts —
// those live in internal/reducer/factdecode) matches the code-graph-core
// (Wave 4f S1) and documentation (Wave 4e) precedent: the storage adapter
// owns the SQL fetch, the reducer owns the typed decode. Tombstones are
// filtered by the decode seam, not here, so the handler sees every fact it
// must quarantine over.
func (l TaintEvidenceLoader) LoadCodeTaintEvidence(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	if l.facts == nil {
		return nil, fmt.Errorf("code taint evidence fact lister is required")
	}
	return l.facts.ListFactsByKind(ctx, scopeID, generationID, []string{code.TaintEvidenceFactKind})
}
