// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"fmt"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ReducerBatchEnqueuer admits one batch of reducer intents and returns
// the number of rows actually inserted.
type ReducerBatchEnqueuer interface {
	EnqueueReducerBatch(ctx context.Context, batch []projectorcontract.ReducerIntent[reducercontract.Domain], now time.Time) (int64, error)
}

// NewReducerBatchEnqueuer builds a ReducerBatchEnqueuer over database for
// leaseOwner. The postgres root package registers its queue-backed
// implementation at init; the fanout leaf reaches the queue only through
// this seam.
var NewReducerBatchEnqueuer func(database db.ExecQueryer, leaseOwner string) ReducerBatchEnqueuer

// EnqueueReducerBatch admits batch through the registered queue seam.
func EnqueueReducerBatch(
	ctx context.Context,
	database db.ExecQueryer,
	leaseOwner string,
	batch []projectorcontract.ReducerIntent[reducercontract.Domain],
	now time.Time,
) (int64, error) {
	if NewReducerBatchEnqueuer == nil {
		return 0, fmt.Errorf("reducer batch enqueuer is not registered")
	}
	return NewReducerBatchEnqueuer(database, leaseOwner).EnqueueReducerBatch(ctx, batch, now)
}
