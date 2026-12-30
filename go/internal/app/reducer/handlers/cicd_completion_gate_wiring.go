// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
)

// newCICDRunCorrelationWriter builds the ci_cd correlation writer with its
// completion change gate (#10972 PR-4): the reducer database's transaction
// beginner, so the write computes its changed verdict in one transaction, and
// the completion-owed marker fenced on the work queue's lease owner. A
// database without a beginner keeps the autocommit write and no verdict, so
// every ack emits as before.
func NewCICDRunCorrelationWriter(database db.ExecQueryer) cicdrun.PostgresCICDRunCorrelationWriter {
	writer := cicdrun.PostgresCICDRunCorrelationWriter{DB: database}
	if beginner := ReducerBeginner(database); beginner != nil {
		writer.Beginner = beginner
		writer.CompletionOwed = reducerqueue.CICDCompletionOwedMarker{LeaseOwner: WorkQueueLeaseOwner}
	}
	return writer
}
