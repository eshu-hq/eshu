// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/iamcan"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/iamcantargets"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/wait"
)

// iamCanPerformCrossScopeTargetsFor wires the #6785 / #12027 CAN_PERFORM
// cross-scope target store: candidate-scope readiness and batched exact-ARN
// fact reads pinned to each sibling scope's active generation directly over DB.
func iamCanPerformCrossScopeTargetsFor(database db.Queryer) iamcan.CrossScopeTargetLoader {
	return iamcantargets.Store{DB: database}
}

// workloadInstanceExistenceFor wires the #6785 USES readiness gate's
// graph-backed WorkloadInstance existence lookup.
func workloadInstanceExistenceFor(graphReader querycontract.GraphQuery) workloadinstance.ExistenceLookup {
	return workloadinstance.GraphExistenceLookup{Graph: graphReader}
}

// readinessWaitsFor wires the #6785 (scope, domain) readiness-wait ledger the
// CAN_PERFORM and USES handlers share.
func readinessWaitsFor(database db.ExecQueryer) crossscope.ReadinessWaitLedger {
	return wait.Store{DB: database}
}
