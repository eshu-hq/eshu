// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// runRepoDependencyProjection fans source-owned acceptance units across
// workers without using shared_projection_intents.partition_hash. That stored
// hash is per edge and would split one source repository's retract/rewrite
// snapshot. The coordinator scans pending rows and assigns every row for one
// acceptance unit to exactly one fixed shard.
func runRepoDependencyProjection(ctx context.Context, runner *RepoDependencyProjectionRunner) error {
	workers := runner.Config.workerCount()
	if workers <= 1 {
		return runner.runSerial(ctx)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	for workerID := range workers {
		worker := *runner
		worker.deadLetterCooldowns = nil
		worker.Config.Workers = 1
		worker.Config.PartitionID = workerID
		worker.Config.PartitionCount = workers
		worker.Config.LeaseOwner = fmt.Sprintf("%s/worker-%d-of-%d", runner.Config.leaseOwner(), workerID, workers)
		worker.IntentReader = &repoDependencyShardReader{
			inner:      runner.IntentReader,
			shardID:    workerID,
			shardCount: workers,
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := worker.runSerial(ctx); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				cancel()
			}
		}()
	}
	wg.Wait()

	errMu.Lock()
	defer errMu.Unlock()
	return firstErr
}

type repoDependencyShardReader struct {
	inner      RepoDependencyProjectionIntentReader
	shardID    int
	shardCount int
}

type repoDependencyPendingIntentContinuationReader interface {
	ListPendingDomainIntentsAfter(
		ctx context.Context,
		domain string,
		afterCreatedAt time.Time,
		afterIntentID string,
		limit int,
	) ([]sharedintent.Row, error)
}

func (r *repoDependencyShardReader) ListPendingDomainIntents(
	ctx context.Context,
	domain string,
	limit int,
) ([]sharedintent.Row, error) {
	rows, err := r.inner.ListPendingDomainIntents(ctx, domain, maxRepoDependencyAcceptanceScanLimit)
	if err != nil {
		return nil, err
	}
	owned := make([]sharedintent.Row, 0, min(len(rows), max(limit, 1)))
	for {
		owned = r.appendOwnedPendingRows(owned, rows, limit)
		if limit > 0 && len(owned) >= limit {
			return owned[:limit], nil
		}
		if len(rows) < maxRepoDependencyAcceptanceScanLimit {
			return owned, nil
		}

		continuation, ok := r.inner.(repoDependencyPendingIntentContinuationReader)
		if !ok {
			return nil, fmt.Errorf(
				"repo dependency shard %d/%d requires pending-intent continuation after a full %d-row page",
				r.shardID,
				r.shardCount,
				maxRepoDependencyAcceptanceScanLimit,
			)
		}
		last := rows[len(rows)-1]
		rows, err = continuation.ListPendingDomainIntentsAfter(
			ctx,
			domain,
			last.CreatedAt,
			last.IntentID,
			maxRepoDependencyAcceptanceScanLimit,
		)
		if err != nil {
			return nil, fmt.Errorf("continue pending repo dependency intents for shard %d/%d: %w", r.shardID, r.shardCount, err)
		}
		if len(rows) > 0 && !repoDependencyPendingCursorAfter(rows[0], last) {
			return nil, fmt.Errorf(
				"repo dependency shard %d/%d pending-intent continuation did not advance after (%s, %q)",
				r.shardID,
				r.shardCount,
				last.CreatedAt.UTC().Format(time.RFC3339Nano),
				last.IntentID,
			)
		}
	}
}

func repoDependencyPendingCursorAfter(row, cursor sharedintent.Row) bool {
	return row.CreatedAt.After(cursor.CreatedAt) ||
		(row.CreatedAt.Equal(cursor.CreatedAt) && row.IntentID > cursor.IntentID)
}

func (r *repoDependencyShardReader) appendOwnedPendingRows(
	owned []sharedintent.Row,
	rows []sharedintent.Row,
	limit int,
) []sharedintent.Row {
	for _, row := range rows {
		acceptanceUnitID, ok := repoDependencyAcceptanceUnitID(row)
		if !ok {
			// Keep malformed rows visible to worker zero so the shipped validation
			// path fails closed instead of silently filtering them out.
			if r.shardID == 0 {
				owned = append(owned, row)
			}
		} else if ifaRepoDependencyAcceptanceShard(acceptanceUnitID, r.shardCount) == r.shardID {
			owned = append(owned, row)
		}
		if limit > 0 && len(owned) >= limit {
			return owned
		}
	}
	return owned
}

func (r *repoDependencyShardReader) ListAcceptanceUnitDomainIntents(
	ctx context.Context,
	acceptanceUnitID string,
	domain string,
	limit int,
) ([]sharedintent.Row, error) {
	return r.inner.ListAcceptanceUnitDomainIntents(ctx, acceptanceUnitID, domain, limit)
}

func (r *repoDependencyShardReader) MarkIntentsCompleted(
	ctx context.Context,
	intentIDs []string,
	completedAt time.Time,
) (int64, error) {
	return r.inner.MarkIntentsCompleted(ctx, intentIDs, completedAt)
}

// AbsentGenerationIDs forwards the #7853 generation-gone probe to the inner
// reader when it implements the port, so sharded multi-worker runs drain
// absent-acceptance orphans exactly like the serial run. An inner reader
// without the port reports nothing gone, and the caller keeps every row
// pending as a torn write.
func (r *repoDependencyShardReader) AbsentGenerationIDs(
	ctx context.Context,
	generationIDs []string,
) (map[string]struct{}, error) {
	if lookup, ok := r.inner.(worker.AbsentGenerationReader); ok {
		return lookup.AbsentGenerationIDs(ctx, generationIDs)
	}
	return nil, nil
}

func ifaRepoDependencyAcceptanceShard(acceptanceUnitID string, shardCount int) int {
	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(acceptanceUnitID))
	return int(hasher.Sum32() % uint32(shardCount)) // #nosec G115 -- bounded: shardCount is workers > 1 (early return above), so the modulo result fits int
}

func repoDependencyNeedsRetract(rows []sharedintent.Row, staleIDs []string) bool {
	if len(staleIDs) > 0 {
		return true
	}
	for _, row := range rows {
		action := strings.TrimSpace(repoDependencyPayloadString(row, "action"))
		if action == "delete" || action == "retract" {
			return true
		}
	}
	return false
}

func (r *RepoDependencyProjectionRunner) loadAllAcceptanceUnitIntents(
	ctx context.Context,
	reader RepoDependencyProjectionIntentReader,
	acceptanceUnitID string,
) ([]sharedintent.Row, error) {
	limit := r.Config.batchLimit()
	if limit > maxRepoDependencyAcceptanceScanLimit {
		limit = maxRepoDependencyAcceptanceScanLimit
	}
	for {
		rows, err := reader.ListAcceptanceUnitDomainIntents(ctx, acceptanceUnitID, reducercontract.DomainRepoDependency, limit)
		if err != nil {
			return nil, fmt.Errorf("list repo dependency acceptance intents: %w", err)
		}
		if len(rows) < limit {
			return rows, nil
		}
		if limit >= maxRepoDependencyAcceptanceScanLimit {
			return nil, fmt.Errorf(
				"repo dependency acceptance intent scan reached cap (%d) for unit %q",
				maxRepoDependencyAcceptanceScanLimit,
				acceptanceUnitID,
			)
		}
		nextLimit := limit * 2
		if nextLimit > maxRepoDependencyAcceptanceScanLimit {
			nextLimit = maxRepoDependencyAcceptanceScanLimit
		}
		limit = nextLimit
	}
}

func (r *RepoDependencyProjectionRunner) retractRepo(ctx context.Context, rows []sharedintent.Row) (int, error) {
	retractRows := buildRepoDependencyRetractRows(sharedintent.UniqueRepositoryIDs(rows))
	if len(retractRows) == 0 {
		return 0, nil
	}
	sources := repoDependencyEvidenceSources(rows)
	for _, source := range sources {
		if err := r.EdgeWriter.RetractEdges(ctx, reducercontract.DomainRepoDependency, retractRows, source); err != nil {
			return 0, fmt.Errorf("retract repo dependency edges for %s: %w", source, err)
		}
	}
	return len(retractRows) * len(sources), nil
}

func (r *RepoDependencyProjectionRunner) writeActiveRows(ctx context.Context, rows []sharedintent.Row) (int, int, error) {
	groups := groupRepoDependencyUpsertRows(rows)
	if len(groups) == 0 {
		return 0, 0, nil
	}

	sources := make([]string, 0, len(groups))
	for source := range groups {
		sources = append(sources, source)
	}
	sort.Strings(sources)

	writtenRows := 0
	for _, source := range sources {
		group := groups[source]
		if len(group) == 0 {
			continue
		}
		// #5984: this handler has no unroutable-intent sink wired, so the write
		// report is deliberately discarded here and the rejected rows remain
		// visible only through the writer's WARN and
		// eshu_dp_shared_edge_unroutable_rows_total counter. That is unchanged
		// behaviour for this path, not a new loss -- but it IS a remaining gap,
		// and the compile-forced report is what makes it visible instead of
		// implicit. Wiring the sink here needs this handler's own proof.
		if _, err := r.EdgeWriter.WriteEdges(ctx, reducercontract.DomainRepoDependency, group, source); err != nil {
			return 0, 0, fmt.Errorf("write repo dependency edges for %s: %w", source, err)
		}
		writtenRows += len(group)
	}
	return writtenRows, len(sources), nil
}
