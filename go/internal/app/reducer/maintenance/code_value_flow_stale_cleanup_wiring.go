// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/code/taint"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/cleanup"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/taint"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CodeValueFlowStaleCleanupRunnerFor constructs the code value-flow stale
// cleanup runner when enabled by cfg, or returns nil when disabled.
func CodeValueFlowStaleCleanupRunnerFor(
	database db.ExecQueryer,
	taintEvidence cleanup.TaintStaleEvidenceRetractor,
	taintWriter taint.EvidenceWriter,
	interprocEvidence cleanup.InterprocStaleEvidenceRetractor,
	interprocWriter taint.InterprocEvidenceWriter,
	leaseManager model.PartitionLeaseManager,
	cfg CodeValueFlowStaleCleanupConfig,
) *cleanup.Runner {
	if !cfg.Enabled {
		return nil
	}
	interprocLedger := taintstore.NewCodeInterprocProjectedEdgeStore(database)
	taintLedger := taintstore.NewCodeTaintEvidenceProjectedNodeStore(database)
	return &cleanup.Runner{
		CurrentGenerations: valueflow.NewCodeValueFlowCurrentGenerationStore(database),
		TaintEvidence:      taintEvidence,
		TaintWriter:        taintWriter,
		TaintLedger:        taintLedger,
		InterprocEvidence:  interprocEvidence,
		InterprocWriter:    interprocWriter,
		InterprocLedger:    interprocLedger,
		LeaseManager:       leaseManager,
		Config:             cfg.Runner,
	}
}
