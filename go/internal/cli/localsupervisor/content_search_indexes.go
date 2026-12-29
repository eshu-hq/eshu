// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"time"

	fsrepodiscovery "github.com/eshu-hq/eshu/go/internal/discovery/repo"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	_ "github.com/jackc/pgx/v5/stdlib"

	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

const (
	deferredContentSearchIndexPollInterval = 2 * time.Second
	deferredContentSearchIndexBuildTimeout = 10 * time.Minute
)

type localContentSearchIndexDB interface {
	db.Executor
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type localContentSearchIndexDrainState struct {
	TotalWork                int
	OpenWork                 int
	CompletedProjectorWork   int
	OpenSharedProjectionWork int
}

var localContentSearchDiscoverRepos = fsrepodiscovery.DiscoverRepositoryIDs

// startDeferredContentSearchIndexes restores expensive content search indexes
// after the first local-authoritative queue drain for the discovered repo set.
func startDeferredContentSearchIndexes(ctx context.Context, out io.Writer, dsn string, expectedProjectors int) (func() error, error) {
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open deferred content search index connection: %w", err)
	}
	if err := database.PingContext(ctx); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("ping deferred content search index connection: %w", err)
	}

	maintainerCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		defer func() { _ = database.Close() }()
		done <- runDeferredContentSearchIndexes(maintainerCtx, out, database, deferredContentSearchIndexPollInterval, expectedProjectors)
	}()

	return func() error {
		cancel()
		err := <-done
		if err == nil || err == context.Canceled {
			return nil
		}
		return err
	}, nil
}

func runDeferredContentSearchIndexes(ctx context.Context, out io.Writer, database localContentSearchIndexDB, interval time.Duration, expectedProjectors int) error {
	out = writerOrDiscard(out)
	if interval <= 0 {
		interval = deferredContentSearchIndexPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		ready, err := localContentSearchIndexesReady(ctx, database, expectedProjectors)
		if err != nil {
			_, _ = fmt.Fprintf(out, "warning: deferred content search index readiness check failed: %v\n", err)
		}
		if ready {
			start := time.Now()
			buildCtx, cancel := context.WithTimeout(context.Background(), deferredContentSearchIndexBuildTimeout)
			beginner, ok := database.(db.Beginner)
			if !ok {
				rawDB, rawOK := database.(*sql.DB)
				if !rawOK {
					cancel()
					return fmt.Errorf("deferred content search index database does not support transactions")
				}
				beginner = pgstorage.SQLDB{DB: rawDB}
			}
			err := pgstorage.EnsureContentSearchIndexes(buildCtx, beginner)
			cancel()
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "deferred content search indexes ready expected_projectors=%d duration=%s\n", expectedProjectors, time.Since(start).Round(time.Millisecond))
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func localContentSearchIndexExpectedProjectors(workspaceRoot string) (int, error) {
	repos, err := localContentSearchDiscoverRepos(workspaceRoot)
	if err != nil {
		return 0, err
	}
	if len(repos) == 0 {
		return 1, nil
	}
	return len(repos), nil
}

func localContentSearchIndexesReady(ctx context.Context, database localContentSearchIndexDB, expectedProjectors int) (bool, error) {
	state, err := queryLocalContentSearchIndexDrainState(ctx, database)
	if err != nil {
		return false, err
	}
	return localContentSearchIndexesReadyFromState(state, expectedProjectors), nil
}

// localContentSearchIndexDrainQuery counts total work, outstanding work,
// completed projector work, and open shared projection work. Open work is a
// row whose status is still outstanding
// (queuestore.OutstandingStatusesSQL); terminal rows that will never run
// again (failed, dead_letter, superseded) do not hold the drain open. Total
// and completed-projector counts are unchanged: every row still counts
// toward total_work, and only succeeded projector rows toward
// completed_projector_work.
const localContentSearchIndexDrainQuery = `
SELECT
  (SELECT count(*) FROM fact_work_items) AS total_work,
  (SELECT count(*) FROM fact_work_items WHERE status IN (` + queuestore.OutstandingStatusesSQL + `)) AS open_work,
  (SELECT count(*) FROM fact_work_items WHERE stage = 'projector' AND status = 'succeeded') AS completed_projector_work,
  (SELECT count(*) FROM shared_projection_intents WHERE completed_at IS NULL) AS open_shared_work
`

func queryLocalContentSearchIndexDrainState(ctx context.Context, database localContentSearchIndexDB) (localContentSearchIndexDrainState, error) {
	var state localContentSearchIndexDrainState
	if err := database.QueryRowContext(ctx, localContentSearchIndexDrainQuery).Scan(
		&state.TotalWork,
		&state.OpenWork,
		&state.CompletedProjectorWork,
		&state.OpenSharedProjectionWork,
	); err != nil {
		return localContentSearchIndexDrainState{}, fmt.Errorf("query local queue drain state: %w", err)
	}
	return state, nil
}

func localContentSearchIndexesReadyFromState(state localContentSearchIndexDrainState, expectedProjectors int) bool {
	if expectedProjectors < 1 {
		expectedProjectors = 1
	}
	return state.TotalWork > 0 &&
		state.OpenWork == 0 &&
		state.CompletedProjectorWork >= expectedProjectors &&
		state.OpenSharedProjectionWork == 0
}
