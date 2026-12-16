// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/domain/family"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// FactRecordsDomainFamilyBackfillMarker names the completion marker stamped
	// once a clean full sweep of fact_records observes zero NULL domain_family rows
	// (#11944 Stage 2B PR2b).
	FactRecordsDomainFamilyBackfillMarker = family.MarkerName

	// FactRecordsDomainFamilyContractVersion versions the marker row written upon
	// completion of the domain_family backfill.
	FactRecordsDomainFamilyContractVersion = family.ContractVersion

	// DefaultFactRecordsDomainFamilyBackfillBatchesPerPass bounds how many short
	// transactions one leadership pass commits before yielding.
	DefaultFactRecordsDomainFamilyBackfillBatchesPerPass = family.DefaultBatchesPerPass

	// DefaultFactRecordsDomainFamilyBackfillPageSize bounds rows updated per
	// batch transaction.
	DefaultFactRecordsDomainFamilyBackfillPageSize = family.DefaultPageSize

	// DefaultFactRecordsDomainFamilyBackfillPassBudget bounds wall time spent in
	// one leadership pass.
	DefaultFactRecordsDomainFamilyBackfillPassBudget = family.DefaultPassBudget
)

// FactRecordsDomainFamilyBackfillOptions configures one bounded pass of
// RunFactRecordsDomainFamilyBackfillPass.
type FactRecordsDomainFamilyBackfillOptions struct {
	BatchesPerPass        int
	PageSize              int
	BlocksPerBatch        int64
	MaxEmptyRangesPerPass int
	PassBudget            time.Duration
}

// FactRecordsDomainFamilyBackfillReport summarizes one bounded pass of the
// resumable sequential physical-block (ctid) fact_records.domain_family backfill.
type FactRecordsDomainFamilyBackfillReport struct {
	RowsUpdated        int64
	BatchesRun         int
	EmptyRangesSkipped int
	SweepComplete      bool
	Ready              bool
	AlreadyReady       bool
	MarkedReady        bool
	CursorFactID       string
	SweepNumber        int
}

// FactRecordsDomainFamilyReady reports whether the fact_records_domain_family_v1
// completion marker has been stamped.
func FactRecordsDomainFamilyReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	return family.IsReady(ctx, queryer)
}

// RunFactRecordsDomainFamilyBackfillPass executes one bounded resumable
// sequential physical-block (ctid) pass backfilling NULL fact_records.domain_family
// rows via backfill/domain/family (#11944, #12911).
func RunFactRecordsDomainFamilyBackfillPass(
	ctx context.Context,
	database db.ExecQueryer,
	opts FactRecordsDomainFamilyBackfillOptions,
) (FactRecordsDomainFamilyBackfillReport, error) {
	if database == nil {
		return FactRecordsDomainFamilyBackfillReport{}, fmt.Errorf("fact_records.domain_family backfill requires a database")
	}
	ready, err := FactRecordsDomainFamilyReady(ctx, database)
	if err != nil {
		return FactRecordsDomainFamilyBackfillReport{}, err
	}
	if ready {
		return FactRecordsDomainFamilyBackfillReport{
			Ready:        true,
			AlreadyReady: true,
		}, nil
	}
	rep, err := family.RunPass(ctx, database, family.Options{
		BatchesPerPass:        opts.BatchesPerPass,
		PageSize:              opts.PageSize,
		BlocksPerBatch:        opts.BlocksPerBatch,
		MaxEmptyRangesPerPass: opts.MaxEmptyRangesPerPass,
		PassBudget:            opts.PassBudget,
	})
	return FactRecordsDomainFamilyBackfillReport{
		RowsUpdated:        rep.RowsUpdated,
		BatchesRun:         rep.BatchesRun,
		EmptyRangesSkipped: rep.EmptyRangesSkipped,
		SweepComplete:      rep.SweepComplete,
		Ready:              rep.Ready,
		AlreadyReady:       rep.AlreadyReady,
		MarkedReady:        rep.MarkedReady,
		CursorFactID:       rep.Cursor,
		SweepNumber:        rep.SweepNumber,
	}, err
}
