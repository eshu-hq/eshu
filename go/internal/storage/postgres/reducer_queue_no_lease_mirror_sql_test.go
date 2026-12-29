// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestReducerQueueProductionSQLHasNoLeaseMirrorReferences pins #12918 PR 2:
// every production reducer claim, heartbeat, ack, batch ack, fail, retry,
// supersede sweep, and retirement fence SQL statement must touch only
// fact_work_items and never dual-write or delete fact_work_item_leases.
// fenceMarkReducerRowsQuery is bound in aliases_retirement_store_test.go
// directly to retirement/store's shipped SQL.

func TestReducerQueueProductionSQLHasNoLeaseMirrorReferences(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	sampleIntents := []reducercontract.Intent{{
		IntentID:   "wi-sample-1",
		Domain:     reducercontract.DomainContainerImageIdentity,
		ClaimEpoch: 1,
		ClaimedAt:  &now,
	}}
	ackIdentityBatchSQL, _ := ackContainerImageIdentityReducerWorkBatchQuery(now, "owner", sampleIntents, []string{"wi-sample-1"})
	ackCICDBatchSQL, _ := ackCICDRunCorrelationReducerWorkBatchQuery(now, "owner", sampleIntents, []string{"wi-sample-1"})
	ackAWSBatchSQL, _ := ackAWSResourceMaterializationReducerWorkBatchQuery(now, "owner", []string{"wi-sample-1"}, []time.Time{now}, []string{"wi-sample-1"}, true)
	ackValueFlowBatchSQL, _ := ackValueFlowRefreshProducerReducerWorkBatchQuery(now, "owner", "workload_materialization", []string{"wi-sample-1"}, []time.Time{now}, []string{"wi-sample-1"})

	statements := map[string]string{
		"claimReducerWorkBatchQuery":                         claimReducerWorkBatchQuery,
		"heartbeatReducerWorkQuery":                          heartbeatReducerWorkQuery,
		"ackReducerWorkQuery":                                ackReducerWorkQuery,
		"ackContainerImageIdentityReducerWorkQuery":          ackContainerImageIdentityReducerWorkQuery,
		"ackContainerImageIdentityReducerWorkBatchQuery":     ackIdentityBatchSQL,
		"ackCICDRunCorrelationReducerWorkQuery":              ackCICDRunCorrelationReducerWorkQuery,
		"ackCICDRunCorrelationReducerWorkBatchQuery":         ackCICDBatchSQL,
		"ackReducerWorkBatchQuery":                           ackReducerWorkBatchQuery(),
		"ackAWSResourceMaterializationReducerWorkQuery":      ackAWSResourceMaterializationReducerWorkQuery,
		"ackAWSResourceMaterializationReducerWorkBatchQuery": ackAWSBatchSQL,
		"ackValueFlowRefreshProducerReducerWorkQuery":        ackValueFlowRefreshProducerReducerWorkQuery,
		"ackValueFlowRefreshProducerReducerWorkBatchQuery":   ackValueFlowBatchSQL,
		"ackWorkloadMaterializationReducerWorkQuery":         ackWorkloadMaterializationReducerWorkQuery,
		"ackWorkloadMaterializationReducerWorkBatchQuery":    ackWorkloadMaterializationReducerWorkBatchQuery,
		"ackSupplyChainImpactReducerWorkQuery":               ackSupplyChainImpactReducerWorkQuery,
		"ackSupplyChainImpactReducerWorkBatchQuery":          ackSupplyChainImpactReducerWorkBatchQuery,
		"failReducerWorkQuery":                               failReducerWorkQuery,
		"failContainerImageIdentityReducerWorkQuery":         failContainerImageIdentityReducerWorkQuery,
		"retryReducerWorkQuery":                              retryReducerWorkQuery,
		"retryContainerImageIdentityReducerWorkQuery":        retryContainerImageIdentityReducerWorkQuery,
		"supersedeInactiveReducerGenerationsCTE":             supersedeInactiveReducerGenerationsCTE,
		"supersedeStaleReducerGenerationsQuery":              supersedeStaleReducerGenerationsQuery,
		"fenceMarkReducerRowsQuery":                          fenceMarkReducerRowsQuery,
	}

	for name, sqlText := range statements {
		if strings.Contains(sqlText, "fact_work_item_leases") {
			t.Errorf("%s still references fact_work_item_leases", name)
		}
	}
}

// TestReducerLiveLeaseConflictClassificationMainOnly proves #12918 PR 2:
// only the main-table live-lease index (fact_work_items_reducer_live_lease_uniq)
// classifies as a live-lease conflict; the retired mirror constraint and
// unrelated SQLSTATEs/errors do not.
func TestReducerLiveLeaseConflictClassificationMainOnly(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		err            error
		wantConflict   bool
		wantConstraint string
	}{
		{
			name:           "main live lease index",
			err:            &pgconn.PgError{Code: "23505", ConstraintName: reducerLiveLeaseUniqueConstraint},
			wantConflict:   true,
			wantConstraint: telemetry.LiveLeaseConflictConstraintMain,
		},
		{
			name:           "retired mirror lease index rejected",
			err:            &pgconn.PgError{Code: "23505", ConstraintName: "fact_work_item_leases_live_lease_uniq"},
			wantConflict:   false,
			wantConstraint: "",
		},
		{
			name:           "unrelated unique index rejected",
			err:            &pgconn.PgError{Code: "23505", ConstraintName: "fact_work_items_pkey"},
			wantConflict:   false,
			wantConstraint: "",
		},
		{
			name:           "non-23505 sqlstate rejected",
			err:            &pgconn.PgError{Code: "23503", ConstraintName: reducerLiveLeaseUniqueConstraint},
			wantConflict:   false,
			wantConstraint: "",
		},
		{
			name:           "non-pg error rejected",
			err:            errors.New("plain error"),
			wantConflict:   false,
			wantConstraint: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isReducerLiveLeaseConflict(tc.err); got != tc.wantConflict {
				t.Fatalf("isReducerLiveLeaseConflict() = %v, want %v", got, tc.wantConflict)
			}
			gotConstraint, gotOK := reducerLiveLeaseConflictConstraint(tc.err)
			if gotOK != tc.wantConflict || gotConstraint != tc.wantConstraint {
				t.Fatalf("reducerLiveLeaseConflictConstraint() = (%q, %v), want (%q, %v)",
					gotConstraint, gotOK, tc.wantConstraint, tc.wantConflict)
			}
		})
	}
}
