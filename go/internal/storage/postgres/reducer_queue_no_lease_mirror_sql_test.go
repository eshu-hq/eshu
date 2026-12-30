// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"errors"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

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
	ackIdentityBatchSQL, _ := reducerqueue.AckContainerImageIdentityReducerWorkBatchQuery(now, "owner", sampleIntents, []string{"wi-sample-1"})
	ackCICDBatchSQL, _ := reducerqueue.AckCICDRunCorrelationReducerWorkBatchQuery(now, "owner", sampleIntents, []string{"wi-sample-1"})
	ackAWSBatchSQL, _ := reducerqueue.AckAWSResourceMaterializationReducerWorkBatchQuery(now, "owner", []string{"wi-sample-1"}, []time.Time{now}, []string{"wi-sample-1"}, true)
	ackValueFlowBatchSQL, _ := reducerqueue.AckValueFlowRefreshProducerReducerWorkBatchQuery(now, "owner", "workload_materialization", []string{"wi-sample-1"}, []time.Time{now}, []string{"wi-sample-1"})

	statements := map[string]string{
		"reducerqueue.ClaimReducerWorkBatchQuery":                         reducerqueue.ClaimReducerWorkBatchQuery,
		"reducerqueue.HeartbeatReducerWorkQuery":                          reducerqueue.HeartbeatReducerWorkQuery,
		"reducerqueue.AckReducerWorkQuery":                                reducerqueue.AckReducerWorkQuery,
		"reducerqueue.AckContainerImageIdentityReducerWorkQuery":          reducerqueue.AckContainerImageIdentityReducerWorkQuery,
		"reducerqueue.AckContainerImageIdentityReducerWorkBatchQuery":     ackIdentityBatchSQL,
		"reducerqueue.AckCICDRunCorrelationReducerWorkQuery":              reducerqueue.AckCICDRunCorrelationReducerWorkQuery,
		"reducerqueue.AckCICDRunCorrelationReducerWorkBatchQuery":         ackCICDBatchSQL,
		"reducerqueue.AckReducerWorkBatchQuery":                           reducerqueue.AckReducerWorkBatchQuery(),
		"reducerqueue.AckAWSResourceMaterializationReducerWorkQuery":      reducerqueue.AckAWSResourceMaterializationReducerWorkQuery,
		"reducerqueue.AckAWSResourceMaterializationReducerWorkBatchQuery": ackAWSBatchSQL,
		"reducerqueue.AckValueFlowRefreshProducerReducerWorkQuery":        reducerqueue.AckValueFlowRefreshProducerReducerWorkQuery,
		"reducerqueue.AckValueFlowRefreshProducerReducerWorkBatchQuery":   ackValueFlowBatchSQL,
		"reducerqueue.AckWorkloadMaterializationReducerWorkQuery":         reducerqueue.AckWorkloadMaterializationReducerWorkQuery,
		"reducerqueue.AckWorkloadMaterializationReducerWorkBatchQuery":    reducerqueue.AckWorkloadMaterializationReducerWorkBatchQuery,
		"reducerqueue.AckSupplyChainImpactReducerWorkQuery":               reducerqueue.AckSupplyChainImpactReducerWorkQuery,
		"reducerqueue.AckSupplyChainImpactReducerWorkBatchQuery":          reducerqueue.AckSupplyChainImpactReducerWorkBatchQuery,
		"reducerqueue.FailReducerWorkQuery":                               reducerqueue.FailReducerWorkQuery,
		"reducerqueue.FailContainerImageIdentityReducerWorkQuery":         reducerqueue.FailContainerImageIdentityReducerWorkQuery,
		"reducerqueue.RetryReducerWorkQuery":                              reducerqueue.RetryReducerWorkQuery,
		"reducerqueue.RetryContainerImageIdentityReducerWorkQuery":        reducerqueue.RetryContainerImageIdentityReducerWorkQuery,
		"supersedeInactiveReducerGenerationsCTE":                          supersedeInactiveReducerGenerationsCTE,
		"reducerqueue.SupersedeStaleReducerGenerationsQuery":              reducerqueue.SupersedeStaleReducerGenerationsQuery,
		"fenceMarkReducerRowsQuery":                                       fenceMarkReducerRowsQuery,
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
			err:            &pgconn.PgError{Code: "23505", ConstraintName: reducerqueue.ReducerLiveLeaseUniqueConstraint},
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
			err:            &pgconn.PgError{Code: "23503", ConstraintName: reducerqueue.ReducerLiveLeaseUniqueConstraint},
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
			if got := reducerqueue.IsReducerLiveLeaseConflict(tc.err); got != tc.wantConflict {
				t.Fatalf("reducerqueue.IsReducerLiveLeaseConflict() = %v, want %v", got, tc.wantConflict)
			}
			gotConstraint, gotOK := reducerqueue.ReducerLiveLeaseConflictConstraint(tc.err)
			if gotOK != tc.wantConflict || gotConstraint != tc.wantConstraint {
				t.Fatalf("reducerqueue.ReducerLiveLeaseConflictConstraint() = (%q, %v), want (%q, %v)",
					gotConstraint, gotOK, tc.wantConstraint, tc.wantConflict)
			}
		})
	}
}
